// Package evaluation runs the built-in evaluation set against a firm's saved AI provider (PRD
// FR-14). An administrator starts it from the settings screen, and a background job asks the
// provider one case at a time.
package evaluation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/audit"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/queue"
	"luxora/backend/migrations"
)

var (
	// ErrRunning means the firm already has an evaluation under way.
	ErrRunning = errors.New("evaluation: one is already running")
	// ErrNoProvider means the firm has not saved an AI provider that can be asked.
	ErrNoProvider = errors.New("evaluation: the firm has no AI provider")

	errChanged  = errors.New("evaluation: the provider was changed during the run")
	errNewCases = errors.New("evaluation: the case set was changed during the run")
	errNoSlot   = errors.New("evaluation: every AI slot is in use")
)

const (
	slotWait = 15 * time.Second
	// A worker that was killed can leave a run without a job. Such a run has stopped.
	stoppedProblem = "The evaluation stopped unexpectedly. Run it again."
)

// jobLives is an SQL condition: the run's job is still waiting or running.
var jobLives = `exists (select from ` + pgx.Identifier{migrations.QueueSchema, "river_job"}.Sanitize() + ` j
	where j.id = job_id and j.state not in ('completed', 'cancelled', 'discarded'))`

// Args is the job. It asks one case, then goes back to the queue for the next, so a slow model
// does not hold a worker for the whole set and a restart repeats one case at most.
type Args struct {
	FirmID       string `json:"firm_id"`
	EvaluationID string `json:"evaluation_id"`
}

func (Args) Kind() string { return "ai_evaluation" }

func (Args) InsertOpts() river.InsertOpts { return river.InsertOpts{Queue: queue.AI, MaxAttempts: 4} }

// Run is one evaluation, as the settings screen shows it.
type Run struct {
	Status     string          `json:"status"` // running, finished or failed
	Provider   core.AIProvider `json:"provider"`
	Endpoint   string          `json:"endpoint"`
	Model      string          `json:"model"`
	Total      int             `json:"total"`
	Answered   int             `json:"answered"`
	Passed     int             `json:"passed"`
	Problem    string          `json:"problem"` // why a failed run stopped; otherwise ""
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt *time.Time      `json:"finishedAt"`
	// Current is false when the provider, address or model was changed since.
	Current bool `json:"current"`
}

// Start queues an evaluation of the provider the firm has saved now.
func Start(ctx context.Context, tx pgx.Tx, user core.User, now time.Time) error {
	// Two administrators starting at once take turns.
	if _, err := tx.Exec(ctx, "select from firms where id = current_firm() for update"); err != nil {
		return fmt.Errorf("evaluation: %w", err)
	}
	firm, err := db.LoadFirm(ctx, tx)
	if err != nil {
		return err
	}
	if s := firm.AI; s.Model == "" || s.Provider == core.AILocal && s.Endpoint == "" || s.Provider != core.AILocal && !s.HasKey {
		return ErrNoProvider
	}
	cases, err := ai.BuiltinCases()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "update ai_evaluations set status = 'failed', problem = $1, finished_at = $2 where status = 'running' and not "+jobLives,
		stoppedProblem, now); err != nil {
		return fmt.Errorf("evaluation: %w", err)
	}
	var id string
	err = tx.QueryRow(ctx, `
		insert into ai_evaluations (firm_id, provider, endpoint, model, total, started_at)
		values (current_firm(), $1, $2, $3, $4, $5) on conflict do nothing returning id::text`,
		string(firm.AI.Provider), firm.AI.Endpoint, firm.AI.Model, len(cases), now).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRunning
	}
	if err != nil {
		return fmt.Errorf("evaluation: %w", err)
	}
	job, err := queue.Insert(ctx, tx, Args{FirmID: firm.ID, EvaluationID: id}, nil)
	if err != nil {
		return fmt.Errorf("evaluation: %w", err)
	}
	if _, err := tx.Exec(ctx, "update ai_evaluations set job_id = $2 where id = $1", id, job.Job.ID); err != nil {
		return fmt.Errorf("evaluation: %w", err)
	}
	return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "ai.evaluation_started",
		ResourceType: "ai_evaluation", ResourceID: id, Summary: fmt.Sprintf("Started the AI evaluation of the %s provider.", firm.AI.Provider)})
}

