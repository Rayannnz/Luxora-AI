// Package conversations keeps the list of each matter's email conversations (PRD FR-17).
//
// A conversation becomes a matter's in three ways: the reply workflow matched an email of it
// (store.SaveEmailMatch), the follow-up monitor follows up on the matter in it, or the firm
// itself wrote in it and its own words or its recipient name one matter (rules.LinkSent, here).
// For each such conversation the firm keeps who is in it and when (rules.Summarise), never
// what was said: the text is read from Gmail when a person looks.
//
//	conversations_sweep  every two minutes, around the clock: reads the conversations that were
//	                     linked but never read, a few at a time, and looks at the drafts of new
//	                     conversations that wait in Gmail (newthread.go). Reading is not a
//	                     business action, so business hours do not apply (PRD FR-10).
//
// The only things written to Gmail are in newthread.go: the draft of one new conversation that
// a person asked for, and the label on it once a person has sent it.
package conversations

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

	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/secrets"
	"luxora/backend/internal/store"
)

type Deps struct {
	Pool       *pgxpool.Pool
	Connectors connect.Connectors
	Clock      core.Clock
	Log        *slog.Logger
	// Box reads the files that wait for the draft of a new conversation.
	Box *secrets.Box
}

// Register adds the worker of this package. The program must also pass PeriodicJobs to the
// queue, and give OnThread to the mailbox check.
func Register(workers *river.Workers, deps Deps) {
	river.AddWorker(workers, &sweepWorker{Deps: deps})
	river.AddWorker(workers, &contextWorker{Deps: deps})
	river.AddWorker(workers, &newThreadWorker{Deps: deps})
}

const (
	sweepEvery = 2 * time.Minute
	// perSweep is how many conversations of one firm a sweep reads. Each is one request to Gmail.
	perSweep = 20
)

func PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(
		river.PeriodicInterval(sweepEvery),
		func() (river.JobArgs, *river.InsertOpts) { return SweepArgs{}, nil },
		&river.PeriodicJobOpts{ID: "conversations_sweep"},
	)}
}

// OnThread is called by the mailbox check with each conversation it has just read, because a
// message in it is new: one that arrived, or one that the firm sent.
func (d Deps) OnThread(ctx context.Context, firmID, mailboxID string, thread core.Thread) error {
	err := db.WithFirm(ctx, d.Pool, firmID, func(tx pgx.Tx) error { return note(ctx, tx, mailboxID, thread) })
	if err != nil {
		return fmt.Errorf("conversations: %w", err)
	}
	return nil
}

// note keeps the summary of a conversation that is a matter's. One that is no matter's yet,
// and in which the firm itself wrote, is linked when rules.LinkSent can tell the matter.
func note(ctx context.Context, tx pgx.Tx, mailboxID string, thread core.Thread) error {
	var how string // "" when the conversation is no matter's yet
	err := tx.QueryRow(ctx, "select coalesce((select link_method from matter_threads where integration_id = $1 and provider_thread_id = $2), '')",
		mailboxID, thread.ID).Scan(&how)
	if err != nil {
		return err
	}
	linked := how != ""
	// Most mail has nothing to do with a matter, and the mailbox check passes all of it.
	sent := slices.ContainsFunc(thread.Messages, func(m core.Message) bool { return !m.IsDraft && slices.Contains(m.LabelIDs, "SENT") })
	if !linked && !sent {
		return nil
	}
	who, err := store.LoadSenders(ctx, tx, mailboxID, thread)
	if err != nil {
		return err
	}
	addresses, err := store.FirmAddresses(ctx, tx)
	if err != nil {
		return err
	}
	summary := rules.Summarise(thread, who.Mailbox, addresses, who.Staff, who.Ours)
	// A link that was made from an address alone is tried again: the firm may have written about
	// a matter that was not known yet, and its own words name that matter by now. Whether the
	// link changes is store.LinkThread's to say.
	if !linked || sent && how == string(rules.MatchSenderAddress) {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		matters, err := store.KnownMatters(ctx, tx)
		if err != nil {
			return err
		}
		candidates := make([]rules.MatchCandidate, len(matters))
		for i, m := range matters {
			candidates[i] = m.MatchCandidate
		}
		if match, ok := rules.LinkSent(firm, thread, addresses, candidates); ok {
			err = store.LinkThread(ctx, tx, store.ThreadLink{IntegrationID: mailboxID, ThreadID: thread.ID, MatterProviderID: match.MatterID,
				Method: match.Method, Confidence: match.Confidence})
			if err != nil {
				return err
			}
			linked = true
		}
	}
	if !linked {
		return nil
	}
	_, err = store.SaveThreadSummary(ctx, tx, mailboxID, thread.ID, summary)
	return err
}

// SweepArgs has no firm: the job looks at every firm.
type SweepArgs struct{}

func (SweepArgs) Kind() string { return "conversations_sweep" }

// InsertOpts: one sweep at a time. A failed one is not tried again, because the next one reads
// the same conversations.
func (SweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
		rivertype.JobStateRetryable, rivertype.JobStateScheduled,
	}}}
}

type sweepWorker struct {
	river.WorkerDefaults[SweepArgs]
	Deps
}

func (w *sweepWorker) Work(ctx context.Context, _ *river.Job[SweepArgs]) error {
	firms, err := db.SystemFirms(ctx, w.Pool)
	if err != nil {
		return fmt.Errorf("conversations: %w", err)
	}
	var problems []error
	for _, firm := range firms {
		if err := errors.Join(w.firm(ctx, firm.ID), w.watch(ctx, firm.ID)); err != nil {
			problems = append(problems, fmt.Errorf("conversations: firm %s: %w", firm.ID, err))
		}
	}
	return errors.Join(problems...)
}

// firm reads the conversations of one firm that are a matter's but were never read: the ones
// that were there before this feature, and the ones another workflow has just linked.
func (w *sweepWorker) firm(ctx context.Context, firmID string) error {
	type unread struct{ ID, MailboxID, ThreadID string }
	var todo []unread
	err := db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select t.id::text, t.integration_id::text, t.provider_thread_id
			from matter_threads t join integrations i on i.id = t.integration_id
			where t.summarised_at is null and i.status = 'connected'
			order by t.created_at, t.id limit $1`, perSweep)
		if err != nil {
			return err
		}
		todo, err = pgx.CollectRows(rows, pgx.RowToStructByPos[unread])
		return err
	})
	if err != nil {
		return err
	}
	var problems []error
	mailboxes := map[string]gmail.Client{}
	for _, t := range todo {
		mailbox, known := mailboxes[t.MailboxID]
		if !known {
			// A mailbox that cannot be opened is tried again at the next sweep.
			if mailbox, err = w.Connectors.Gmail(ctx, firmID, t.MailboxID); err != nil {
				mailbox = nil
				problems = append(problems, err)
			}
			mailboxes[t.MailboxID] = mailbox
		}
		if mailbox == nil {
			continue
		}
		thread, err := mailbox.Thread(ctx, t.ThreadID)
		switch {
		case errors.Is(err, gmail.ErrNotFound):
			// Deleted in Gmail. It stays a matter's, with nothing known about it.
			err = db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, "update matter_threads set summarised_at = now() where id = $1", t.ID)
				return err
			})
		case err == nil:
			err = db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error { return note(ctx, tx, t.MailboxID, thread) })
		}
		if err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}
