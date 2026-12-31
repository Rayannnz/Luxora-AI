// Package followup is the follow-up monitor (PRD section 6A): from the firm's Clio tasks to
// labelled Gmail drafts, call-task proposals and the report of the day.
//
// It does not run once a day. Through the firm's business hours it compares the tasks that are
// due with Clio every few minutes, and it looks at a follow-up again as soon as a message
// arrives in its conversation.
//
//	followup_collect  reads the tasks due, their matters and contacts, groups the follow-ups by
//	                  person and matter, and queues every group that is new, has changed in
//	                  Clio, or could not be handled last time. One per check.
//	followup_group    looks at one group, from its conversation to a draft, a proposal or a
//	                  reason for a person, and writes its part of the day's report.
//
// Decisions are made by internal/rules. Every job reads the current state before it acts and
// writes its result in one transaction, so it can be stopped and run again at any point. That
// is also why a group can be looked at as often as needed: the ledger allows one reminder draft
// per conversation per day and one call task per round of reminders. Nothing here sends email
// or changes anything in Clio.
package followup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/audit"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/ledger"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// Deps is what the jobs need from the program.
type Deps struct {
	Pool       *pgxpool.Pool
	Connectors connect.Connectors
	Clock      core.Clock
	Log        *slog.Logger // nil means slog.Default()
}

// Register adds the workers of the monitor.
func Register(workers *river.Workers, deps Deps) {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	river.AddWorker(workers, &collectWorker{Deps: deps})
	river.AddWorker(workers, &groupWorker{Deps: deps})
}

const (
	// every is how often the tasks are compared with Clio. It is the pace of our copy of Clio
	// (PRD Workflow D), and well inside Clio's request allowance.
	every = 15 * time.Minute
	// slack: the scheduler's ticks are a minute apart, give or take.
	slack = 10 * time.Second
	// maxAttempts gives a failing tool about six minutes. Later than that, the report says so
	// and the next check tries again.
	maxAttempts = 5
	// gap is the least time between a look at a follow-up and the next one that arriving mail
	// asks for. A reply is still handled within minutes, and a sender who writes every few
	// seconds cannot have the AI asked each time. A look that staff caused, by a change in
	// Clio or by an approval, does not wait (see again).
	gap = 2 * time.Minute
)

// oneAtATime keeps a second job with the same arguments out of the queue until the first has
// finished. River's own default also counts finished jobs, which would allow each only once.
func oneAtATime() river.UniqueOpts {
	return river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
		rivertype.JobStateRetryable, rivertype.JobStateScheduled,
	}}
}

// Check queues a comparison of the firm's follow-up tasks with Clio when one is due: the first
// of a firm-local day, then one every quarter of an hour. The scheduler calls it on each tick
// while the firm is open. tx must be a db.WithFirm transaction of that firm, and ctx must be
// able to insert jobs (queue.Insert).
func (d Deps) Check(ctx context.Context, tx pgx.Tx, firmID string, date core.Date) error {
	if date.IsZero() {
		return errors.New("followup: a check needs a date")
	}
	var runID string
	var checked *time.Time
	// The row stays locked until the commit, so a second worker waits here and then finds the
	// job of the first.
	err := tx.QueryRow(ctx, `
		insert into daily_runs (firm_id, run_date) values ($1, $2)
		on conflict (firm_id, run_date) do update set run_date = excluded.run_date
		returning id::text, checked_at`, firmID, date).Scan(&runID, &checked)
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	// A follow-up that waits without a job gets one, on every tick. A request for another look
	// that came in while the job was ending found that job still in the queue and added none.
	// This also ends the follow-ups of an earlier day that never got their turn.
	rows, err := tx.Query(ctx, "select id::text from follow_up_groups where status = 'waiting'")
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	waiting, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	for _, id := range waiting {
		if _, err := queue.Insert(ctx, tx, GroupArgs{FirmID: firmID, GroupID: id}, nil); err != nil {
			return fmt.Errorf("followup: %w", err)
		}
	}
	if checked != nil && d.Clock.Now().Before(checked.Add(every-slack)) {
		return nil
	}
	if _, err := queue.Insert(ctx, tx, CollectArgs{FirmID: firmID, RunID: runID}, nil); err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	// Our copy of Clio stands aside while a check is at work: both draw on the same allowance.
	if _, err := tx.Exec(ctx, "update daily_runs set status = 'running' where id = $1", runID); err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	return nil
}

