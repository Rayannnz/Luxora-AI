package sync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/rules"
)

const (
	clioEvery = 15 * time.Minute
	// Ticks are a minute apart, give or take. Without some slack, a mailbox checked 59.9
	// seconds ago would wait for the next tick and be checked every two minutes.
	slack = 10 * time.Second
)

// TickArgs is the one job here with no firm: it looks at the schedule of every firm.
type TickArgs struct{}

func (TickArgs) Kind() string                 { return "sync_tick" }
func (TickArgs) InsertOpts() river.InsertOpts { return oneAtATime() }

type tickWorker struct {
	river.WorkerDefaults[TickArgs]
	Deps
}

// NextRetry: a failing tick keeps the next one out of the queue, so it must be the clock itself.
func (w *tickWorker) NextRetry(job *river.Job[TickArgs]) time.Time {
	return retryAt(job.Attempt, time.Minute)
}

// Work starts what is due. One firm's problem does not stop the others, but it does fail the
// tick, so it is seen.
//
// ponytail: firms one after another, a few short queries each. Insert one job per firm if a
// tick over all firms ever takes more than a few seconds.
func (w *tickWorker) Work(ctx context.Context, _ *river.Job[TickArgs]) error {
	firms, err := db.SystemFirms(ctx, w.Pool)
	if err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	var problems []error
	for _, firm := range firms {
		if err := w.firm(ctx, firm); err != nil {
			problems = append(problems, fmt.Errorf("sync: firm %s: %w", firm.ID, err))
		}
	}
	return errors.Join(problems...)
}

func (w *tickWorker) firm(ctx context.Context, f db.FirmSchedule) error {
	now := w.Clock.Now()
	// Mail comes first: it is read around the clock, whatever the business hours say.
	mailErr := w.queueMailboxes(ctx, f, now)

	settings := core.Firm{ID: f.ID, Timezone: f.Timezone, OpensAt: f.OpensAt, ClosesAt: f.ClosesAt, WorkingDays: f.WorkingDays}
	hours, err := rules.NewBusinessHours(settings)
	if err != nil {
		return errors.Join(mailErr, err)
	}
	if !hours.IsOpen(now) {
		return mailErr
	}
	loc, err := settings.Location()
	if err != nil {
		return errors.Join(mailErr, err)
	}
	today := core.On(now, loc)

	// The monitor first: when it starts a look at the tasks it marks the day as running, and
	// our copy of Clio then stands aside for it.
	return errors.Join(mailErr, w.checkFollowUps(ctx, f.ID, today), w.queueClio(ctx, f.ID, now, today))
}

func (w *tickWorker) checkFollowUps(ctx context.Context, firmID string, today core.Date) error {
	if w.CheckFollowUps == nil {
		return errors.New("the program has no CheckFollowUps")
	}
	return db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		// The last day on which the monitor was at work for this firm.
		changed, err := tx.Exec(ctx, `
			update firms set last_daily_run_on = $1
			where id = current_firm() and (last_daily_run_on is null or last_daily_run_on < $1)`, today)
		if err != nil {
			return err
		}
		if err := w.CheckFollowUps(ctx, tx, firmID, today); err != nil {
			return fmt.Errorf("checking the follow-ups: %w", err)
		}
		if changed.RowsAffected() > 0 {
			w.Log.Info("sync: follow-up monitor at work", "firm_id", firmID, "date", today.String())
		}
		return nil
	})
}

func (w *tickWorker) queueMailboxes(ctx context.Context, f db.FirmSchedule, now time.Time) error {
	return db.WithFirm(ctx, w.Pool, f.ID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select id::text from integrations
			where provider = 'gmail' and status = 'connected'
			  and (last_successful_sync_at is null or last_successful_sync_at <= $1)`,
			now.Add(slack-time.Duration(f.GmailPollSeconds)*time.Second))
		if err != nil {
			return err
		}
		mailboxes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range mailboxes {
			if _, err := queue.Insert(ctx, tx, MailboxArgs{FirmID: f.ID, IntegrationID: id}, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

func (w *tickWorker) queueClio(ctx context.Context, firmID string, now time.Time, today core.Date) error {
	return db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		var due bool
		err := tx.QueryRow(ctx, `select exists (
			select from integrations
			where provider = 'clio' and status = 'connected'
			  and (last_successful_sync_at is null or last_successful_sync_at <= $1))`,
			now.Add(slack-clioEvery)).Scan(&due)
		if err != nil || !due {
			return err
		}
		if running, err := followUpsRunning(ctx, tx, today); err != nil || running {
			return err
		}
		_, err = queue.Insert(ctx, tx, ClioArgs{FirmID: firmID}, nil)
		return err
	})
}

// followUpsRunning reports whether the follow-up monitor is reading Clio or looking at
// follow-ups right now. Both draw on Clio's request allowance, and the monitor goes first.
func followUpsRunning(ctx context.Context, tx pgx.Tx, today core.Date) (running bool, err error) {
	err = tx.QueryRow(ctx,
		"select exists (select from daily_runs where run_date = $1 and status = 'running')", today).Scan(&running)
	return running, err
}
