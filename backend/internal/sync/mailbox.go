package sync

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
)

const (
	labelsEvery = time.Hour
	// saveEvery is how many conversations are read before what was found is saved. After a
	// long absence there can be thousands, and a job that is stopped must not start over.
	saveEvery = 50
	// overlap is how much further back than the last check a full resynchronisation looks.
	// Messages we already have are skipped, so looking too far back costs little.
	overlap = time.Hour
)

// MailboxArgs checks one Gmail mailbox for new messages.
type MailboxArgs struct {
	FirmID        string `json:"firm_id"`
	IntegrationID string `json:"integration_id"`
}

func (MailboxArgs) Kind() string                 { return "gmail_check" }
func (MailboxArgs) InsertOpts() river.InsertOpts { return oneAtATime() }

type mailboxWorker struct {
	river.WorkerDefaults[MailboxArgs]
	Deps
}

func (w *mailboxWorker) Timeout(*river.Job[MailboxArgs]) time.Duration { return 15 * time.Minute }

func (w *mailboxWorker) NextRetry(job *river.Job[MailboxArgs]) time.Time {
	return retryAt(job.Attempt, 5*time.Minute)
}

func (w *mailboxWorker) Work(ctx context.Context, job *river.Job[MailboxArgs]) error {
	firmID := job.Args.FirmID
	var c connection
	err := db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) (err error) {
		c, err = loadConnection(ctx, tx, "gmail", job.Args.IntegrationID)
		return err
	})
	if err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	if !c.connected {
		return nil // disconnected after the job was queued
	}
	mailbox, err := w.Connectors.Gmail(ctx, firmID, c.id)
	if err == nil {
		err = w.checkMail(ctx, firmID, c, mailbox)
	}
	if err == nil && w.AfterCheck != nil {
		err = w.AfterCheck(ctx, firmID, c.id, mailbox)
	}
	if err == nil {
		err = w.checkLabels(ctx, firmID, c, mailbox)
	}
	if err != nil {
		err = fmt.Errorf("sync: mailbox %s: %w", c.id, err)
	}
	return w.finish(ctx, firmID, c, err)
}

func (w *mailboxWorker) checkMail(ctx context.Context, firmID string, c connection, mailbox gmail.Client) error {
	started := w.Clock.Now()
	if c.position == "" {
		// The first check. Older mail is not imported.
		profile, err := mailbox.Profile(ctx)
		if err != nil {
			return err
		}
		_, err = w.save(ctx, firmID, c, nil, profile.Position, started)
		return err
	}

	changes, err := mailbox.Changes(ctx, c.position)
	if errors.Is(err, gmail.ErrHistoryExpired) {
		w.Log.Warn("sync: history expired, full resynchronisation", "firm_id", firmID, "integration_id", c.id)
		changes, err = mailbox.Recent(ctx, c.since.Add(-overlap))
	}
	if err != nil {
		return err
	}

	threads, wanted, err := w.unknown(ctx, firmID, c, changes.Added)
	if err != nil {
		return err
	}
	var found []core.Message
	var problems []error
	added := 0
	for i, id := range threads {
		thread, err := mailbox.Thread(ctx, id)
		switch {
		case errors.Is(err, gmail.ErrNotFound): // deleted since
		case err != nil && mustStop(ctx, err):
			return err
		case err != nil:
			// The position is not saved below, so this conversation is read again.
			problems = append(problems, err)
		case w.OnThread != nil:
			// The same: a conversation that could not be noted is read again.
			if err := w.OnThread(ctx, firmID, c.id, thread); err != nil {
				problems = append(problems, err)
			}
		}
		for _, m := range thread.Messages {
			if wanted[m.ID] && incoming(m) {
				found = append(found, m)
			}
		}
		if (i+1)%saveEvery == 0 && i+1 < len(threads) {
			n, err := w.save(ctx, firmID, c, found, "", started)
			if err != nil {
				return err
			}
			found, added = nil, added+n
		}
	}
	position := changes.Position
	if len(problems) > 0 {
		position = ""
	}
	n, err := w.save(ctx, firmID, c, found, position, started)
	if err != nil {
		return err
	}
	if added += n; added > 0 {
		w.Log.Info("sync: new messages", "firm_id", firmID, "integration_id", c.id, "count", added)
	}
	return errors.Join(problems...)
}