// OnNewMessage has the follow-ups looked at again whose conversation the message arrived in:
// whether it is a reply, what the matter's fields in Clio say now, and what that means for the
// reminder. It is called for each incoming message, in the transaction that records it, and
// that transaction must be able to insert jobs.
//
// Outside business hours it does nothing. The first check after opening looks at every
// follow-up that is due.
func (d Deps) OnNewMessage(ctx context.Context, tx pgx.Tx, firmID, emailMessageID string) error {
	firm, err := db.LoadFirm(ctx, tx)
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	hours, err := rules.NewBusinessHours(firm)
	if err != nil {
		return nil // the check itself reports settings that are not valid
	}
	loc, err := firm.Location()
	if err != nil || !hours.IsOpen(d.Clock.Now()) {
		return nil
	}
	rows, err := tx.Query(ctx, `
		select g.id::text
		from email_messages m
		join follow_up_groups g on g.provider_thread_id = m.provider_thread_id and g.integration_id = m.integration_id
		join daily_runs r on r.id = g.daily_run_id
		where m.id = $1 and r.run_date = $2`, emailMessageID, core.On(d.Clock.Now(), loc))
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	groups, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	for _, id := range groups {
		// Mail can come often, so this look keeps its distance from the last one (gap).
		if err := again(ctx, tx, firmID, id, false); err != nil {
			return fmt.Errorf("followup: %w", err)
		}
	}
	return nil
}

// OnTaskCreated has the follow-up looked at again whose proposed call task a person approved,
// now that the task exists in Clio: the day's report then says "created", not "proposed".
// followUpTaskID is Clio's id of the follow-up task the proposal was about. It is called in the
// transaction that marks the approval as carried out, and that transaction must be able to
// insert jobs.
func (d Deps) OnTaskCreated(ctx context.Context, tx pgx.Tx, firmID, followUpTaskID string) error {
	firm, err := db.LoadFirm(ctx, tx)
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	loc, err := firm.Location()
	if err != nil {
		return nil // the check itself reports settings that are not valid
	}
	rows, err := tx.Query(ctx, `
		select g.id::text from follow_up_groups g join daily_runs r on r.id = g.daily_run_id
		where r.run_date = $1 and $2 = any(g.provider_task_ids)`, core.On(d.Clock.Now(), loc), followUpTaskID)
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	groups, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	for _, id := range groups {
		if err := again(ctx, tx, firmID, id, true); err != nil {
			return fmt.Errorf("followup: %w", err)
		}
	}
	return nil
}

// again has a group looked at, also when it was done. Raising wanted makes a job that is at
// work right now start over when it ends: it may have read the conversation too early.
//
// atOnce is for a look that a person or a change in Clio caused: it does not wait for the
// distance that looks for arriving mail keep from the last one.
func again(ctx context.Context, tx pgx.Tx, firmID, groupID string, atOnce bool) error {
	if _, err := tx.Exec(ctx, `
		update follow_up_groups set status = 'waiting', wanted = wanted + 1,
			looked_at = case when $2 then null else looked_at end
		where id = $1`, groupID, atOnce); err != nil {
		return err
	}
	// The day is at work again until this look has ended.
	if _, err := tx.Exec(ctx, "update daily_runs set status = 'running' where id = (select daily_run_id from follow_up_groups where id = $1)", groupID); err != nil {
		return err
	}
	_, err := queue.Insert(ctx, tx, GroupArgs{FirmID: firmID, GroupID: groupID}, nil)
	return err
}

var (
	// errDayOver means the job belongs to a day that has passed. The new day has its own.
	errDayOver = errors.New("followup: the day is over")
	// errAgain means something asked for another look while the job was at work.
	errAgain = errors.New("followup: look again")
	// errKeep means there is nothing left to look at, and what was found earlier in the day stands.
	errKeep = errors.New("followup: nothing new")
	// errGone means the follow-up or the day that a job was queued for is no longer there: the
	// firm's data was reset, or the follow-up's mailbox was deleted with its data. The job ends
	// without an error. On 29 December 2026 two such jobs, left as "running" by a restart, came
	// back twenty minutes after a reset, failed five times each and raised an alert.
	errGone = errors.New("followup: gone")
)

// toolError is a failed tool or integration, for the errors of the report.
type toolError struct {
	source string // "Gmail", "Clio" or "AI", the only sources the report has
	err    error
}

func (e *toolError) Error() string { return e.err.Error() }
func (e *toolError) Unwrap() error { return e.err }

func failed(source string, err error) error {
	if err == nil {
		return nil
	}
	return &toolError{source, err}
}

