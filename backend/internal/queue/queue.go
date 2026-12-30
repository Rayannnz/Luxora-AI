// Package queue sets up River, the job queue that lives inside PostgreSQL.
//
// Conventions for every job kind:
//   - The arguments struct has a FirmID field with the JSON name "firm_id". The failed-jobs
//     screen and the per-firm limits depend on it.
//   - Arguments hold ids only. Never a token, a key, or email text (PRD section 5).
//   - A job is inserted in the same transaction as the data it belongs to, with Insert, so a
//     restart cannot leave one without the other.
//   - A job that may not act yet (outside business hours, AI limit reached) returns
//     river.JobSnooze. Snoozing does not use up an attempt.
//   - Work must be safe to run twice: check the execution ledger (action_executions) first.
//   - A job whose row is gone has nothing left to do: it returns nil, not an error. A reset of
//     the firm's data or a deleted mailbox removes rows under a job that is waiting or was
//     running (DECISIONS.md 8.6).
//   - A job is cancelled after JobTimeout. One that may run longer (a slow local AI model,
//     paging through Clio at 50 requests a minute) says so with a Timeout method on its worker.
//     Prefer many short jobs to one long one: a restart then repeats little.
package queue

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"luxora/backend/migrations"
)

// Queue names. AI jobs have their own queue so a slow model cannot hold up everything else.
const (
	Default = river.QueueDefault
	AI      = "ai"
)

// JobTimeout is how long a job may run unless its worker has a Timeout method of its own.
// River's default is one minute, which is less than the time a firm may allow its AI provider.
const JobTimeout = 5 * time.Minute

// Client is the River client type used across the backend.
type Client = river.Client[pgx.Tx]

// Options configure a client. Leave Workers nil for a client that only inserts jobs, as the
// API does.
type Options struct {
	Workers      *river.Workers
	PeriodicJobs []*river.PeriodicJob
	Logger       *slog.Logger
	// AIWorkers is how many AI jobs this process runs at once across all firms; 4 when it is 0.
	// The per-firm limit is separate. It is smaller only where ai.Options.MaxJobsPerFirm says so.
	AIWorkers int
	// PollInterval is how often the client looks for jobs that became due. Zero means
	// River's own second. Tests set a few milliseconds.
	PollInterval time.Duration
}

// New builds a client. Call Start on it to work jobs.
func New(pool *pgxpool.Pool, o Options) (*Client, error) {
	cfg := &river.Config{
		Schema:     migrations.QueueSchema,
		Logger:     o.Logger,
		JobTimeout: JobTimeout,
		// Failed jobs stay listed for a month so an administrator can still replay them.
		DiscardedJobRetentionPeriod: 30 * 24 * time.Hour,
		CancelledJobRetentionPeriod: 30 * 24 * time.Hour,
		// The application role does not own River's tables, so it may not reindex them.
		ReindexerSchedule: river.NeverSchedule(),
	}
	if o.PollInterval > 0 {
		cfg.FetchPollInterval, cfg.FetchCooldown = o.PollInterval, o.PollInterval/2
	}
	if o.Workers != nil {
		aiWorkers := o.AIWorkers
		if aiWorkers <= 0 {
			aiWorkers = 4
		}
		cfg.Workers = o.Workers
		cfg.PeriodicJobs = o.PeriodicJobs
		cfg.Queues = map[string]river.QueueConfig{
			Default: {MaxWorkers: 20},
			AI:      {MaxWorkers: aiWorkers},
		}
	}
	return river.NewClient(riverpgxv5.New(pool), cfg)
}

type clientKey struct{}

// WithClient makes Insert work outside a worker: in an API request, or in a test.
func WithClient(ctx context.Context, client *Client) context.Context {
	return context.WithValue(ctx, clientKey{}, client)
}

// Insert adds a job in the transaction of the data it belongs to. Inside a worker it uses
// that worker's client. Anywhere else, the context must come from WithClient.
func Insert(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	if tx == nil {
		return nil, errors.New("queue: Insert needs the transaction of the data the job belongs to")
	}
	client, _ := ctx.Value(clientKey{}).(*Client)
	if client == nil {
		var err error
		if client, err = river.ClientFromContextSafely[pgx.Tx](ctx); err != nil {
			return nil, errors.New("queue: this context has no client; use queue.WithClient")
		}
	}
	return client.InsertTx(ctx, tx, args, opts)
}

// PingArgs is a job that does nothing. Health checks and tests use it to prove the queue works.
type PingArgs struct {
	FirmID string `json:"firm_id"`
}

func (PingArgs) Kind() string { return "ping" }

// PingWorker works PingArgs. Done, when set, receives the firm id of each job worked.
type PingWorker struct {
	river.WorkerDefaults[PingArgs]
	Done chan<- string
}

func (w *PingWorker) Work(ctx context.Context, job *river.Job[PingArgs]) error {
	if w.Done != nil {
		select {
		case w.Done <- job.Args.FirmID:
		case <-ctx.Done():
		}
	}
	return nil
}