// Latest returns the latest run and the latest finished one, newest first: none, one or two.
func Latest(ctx context.Context, tx pgx.Tx, saved core.AISettings) ([]Run, error) {
	rows, err := tx.Query(ctx, `
		with runs as (
			select *, status = 'running' and not `+jobLives+` as stopped from ai_evaluations
		)
		select case when stopped then 'failed' else status end, provider, endpoint, model, total, answered, passed,
			case when stopped then $1 else problem end, started_at, finished_at
		from runs
		where id = (select id from runs order by started_at desc, id limit 1)
		   or id = (select id from runs where status = 'finished' order by started_at desc, id limit 1)
		order by started_at desc, id`, stoppedProblem)
	if err != nil {
		return nil, fmt.Errorf("evaluation: %w", err)
	}
	out := []Run{}
	var r Run
	_, err = pgx.ForEachRow(rows, []any{&r.Status, &r.Provider, &r.Endpoint, &r.Model, &r.Total, &r.Answered, &r.Passed,
		&r.Problem, &r.StartedAt, &r.FinishedAt}, func() error {
		run := r
		run.StartedAt = run.StartedAt.UTC()
		if run.FinishedAt != nil {
			at := run.FinishedAt.UTC()
			run.FinishedAt = &at
		}
		run.Current = run.of(saved)
		out = append(out, run)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("evaluation: %w", err)
	}
	return out, nil
}

// of reports whether the run says something about these settings: the same provider, address
// and model.
func (r Run) of(s core.AISettings) bool {
	return r.Model == s.Model && ai.SameTarget(core.AISettings{Provider: r.Provider, Endpoint: r.Endpoint}, s)
}

// Deps is what the job needs from the program.
type Deps struct {
	Pool       *pgxpool.Pool
	Connectors connect.Connectors
	Clock      core.Clock
	Log        *slog.Logger
}

// Register adds the job's worker.
func Register(workers *river.Workers, deps Deps) { river.AddWorker(workers, &worker{Deps: deps}) }

type worker struct {
	river.WorkerDefaults[Args]
	Deps
}

// Timeout covers one case: two calls that each run into the longest timeout a firm can set (ten
// minutes).
func (w *worker) Timeout(*river.Job[Args]) time.Duration { return 25 * time.Minute }

func (w *worker) Work(ctx context.Context, job *river.Job[Args]) error {
	more, err := w.next(ctx, job.Args)
	switch {
	case err == nil && more, errors.Is(ctx.Err(), context.Canceled):
		// The next case, or the program is stopping. Neither uses up an attempt.
		return river.JobSnooze(0)
	case err == nil:
		return nil
	case errors.Is(err, errNoSlot):
		return river.JobSnooze(slotWait)
	}
	permanent := errors.Is(err, errChanged) || errors.Is(err, errNewCases) || errors.Is(err, ai.ErrNotConfigured)
	if !permanent && job.Attempt < job.MaxAttempts {
		return err
	}
	w.Log.Warn("the AI evaluation could not be completed", "firm_id", job.Args.FirmID, "evaluation_id", job.Args.EvaluationID, "error", err.Error())
	if failErr := w.fail(ctx, job.Args, err); failErr != nil {
		return errors.Join(err, failErr)
	}
	// Not left among the failed jobs: the settings screen says what happened and can start it again.
	return nil
}

// next asks one case and saves its result. It reports whether there is another case to ask.
func (w *worker) next(ctx context.Context, args Args) (more bool, err error) {
	var run Run
	err = db.WithFirm(ctx, w.Pool, args.FirmID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "select status, provider, endpoint, model, total, answered from ai_evaluations where id = $1", args.EvaluationID).
			Scan(&run.Status, &run.Provider, &run.Endpoint, &run.Model, &run.Total, &run.Answered)
	})
	if err != nil {
		return false, fmt.Errorf("evaluation: %w", err)
	}
	if run.Status != "running" {
		return false, nil
	}
	cases, err := ai.BuiltinCases()
	if err != nil {
		return false, err
	}
	if len(cases) != run.Total {
		return false, errNewCases
	}
	client, settings, err := w.Connectors.AI(ctx, args.FirmID)
	if err != nil {
		return false, err
	}
	if !run.of(settings) {
		return false, errChanged
	}
	slot, ok, err := ai.AcquireSlot(ctx, w.Pool, args.FirmID, settings)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, errNoSlot
	}
	report, err := ai.RunEval(ctx, client, settings.ContextTokens, cases[run.Answered:run.Answered+1])
	if releaseErr := slot.Release(ctx); releaseErr != nil {
		w.Log.Warn("evaluation: a slot was not released and will expire", "firm_id", args.FirmID, "error", releaseErr.Error())
	}
	if err != nil {
		return false, err
	}
	result := report.Results[0]

	// A program that is stopping still writes down the answer it has.
	saveCtx, cancel := saving(ctx)
	defer cancel()
	err = db.WithFirm(saveCtx, w.Pool, args.FirmID, func(tx pgx.Tx) error {
		// A call that failed counts too.
		if err := ai.RecordCalls(saveCtx, tx, settings, result.Attempts, ""); err != nil {
			return err
		}
		if result.NoAnswer != nil {
			return nil
		}
		return w.save(saveCtx, tx, args, run, report.Met, &more)
	})
	if err != nil {
		return false, fmt.Errorf("evaluation: %w", err)
	}
	return more, result.NoAnswer
}