// settingError is a mistake in the firm's settings. Its text is for staff.
type settingError string

func (e settingError) Error() string { return string(e) }

// notYet asks for the job to run again after a while, without using up an attempt.
type notYet time.Duration

func (e notYet) Error() string { return "followup: not yet" }

// waitFor reports how long to wait when err only means "later".
func waitFor(err error) (time.Duration, bool) {
	var later notYet
	var mailLimit *gmail.RateLimitError
	var clioLimit *clio.RateLimitError
	switch {
	case errors.As(err, &later):
		return max(time.Duration(later), 0), true
	case errors.As(err, &mailLimit):
		return max(mailLimit.RetryAfter, time.Second), true
	case errors.As(err, &clioLimit):
		return max(clioLimit.RetryAfter, time.Second), true
	case errors.Is(err, ledger.ErrInProgress):
		return 30 * time.Second, true
	}
	return 0, false
}

// permanent reports whether trying again cannot help until a person changes something.
func permanent(err error) bool {
	var setting settingError
	return errors.As(err, &setting) || errors.Is(err, gmail.ErrNeedsReconnect) || errors.Is(err, clio.ErrNeedsReconnect) ||
		errors.Is(err, clio.ErrForbidden) || errors.Is(err, connect.ErrNotConnected) || errors.Is(err, ai.ErrNotConfigured) || errors.Is(err, drafts.ErrNoLabel) ||
		errors.Is(err, rules.ErrNoFollowUpRule)
}

// reported is true for a failed tool or a wrong setting. The report says what failed and the
// next check tries again by itself, so the job does not also go to the failed jobs: with a
// check every few minutes, an outage would fill that list. A failure of our own still does.
func reported(err error) bool {
	var tool *toolError
	return permanent(err) || errors.As(err, &tool)
}

// reportError is what the report says about a failure. The connectors' errors hold no private
// text.
func reportError(err error) core.ReportError {
	source := "Clio" // the report has no source for a failure of our own
	var tool *toolError
	isTool := errors.As(err, &tool)
	if isTool {
		source = tool.source
	}
	var setting settingError
	message := ""
	switch {
	case errors.As(err, &setting):
		message = string(setting)
	case errors.Is(err, rules.ErrNoFollowUpRule):
		message = "The firm has not set how its follow-up tasks are named, so no task was checked. Set the follow-up task rule in Settings."
	case errors.Is(err, connect.ErrNotConnected), errors.Is(err, gmail.ErrNeedsReconnect), errors.Is(err, clio.ErrNeedsReconnect):
		message = source + " is not connected, or its access has expired. An administrator must connect it again."
	case errors.Is(err, clio.ErrForbidden):
		message = "Clio refused a request for lack of a permission. An administrator checks the permissions of the Clio application, and those of the connected Clio user, and connects Clio again."
	case errors.Is(err, ai.ErrNotConfigured):
		message = "The AI provider is not set up. An administrator must complete its settings."
	case errors.Is(err, drafts.ErrNoLabel):
		message = fmt.Sprintf("The label %q does not exist in the mailbox, so no reminder was drafted. Create the label on the Connections page.", core.LabelTaskDraft)
	case !isTool:
		message = "The check failed inside the program. The failed jobs list has the details."
	case errors.Is(err, ai.ErrUnavailable):
		// It was asked once (see Work), so "also after trying again" would not be true.
		message = "The AI provider could not be reached. The next check tries again. If this stays, an administrator checks the AI provider in Settings."
	default:
		message = fmt.Sprintf("%s failed, also after trying again (%s).", source, tool.err)
	}
	return core.ReportError{Source: source, Message: message}
}

// stopped reports whether the program is shutting down. The job then goes back to the queue
// as it was, without losing an attempt.
func stopped(ctx context.Context) bool { return errors.Is(ctx.Err(), context.Canceled) }

// saving returns a context for writing down a result when the job's own time has run out.
func saving(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
}

func (d Deps) inFirm(ctx context.Context, firmID string, fn func(tx pgx.Tx) error) error {
	if err := db.WithFirm(ctx, d.Pool, firmID, fn); err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	return nil
}

// openHours returns the firm's hours and today's date there, or notYet when the firm is closed.
func (d Deps) openHours(firm core.Firm) (rules.BusinessHours, *time.Location, core.Date, error) {
	hours, err := rules.NewBusinessHours(firm)
	if err != nil {
		return hours, nil, core.Date{}, settingError("The firm's business hours or timezone are not valid. Correct them in Settings.")
	}
	loc, err := firm.Location()
	if err != nil {
		return hours, nil, core.Date{}, err
	}
	now := d.Clock.Now()
	if !hours.IsOpen(now) {
		return hours, loc, core.Date{}, notYet(hours.NextOpening(now).Sub(now))
	}
	return hours, loc, core.On(now, loc), nil
}

