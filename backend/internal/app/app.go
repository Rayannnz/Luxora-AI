// Package app puts the features together: which workers a worker process runs, and what
// each is given. The program and the end-to-end tests both use it, so the tests run the
// wiring that really ships.
package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"luxora/backend/internal/alerts"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/conversations"
	"luxora/backend/internal/core"
	"luxora/backend/internal/evaluation"
	"luxora/backend/internal/followup"
	"luxora/backend/internal/inbox"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/replies"
	"luxora/backend/internal/review"
	"luxora/backend/internal/secrets"
	firmsync "luxora/backend/internal/sync"
)

// Deps is what the features need from the program.
type Deps struct {
	Pool       *pgxpool.Pool
	Connectors connect.Connectors
	Clock      core.Clock
	Log        *slog.Logger
	// Box reads the files that wait for the draft of a new conversation.
	Box *secrets.Box
	// AlertWebhookURL is where alerts are also posted. Empty means the audit log and the
	// program's log only.
	AlertWebhookURL string
}

// Workers adds every feature's workers and returns the periodic jobs to give the queue.
// Without those, nothing ever starts.
func Workers(workers *river.Workers, d Deps) ([]*river.PeriodicJob, error) {
	river.AddWorker(workers, &queue.PingWorker{})
	monitor := followup.Deps{Pool: d.Pool, Connectors: d.Connectors, Clock: d.Clock, Log: d.Log}
	followup.Register(workers, monitor)
	threads := conversations.Deps{Pool: d.Pool, Connectors: d.Connectors, Clock: d.Clock, Log: d.Log, Box: d.Box}
	conversations.Register(workers, threads)
	// What the email dashboard shows: who wrote last in each conversation, and what the firm did.
	watched := inbox.Deps{Pool: d.Pool, Clock: d.Clock, Log: d.Log}
	firmsync.Register(workers, firmsync.Deps{Pool: d.Pool, Connectors: d.Connectors, Clock: d.Clock, Log: d.Log,
		// Each conversation the mailbox check reads is noted under its matter, when it has one,
		// and for the email dashboard. One that fails does not keep the other from its note.
		OnThread: func(ctx context.Context, firmID, mailboxID string, thread core.Thread) error {
			return errors.Join(threads.OnThread(ctx, firmID, mailboxID, thread), watched.OnThread(ctx, firmID, mailboxID, thread))
		},
		// After each check, which emails are still unread and which conversations hold a draft.
		AfterCheck: watched.AfterCheck,
		// The follow-up monitor looks at the due tasks all through the firm's day.
		CheckFollowUps: monitor.Check,
		// Each new email goes to the reply workflow, and to the monitor: it may answer a follow-up.
		OnNewMessage: func(ctx context.Context, tx pgx.Tx, firmID, emailMessageID string) error {
			if err := replies.OnNewMessage(ctx, tx, firmID, emailMessageID); err != nil {
				return err
			}
			return monitor.OnNewMessage(ctx, tx, firmID, emailMessageID)
		}})
	replies.Register(workers, replies.Deps{Pool: d.Pool, Connectors: d.Connectors, Clock: d.Clock, Log: d.Log})
	review.Register(workers, review.Deps{Pool: d.Pool, Connectors: d.Connectors, Clock: d.Clock,
		// When a person says which matter an unclear email belongs to, the reply workflow goes on.
		OnMatchChosen: replies.OnMatchChosen,
		// When an approved call task exists in Clio, the monitor says so in the day's report.
		OnTaskCreated: monitor.OnTaskCreated})
	// The evaluation an administrator starts from the AI provider's settings.
	evaluation.Register(workers, evaluation.Deps{Pool: d.Pool, Connectors: d.Connectors, Clock: d.Clock, Log: d.Log})
	if err := alerts.Register(workers, alerts.Deps{Pool: d.Pool, Clock: d.Clock, Log: d.Log, WebhookURL: d.AlertWebhookURL}); err != nil {
		return nil, err
	}
	return slices.Concat(firmsync.PeriodicJobs(), alerts.PeriodicJobs(), conversations.PeriodicJobs()), nil
}