// save adds one case's result, and ends the run with the last one.
func (w *worker) save(ctx context.Context, tx pgx.Tx, args Args, run Run, met int, more *bool) error {
	var answered, passed int
	// Counted once, also when the job was run twice.
	err := tx.QueryRow(ctx, `update ai_evaluations set answered = answered + 1, passed = passed + $3
		where id = $1 and status = 'running' and answered = $2 returning answered, passed`,
		args.EvaluationID, run.Answered, met).Scan(&answered, &passed)
	if errors.Is(err, pgx.ErrNoRows) {
		*more = true
		return nil
	}
	if err != nil {
		return err
	}
	if answered < run.Total {
		*more = true
		return nil
	}
	if _, err := tx.Exec(ctx, "update ai_evaluations set status = 'finished', finished_at = $2 where id = $1", args.EvaluationID, w.Clock.Now()); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Type: "ai.evaluation_finished", ResourceType: "ai_evaluation", ResourceID: args.EvaluationID,
		Summary: fmt.Sprintf("The AI evaluation of the %s provider ended: %d of %d cases passed.", run.Provider, passed, run.Total)})
}

// fail ends a run that cannot go on.
func (w *worker) fail(ctx context.Context, args Args, cause error) error {
	ctx, cancel := saving(ctx)
	defer cancel()
	return db.WithFirm(ctx, w.Pool, args.FirmID, func(tx pgx.Tx) error {
		problem := explain(cause)
		changed, err := tx.Exec(ctx, "update ai_evaluations set status = 'failed', problem = $2, finished_at = $3 where id = $1 and status = 'running'",
			args.EvaluationID, problem, w.Clock.Now())
		if err != nil || changed.RowsAffected() == 0 {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "ai.evaluation_failed", ResourceType: "ai_evaluation", ResourceID: args.EvaluationID,
			Summary: "The AI evaluation could not be completed. " + problem})
	})
}

func explain(err error) string {
	var status ai.StatusError
	switch {
	case errors.Is(err, errChanged):
		return "The provider was changed while it ran. Run it again."
	case errors.Is(err, errNewCases):
		return "The evaluation set was updated while it ran. Run it again."
	case errors.Is(err, ai.ErrNotConfigured):
		return "The saved AI settings cannot be used. Check them and save them again."
	case errors.Is(err, ai.ErrTimeout):
		return "The provider did not answer in time. Raise the timeout, or use a faster model."
	case errors.As(err, &status) && status.Code == 429:
		return "The provider is refusing requests because there were too many. Try again later."
	case errors.As(err, &status):
		return fmt.Sprintf("The provider refused the request (status %d). Check the key, the model name and the address.", status.Code)
	case errors.Is(err, ai.ErrUnavailable):
		return "The provider could not be reached. Check the address and that it is running."
	}
	return "Something went wrong. Try again in a moment."
}

func saving(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
}