// withdraw closes the monitor's own items about these tasks that the latest look no longer
// raises. What a person still has to do about a follow-up is what that look found. Without
// this an item of an earlier look waits for ever: "it is unclear who the task is about" after
// staff corrected the task, "no conversation" after the firm wrote, and one "has replied" item
// for every reply in the same conversation (seen with real accounts, 28 December 2026).
//
// taskIDs are our ids of the tasks, keep the keys that still stand. keepReplies leaves the
// items about a reply alone: a look that only repeats the answer it reported before says
// nothing new about them. Proposed call tasks have a key of their own and are not touched.
func withdraw(ctx context.Context, tx pgx.Tx, taskIDs, keep []string, keepReplies bool, now time.Time) error {
	taskIDs = slices.DeleteFunc(slices.Clone(taskIDs), func(id string) bool { return id == "" })
	if len(taskIDs) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `
		update review_items set status = 'superseded', decided_at = $4
		where status = 'pending' and dedupe_key like 'followup:%' and clio_task_id = any($1::uuid[])
		  and dedupe_key <> all($2::text[]) and not ($3 and dedupe_key like 'followup:reply:%')
		returning number`, taskIDs, keep, keepReplies, now)
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	_, err = recordWithdrawn(ctx, tx, rows, "Withdrew an item that a later look at the follow-up no longer raises.")
	return err
}

// withdrawCall withdraws a proposed call task that is also about this task, which now waits for
// its custom reminder, and takes its line out of the day's report. taskID is Clio's. What the
// proposal is about is in its evidence: it can name several tasks, and the others get a proposal
// of their own at their next look.
func withdrawCall(ctx context.Context, tx pgx.Tx, runID, taskID string, now time.Time) error {
	rows, err := tx.Query(ctx, `
		update review_items r set status = 'superseded', decided_at = $2
		from clio_tasks t
		where t.provider_task_id = $1 and r.matter_id = t.matter_id and r.status = 'pending' and r.dedupe_key like 'call_task:%'
		  and r.payload -> 'evidence' @> jsonb_build_array(jsonb_build_object('source', 'Clio', 'reference', $1::text))
		returning r.number`, taskID, now)
	if err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	ids, err := recordWithdrawn(ctx, tx, rows, "Withdrew a proposed call task because staff set a custom reminder for a later day.")
	if err != nil || len(ids) == 0 {
		return err
	}
	if _, err := tx.Exec(ctx, `
		update follow_up_groups set outcome = jsonb_set(outcome, '{callTasks}', (
			select coalesce(jsonb_agg(c), '[]') from jsonb_array_elements(outcome -> 'callTasks') c
			where coalesce(c ->> 'reviewId', '') <> all($3)))
		where daily_run_id = $1 and $2 = any(provider_task_ids) and outcome is not null`, runID, taskID, ids); err != nil {
		return fmt.Errorf("followup: %w", err)
	}
	return nil
}

// recordWithdrawn writes the audit line of each item whose number is in rows, and returns the
// ids that people see.
func recordWithdrawn(ctx context.Context, tx pgx.Tx, rows pgx.Rows, why string) (ids []string, err error) {
	numbers, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("followup: %w", err)
	}
	for _, n := range numbers {
		id := fmt.Sprintf("R-%d", n)
		if err := audit.Record(ctx, tx, audit.Event{
			Type: "review.superseded", ResourceType: "review_item", ResourceID: id, Summary: why,
		}); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// raise queues an item for a person, unless a person has already dealt with the same item
// today: the monitor looks many times a day, and what staff have marked as seen must not come
// back a quarter of an hour later. It returns the id people see.
func raise(ctx context.Context, tx pgx.Tx, item store.ReviewItem, today time.Time) (string, error) {
	if item.DedupeKey != "" {
		var number int64
		err := tx.QueryRow(ctx, `
			select number from review_items
			where dedupe_key = $1 and status not in ('pending', 'superseded') and decided_at >= $2
			order by number desc limit 1`, item.DedupeKey, today).Scan(&number)
		if err == nil {
			return fmt.Sprintf("R-%d", number), nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}
	id, _, err := store.AddReviewItem(ctx, tx, item)
	return id, err
}
