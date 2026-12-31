// Package sync is the clockwork of the product. A tick every minute starts the work of each
// firm that is due: the check of each Gmail mailbox, the follow-up monitor's look at the tasks
// that are due, and the refresh of our copy of Clio's open tasks (PRD Workflows C and D, FR-01,
// FR-02, FR-10 and FR-11).
//
// The tick decides from what is saved, never from a cron time. A tick that is late, repeated
// or run by two workers at once therefore starts the same work, once.
package sync

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
)

// Deps is what the jobs need from the program. Only OnNewMessage, OnThread and AfterCheck may be nil.
type Deps struct {
	Pool       *pgxpool.Pool
	Connectors connect.Connectors
	Clock      core.Clock
	Log        *slog.Logger
	// CheckFollowUps is the follow-up monitor. It is called on every tick while the firm is
	// open, with the firm's date, and decides itself whether a look at the tasks is due.
	CheckFollowUps func(ctx context.Context, tx pgx.Tx, firmID string, date core.Date) error
	// OnNewMessage is called once for each incoming message, in the transaction that records it.
	OnNewMessage func(ctx context.Context, tx pgx.Tx, firmID, emailMessageID string) error
	// OnThread is called with each conversation the mailbox check has read because a message
	// in it is new to the mailbox: one that arrived, or one that the firm sent. It may be
	// called again with the same conversation. Nil means nobody wants to know.
	OnThread func(ctx context.Context, firmID, mailboxID string, thread core.Thread) error
	// AfterCheck is called after each check of a mailbox that went well, with the mailbox: for
	// what the history of new messages does not tell, such as an email that somebody has read.
	// Nil means nobody wants to know.
	AfterCheck func(ctx context.Context, firmID, mailboxID string, mailbox gmail.Client) error
}

// Register adds the workers of this package. The program must also pass PeriodicJobs to the
// queue, or nothing ever starts.
func Register(workers *river.Workers, deps Deps) {
	river.AddWorker(workers, &tickWorker{Deps: deps})
	river.AddWorker(workers, &mailboxWorker{Deps: deps})
	river.AddWorker(workers, &clioWorker{Deps: deps})
	river.AddWorker(workers, &contactsWorker{Deps: deps})
	river.AddWorker(workers, &clientsWorker{Deps: deps})
}

// PeriodicJobs returns the tick: at start, then every minute.
func PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(
		river.PeriodicInterval(time.Minute),
		func() (river.JobArgs, *river.InsertOpts) { return TickArgs{}, nil },
		&river.PeriodicJobOpts{ID: "sync_tick", RunOnStart: true},
	)}
}

// oneAtATime keeps a second job with the same arguments out of the queue until the first has
// finished. River's own default also counts finished jobs, which would allow each only once.
func oneAtATime() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
		rivertype.JobStateRetryable, rivertype.JobStateScheduled,
	}}}
}

// retryAt waits 10, 20, 40 ... seconds with jitter, and never longer than most. River's own waits
// grow to hours. A waiting job keeps the next one out of the queue, so a short outage would
// then stop the checks for a long time after it ended.
func retryAt(attempt int, most time.Duration) time.Time {
	wait := min(5*time.Second<<min(attempt, 12), most)
	wait -= rand.N(wait / 5)
	return time.Now().Add(wait) // the queue keeps real time, not the Clock's
}

// connection is a row of integrations as a job found it when it started.
type connection struct {
	id, provider string
	connected    bool
	position     string    // Gmail's saved history position
	since        time.Time // the last successful check, or when the connection was added
	updatedAt    time.Time
}

// loadConnection reads one mailbox, or the firm's Clio connection when id is empty. A
// connection that does not exist is returned as not connected.
func loadConnection(ctx context.Context, tx pgx.Tx, provider, id string) (connection, error) {
	c := connection{provider: provider}
	err := tx.QueryRow(ctx, `
		select id::text, status = 'connected', coalesce(sync_position, ''),
		       coalesce(last_successful_sync_at, created_at), updated_at
		from integrations
		where provider = $1 and ($2 = '' or id::text = $2)
		order by status = 'connected' desc, created_at limit 1`, provider, id).
		Scan(&c.id, &c.connected, &c.position, &c.since, &c.updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil
	}
	return c, err
}

// mustStop reports whether an error makes every further request pointless. Any other error may
// concern one record only, so the caller goes on with the rest and reports the error at the end.
func mustStop(ctx context.Context, err error) bool {
	var gmailLimit *gmail.RateLimitError
	var clioLimit *clio.RateLimitError
	return ctx.Err() != nil || errors.Is(err, gmail.ErrNeedsReconnect) || errors.Is(err, clio.ErrNeedsReconnect) ||
		errors.As(err, &gmailLimit) || errors.As(err, &clioLimit)
}

// finish turns the result of talking to Gmail or Clio into the result of the job. An error it
// does not know is passed on: River tries again, and in the end lists the job as failed.
func (d Deps) finish(ctx context.Context, firmID string, c connection, err error) error {
	var gmailLimit *gmail.RateLimitError
	var clioLimit *clio.RateLimitError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, connect.ErrNotConnected):
		d.Log.Warn("sync: not connected", "firm_id", firmID, "integration_id", c.id, "provider", c.provider)
		return nil
	case errors.Is(err, gmail.ErrNeedsReconnect):
		return d.needsReconnecting(ctx, firmID, c, "Google stopped accepting the saved access. Reconnect this mailbox to resume its checks.")
	case errors.Is(err, clio.ErrNeedsReconnect):
		return d.needsReconnecting(ctx, firmID, c, "Clio stopped accepting the saved access. Reconnect Clio to resume its checks.")
	case errors.As(err, &gmailLimit):
		return river.JobSnooze(max(gmailLimit.RetryAfter, time.Second))
	case errors.As(err, &clioLimit):
		return river.JobSnooze(max(clioLimit.RetryAfter, time.Second))
	}
	return err
}

// needsReconnecting takes the connection out of use. The tick starts nothing for it until an
// administrator connects it again.
func (d Deps) needsReconnecting(ctx context.Context, firmID string, c connection, note string) error {
	return db.WithFirm(ctx, d.Pool, firmID, func(tx pgx.Tx) error {
		// updated_at: an administrator may have reconnected while this job still used the old
		// access. The new connection must not be marked. A second job adds no second event.
		changed, err := tx.Exec(ctx, `
			update integrations set status = 'needs_reconnecting', status_note = $2, updated_at = now()
			where id = $1 and status = 'connected' and updated_at = $3`, c.id, note, c.updatedAt)
		if err != nil || changed.RowsAffected() == 0 {
			return err
		}
		d.Log.Warn("sync: needs reconnecting", "firm_id", firmID, "integration_id", c.id, "provider", c.provider)
		return audit.Record(ctx, tx, audit.Event{
			Type: c.provider + ".needs_reconnecting", ResourceType: "integration", ResourceID: c.id, Summary: note,
		})
	})
}
