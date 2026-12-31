// Package inbox keeps what the email dashboard and the email replies show (PRD FR-18, FR-19): for
// each conversation of a connected mailbox, who wrote last, whether Gmail still marks it unread,
// and what the firm did after it. It keeps no email text, sends nothing and changes nothing in
// Gmail. It only reads, so business hours do not apply (PRD FR-10).
//
// Two things feed it, both from the check of a mailbox (internal/sync):
//
//	OnThread    each conversation the check has just read because a message in it is new
//	AfterCheck  two searches after every check: which conversations are unread, which hold a draft
package inbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

const (
	// Window is how far back the dashboard looks: an unread email older than this is no longer
	// listed, and its unread mark is no longer followed.
	Window = 24 * time.Hour
	// ResponseTime is how long an email may stay unread and unanswered before it is listed.
	ResponseTime = 60 * time.Minute

	// mostUnread and mostDrafts are how many conversations one search asks Gmail for.
	mostUnread, mostDrafts = 200, 500
	// perCheck is how many conversations one check reads because Gmail lists them as unread and
	// we have never read them: the mail that was there before the mailbox was connected. Each is
	// one request to Gmail, and the next check goes on with the rest.
	perCheck = 25
)

type Deps struct {
	Pool  *pgxpool.Pool
	Clock core.Clock
	Log   *slog.Logger
}

// OnThread is called by the mailbox check with each conversation it has just read.
func (d Deps) OnThread(ctx context.Context, firmID, mailboxID string, thread core.Thread) error {
	err := db.WithFirm(ctx, d.Pool, firmID, func(tx pgx.Tx) error { return note(ctx, tx, mailboxID, thread) })
	if err != nil {
		return fmt.Errorf("inbox: %w", err)
	}
	return nil
}

// note keeps what the conversation says about answering. Every conversation gets a row, one of
// the firm's own mail too, so that AfterCheck knows it was read and does not read it again.
func note(ctx context.Context, tx pgx.Tx, mailboxID string, thread core.Thread) error {
	if len(thread.Messages) == 0 {
		return nil
	}
	addresses, err := store.FirmAddresses(ctx, tx)
	if err != nil {
		return err
	}
	a := rules.ReadAnswering(thread, addresses)
	subject := thread.Messages[0].Subject
	var fromName, fromEmail, messageID, headerID string
	var incomingAt, repliedAt *time.Time
	if a.HasIncoming {
		at := a.Incoming.SentAt
		incomingAt, subject = &at, a.Incoming.Subject
		fromName, fromEmail = a.Incoming.From.Name, strings.ToLower(strings.TrimSpace(a.Incoming.From.Email))
		messageID, headerID = a.Incoming.ID, a.Incoming.MessageIDHeader
	}
	var repliedBy *rules.SentBy
	if a.HasReply {
		at := a.Reply.SentAt
		repliedAt = &at
		who, err := store.LoadSenders(ctx, tx, mailboxID, thread)
		if err != nil {
			return err
		}
		by, ok := rules.Attribution(a.Reply, who.Mailbox, who.Staff, who.Ours[a.Reply.ID])
		if !ok {
			// A colleague answered from a mailbox of their own, and Gmail verified the address.
			// That proves the address and not the person.
			by = rules.SentBy{How: rules.SentUnknown, Address: strings.ToLower(strings.TrimSpace(a.Reply.From.Email))}
		}
		repliedBy = &by
	}
	_, err = tx.Exec(ctx, `
		insert into email_threads (firm_id, integration_id, provider_thread_id, subject, from_name, from_email,
			incoming_message_id, incoming_header_id, incoming_at, waiting, unread, replied_at, replied_by, has_draft)
		values (current_firm(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		on conflict (integration_id, provider_thread_id) do update
		set subject = excluded.subject, from_name = excluded.from_name, from_email = excluded.from_email,
		    incoming_message_id = excluded.incoming_message_id, incoming_header_id = excluded.incoming_header_id,
		    incoming_at = excluded.incoming_at, waiting = excluded.waiting, unread = excluded.unread,
		    replied_at = excluded.replied_at, replied_by = excluded.replied_by, has_draft = excluded.has_draft, updated_at = now()`,
		mailboxID, thread.ID, storable(subject, 300), storable(fromName, 200), storable(fromEmail, 320), messageID, storable(headerID, 998),
		incomingAt, a.Waiting, a.Unread(), repliedAt, repliedBy, a.Draft)
	if err != nil {
		return fmt.Errorf("saving a conversation: %w", err)
	}
	return nil
}

