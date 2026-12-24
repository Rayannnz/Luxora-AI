// Package replies answers incoming email (PRD Workflows A and B): from a new message in the
// mailbox to a labelled reply draft in its conversation, or to a reason for a person.
//
//	email_reply  handles one incoming message: reads its conversation, finds its matter, has
//	             the AI write one or two sentences, and creates the draft. One per message, and
//	             a second one when a person had to choose the matter first.
//
// Decisions are made by internal/rules. The job reads the current state before it acts and
// writes its result in one transaction, so it can be stopped and run again at any point.
// Nothing here sends email or changes anything in Clio.
package replies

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
	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/ledger"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/review"
	"luxora/backend/internal/store"
)

// Deps is what the job needs from the program.
type Deps struct {
	Pool       *pgxpool.Pool
	Connectors connect.Connectors
	Clock      core.Clock
	Log        *slog.Logger // nil means slog.Default()
}

// Register adds the worker of this package.
func Register(workers *river.Workers, deps Deps) {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	river.AddWorker(workers, &worker{Deps: deps})
}

// Args is the job that handles one incoming message. EmailMessageID is our id of it.
type Args struct {
	FirmID         string `json:"firm_id"`
	EmailMessageID string `json:"email_message_id"`
}

func (Args) Kind() string { return "email_reply" }

// InsertOpts gives a failing tool about six minutes. After that a person gets the message, and
// the job stays on the failed-jobs screen, where it can be replayed.
func (Args) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: queue.AI, MaxAttempts: 5}
}

// OnNewMessage queues the job for a message that has just been recorded. It is made for
// sync.Deps.OnNewMessage. A second call for the same message does nothing.
func OnNewMessage(ctx context.Context, tx pgx.Tx, firmID, emailMessageID string) error {
	return enqueue(ctx, tx, firmID, emailMessageID, "new")
}

// OnMatchChosen queues the answer to an email whose matter a person chose. It is made for
// review.Deps.OnMatchChosen and only writes rows. A second call for the same message does nothing.
func OnMatchChosen(ctx context.Context, tx pgx.Tx, m review.Match) error {
	if m.EmailMessageID == "" || m.Candidate.MatterID == "" {
		return errors.New("replies: the chosen match names no email or no matter")
	}
	added, err := store.SaveEmailMatch(ctx, tx, store.EmailMatch{
		EmailMessageID: m.EmailMessageID, MatterID: m.Candidate.MatterID, TaskID: m.Candidate.TaskID,
		Method: "person", Confidence: m.Candidate.Confidence,
		Evidence: []string{"A person chose this matter in " + m.ReviewID + "."}, Settled: store.MatchChosen,
	})
	if err != nil || !added {
		return err
	}
	return enqueue(ctx, tx, m.FirmID, m.EmailMessageID, "needs_review")
}