// incoming is false for a draft, for mail this mailbox sent (Gmail's own SENT label, which
// nobody outside can put on a message), and for spam and trash.
func incoming(m core.Message) bool {
	return !m.IsDraft && !slices.ContainsFunc(m.LabelIDs, func(label string) bool {
		return label == "DRAFT" || label == "SENT" || label == "SPAM" || label == "TRASH"
	})
}

// unknown leaves out the messages we already recorded. It returns the conversations to read,
// in the order Gmail gave them, and the ids of the messages wanted from them.
func (w *mailboxWorker) unknown(ctx context.Context, firmID string, c connection, refs []gmail.MessageRef) ([]string, map[string]bool, error) {
	if len(refs) == 0 {
		return nil, nil, nil
	}
	ids := make([]string, len(refs))
	for i, ref := range refs {
		ids[i] = ref.ID
	}
	var known []string
	err := db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `select provider_message_id from email_messages
			where integration_id = $1 and provider_message_id = any($2)`, c.id, ids)
		if err != nil {
			return err
		}
		known, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	have := make(map[string]bool, len(known))
	for _, id := range known {
		have[id] = true
	}
	var threads []string
	seen, wanted := map[string]bool{}, map[string]bool{}
	for _, ref := range refs {
		if have[ref.ID] {
			continue
		}
		wanted[ref.ID] = true
		if !seen[ref.ThreadID] {
			seen[ref.ThreadID] = true
			threads = append(threads, ref.ThreadID)
		}
	}
	return threads, wanted, nil
}

// save records messages and, when position is not empty, that the check got that far. Both
// are one transaction: a crash leaves neither, and the next check finds the messages again.
func (w *mailboxWorker) save(ctx context.Context, firmID string, c connection, messages []core.Message, position string, started time.Time) (added int, err error) {
	err = db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		for _, m := range messages {
			var id string
			err := tx.QueryRow(ctx, `
				insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, sender, subject, received_at)
				values (current_firm(), $1, $2, $3, $4, $5, $6)
				on conflict (integration_id, provider_message_id) do nothing
				returning id::text`,
				c.id, m.ID, m.ThreadID, storable(m.From.Email), storable(m.Subject), m.SentAt).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return fmt.Errorf("saving message %s: %w", m.ID, err)
			}
			added++
			if w.OnNewMessage != nil {
				if err := w.OnNewMessage(ctx, tx, firmID, id); err != nil {
					return fmt.Errorf("message %s: %w", id, err)
				}
			}
		}
		if position == "" {
			return nil
		}
		changed, err := tx.Exec(ctx, `
			update integrations set sync_position = $2, last_successful_sync_at = $3
			where id = $1 and coalesce(sync_position, '') = $4`, c.id, position, started, c.position)
		if err == nil && changed.RowsAffected() == 0 {
			err = errors.New("the saved position changed during the check")
		}
		return err
	})
	return added, err
}

// storable drops what PostgreSQL refuses in text. A sender could otherwise stop the mailbox
// with one such character in a subject.
func storable(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

func (w *mailboxWorker) checkLabels(ctx context.Context, firmID string, c connection, mailbox gmail.Client) error {
	now := w.Clock.Now()
	names := []core.GmailLabel{core.LabelTaskDraft, core.LabelEmailReplies}
	var fresh int
	err := db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "select count(*) from gmail_labels where integration_id = $1 and checked_at > $2",
			c.id, now.Add(-labelsEvery)).Scan(&fresh)
	})
	if err != nil || fresh == len(names) {
		return err
	}
	for _, name := range names {
		id, found, err := mailbox.FindLabel(ctx, name)
		if err != nil {
			return err
		}
		err = db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `
				insert into gmail_labels (firm_id, integration_id, label_name, label_id, found, checked_at)
				values (current_firm(), $1, $2, nullif($3, ''), $4, $5)
				on conflict (integration_id, label_name) do update set
					label_id = excluded.label_id, found = excluded.found, checked_at = excluded.checked_at`,
				c.id, string(name), id, found, now)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}