// storable drops what PostgreSQL refuses in text and cuts a header that somebody made very long.
func storable(s string, most int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
	if len(s) > most {
		s = strings.ToValidUTF8(s[:most], "")
	}
	return s
}

// AfterCheck is called after each check of a mailbox. It asks Gmail which conversations hold an
// unread email of the last day and which hold a draft, and brings our rows in line: an email that
// somebody read leaves the dashboard, and a draft that somebody discarded no longer counts as work
// in progress. Neither shows in the history the check itself reads.
//
// ponytail: unread is followed for a whole conversation, not for one email of it. A conversation
// with two emails from outside in one day stays listed until both are read. Read the labels of the
// one email (a request for each conversation) if that ever misleads someone.
func (d Deps) AfterCheck(ctx context.Context, firmID, mailboxID string, mailbox gmail.Client) error {
	since := d.Clock.Now().Add(-Window)
	unread, err := mailbox.SearchThreads(ctx, "is:unread in:inbox after:"+strconv.FormatInt(since.Unix(), 10), mostUnread)
	if err != nil {
		return fmt.Errorf("inbox: %w", err)
	}
	drafts, err := mailbox.SearchThreads(ctx, "in:draft", mostDrafts)
	if err != nil {
		return fmt.Errorf("inbox: %w", err)
	}
	// A list that is nil would be NULL in "= any(...)" below, and so would every answer.
	unread, drafts = append([]string{}, unread...), append([]string{}, drafts...)
	// A full answer may have left conversations out. Then nothing is taken for read or for
	// discarded on the strength of its not being named.
	allUnread, allDrafts := len(unread) < mostUnread, len(drafts) < mostDrafts
	if !allUnread || !allDrafts {
		d.Log.Warn("inbox: Gmail named more conversations than one search asks for", "firm_id", firmID, "integration_id", mailboxID,
			"unread", len(unread), "drafts", len(drafts))
	}

	var unknown []string
	err = db.WithFirm(ctx, d.Pool, firmID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			update email_threads set unread = (provider_thread_id = any($2)), updated_at = now()
			where integration_id = $1 and incoming_at >= $3
			  and unread is distinct from (provider_thread_id = any($2)) and ($4 or provider_thread_id = any($2))`,
			mailboxID, unread, since, allUnread)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			update email_threads set has_draft = (provider_thread_id = any($2)), updated_at = now()
			where integration_id = $1
			  and has_draft is distinct from (provider_thread_id = any($2)) and ($3 or provider_thread_id = any($2))`,
			mailboxID, drafts, allDrafts)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "select provider_thread_id from email_threads where integration_id = $1 and provider_thread_id = any($2)", mailboxID, unread)
		if err != nil {
			return err
		}
		known, err := pgx.CollectRows(rows, pgx.RowTo[string])
		unknown = slices.DeleteFunc(slices.Clone(unread), func(id string) bool { return slices.Contains(known, id) })
		return err
	})
	if err != nil {
		return fmt.Errorf("inbox: %w", err)
	}

	var problems []error
	for _, id := range unknown[:min(len(unknown), perCheck)] {
		thread, err := mailbox.Thread(ctx, id)
		switch {
		case errors.Is(err, gmail.ErrNotFound): // deleted since the search
			continue
		case err != nil:
			// The rest would fail the same way, and the next check finds them again.
			return errors.Join(append(problems, fmt.Errorf("inbox: %w", err))...)
		}
		if err := d.OnThread(ctx, firmID, mailboxID, thread); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}