// enqueue queues the job when the message is in the given state. The update locks the row, so
// of two calls at once only one finds it in that state.
func enqueue(ctx context.Context, tx pgx.Tx, firmID, emailMessageID, from string) error {
	tag, err := tx.Exec(ctx, "update email_messages set processing_status = 'queued' where id = $1 and processing_status = $2",
		emailMessageID, from)
	if err != nil {
		return fmt.Errorf("replies: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	if _, err := queue.Insert(ctx, tx, Args{FirmID: firmID, EmailMessageID: emailMessageID}, nil); err != nil {
		return fmt.Errorf("replies: %w", err)
	}
	return nil
}

type worker struct {
	river.WorkerDefaults[Args]
	Deps
}

// Timeout covers two AI calls that each run into the longest timeout a firm can set (ten
// minutes), and the waiting that Clio's rate limit can ask for.
func (w *worker) Timeout(*river.Job[Args]) time.Duration { return 40 * time.Minute }

func (w *worker) Work(ctx context.Context, job *river.Job[Args]) error {
	r, err := w.load(ctx, job.Args)
	if err != nil || r.finished {
		return err
	}
	out, err := r.process(ctx)
	if err == nil {
		err = r.finish(ctx, out)
	}
	if err == nil {
		w.Log.Info("incoming email handled", "firm_id", r.firm.ID, "email_message_id", r.id, "status", out.status)
		return nil
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		// The program is stopping. The job goes back to the queue without losing an attempt.
		return river.JobSnooze(0)
	}
	if wait, ok := waitFor(err); ok {
		return river.JobSnooze(wait)
	}
	reason, permanent := explain(err)
	if !permanent && job.Attempt < job.MaxAttempts {
		return err
	}
	if saveErr := r.giveUp(ctx, reason); saveErr != nil {
		return errors.Join(err, saveErr)
	}
	if permanent {
		return river.JobCancel(err)
	}
	return err
}

// The states of a message that an unfinished job can find it in. A failed one is being replayed.
func unfinished(status string) bool { return status == "queued" || status == "failed" }

// outcome is what the job writes down when it is done.
type outcome struct {
	status string // the message's processing_status
	// note is the audit log's sentence. It is empty for mail that has nothing to do with a matter.
	note   string
	detail map[string]any // for the audit log: ids and short facts
	match  *store.EmailMatch
	review *store.ReviewItem
}

func skipped(note string) outcome { return outcome{status: "skipped", note: note} }

// finish writes the result once. Whoever replays the job later finds the message handled.
func (r *reply) finish(ctx context.Context, out outcome) error {
	return r.inFirm(ctx, r.firm.ID, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, "select processing_status from email_messages where id = $1 for update", r.id).Scan(&status); err != nil {
			return err
		}
		if !unfinished(status) {
			return nil
		}
		if out.match != nil {
			if _, err := store.SaveEmailMatch(ctx, tx, *out.match); err != nil {
				return err
			}
		}
		if status == "failed" && out.status != "failed" {
			// A replay succeeded, so nobody has to answer this email by hand any more.
			if _, err := tx.Exec(ctx, "update review_items set status = 'superseded' where dedupe_key = $1 and status = 'pending'",
				r.dedupe("failed")); err != nil {
				return err
			}
		}
		event := audit.Event{Type: "email." + out.status, ResourceType: "email", ResourceID: r.id, Summary: out.note, Metadata: map[string]any{}}
		for name, value := range out.detail {
			event.Metadata[name] = value
		}
		if out.review != nil {
			id, _, err := store.AddReviewItem(ctx, tx, *out.review)
			if err != nil {
				return err
			}
			event.Metadata["review_item"] = id
		}
		if out.match != nil {
			event.Metadata["matter"], event.Metadata["match_method"] = out.match.MatterID, out.match.Method
		}
		if _, err := tx.Exec(ctx, "update email_messages set processing_status = $2 where id = $1", r.id, out.status); err != nil {
			return err
		}
		if out.note == "" {
			return nil
		}
		return audit.Record(ctx, tx, event)
	})
}

// giveUp hands the message to a person. The job's own time may have run out.
func (r *reply) giveUp(ctx context.Context, reason string) error {
	ctx, cancel := saving(ctx)
	defer cancel()
	return r.finish(ctx, outcome{status: "failed", note: "An incoming email could not be handled.",
		review: r.item("manual", "failed", "An incoming email could not be handled", reason+" Read the email and answer it by hand if it needs an answer.")})
}

func saving(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
}

func (d Deps) inFirm(ctx context.Context, firmID string, fn func(tx pgx.Tx) error) error {
	if err := db.WithFirm(ctx, d.Pool, firmID, fn); err != nil {
		return fmt.Errorf("replies: %w", err)
	}
	return nil
}

// notYet asks for the job to run again after a while, without using up an attempt.
type notYet time.Duration

func (e notYet) Error() string { return "replies: not yet" }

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
		return time.Minute, true
	}
	return 0, false
}

// settingError is a mistake in the firm's settings. Its text is for staff.
type settingError string

func (e settingError) Error() string { return string(e) }

// toolError says which connection an error came from.
type toolError struct {
	source string // "Gmail", "Clio" or "The AI provider"
	err    error
}

func (e *toolError) Error() string { return "replies: " + e.err.Error() }
func (e *toolError) Unwrap() error { return e.err }

// explain says in plain words why a message could not be handled, and whether trying again is
// pointless until a person changes something.
func explain(err error) (reason string, permanent bool) {
	source := "A part of the program"
	var tool *toolError
	if errors.As(err, &tool) {
		source = tool.source
	}
	var setting settingError
	switch {
	case errors.As(err, &setting):
		return string(setting), true
	case errors.Is(err, connect.ErrNotConnected), errors.Is(err, gmail.ErrNeedsReconnect), errors.Is(err, clio.ErrNeedsReconnect):
		return source + " is not connected, or its access has expired. An administrator must connect it again.", true
	case errors.Is(err, ai.ErrNotConfigured):
		return "The AI provider is not set up. An administrator must complete its settings.", true
	case errors.Is(err, drafts.ErrNoLabel):
		return fmt.Sprintf("The label %q does not exist in the mailbox, so no draft was made. Create the label in Gmail.", core.LabelEmailReplies), true
	}
	return source + " failed, also after trying again.", false
}
