package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/inbox"
	"luxora/backend/internal/rules"
)

// The email dashboard, the email replies and the three lists of contacts (PRD FR-18, FR-19).
// What they show was kept by internal/inbox. Nothing here asks Gmail, but the preview of one
// email, which is read from Gmail when a person asks for it.

// inMailbox sends a link into Gmail through Google's account chooser with the mailbox's address,
// so that it opens in the mailbox the email is in (DECISIONS.md 16.10). Gmail by itself opens
// whichever account the browser is signed in to, without a word, when that is another one. The
// chooser goes on to the link when the browser is signed in to the mailbox, shows Google's
// sign-in with the address filled in when it is signed in to no account, and asks which account
// when it is signed in to others only. Google documents none of this.
func inMailbox(mailbox, gmail string) string {
	if mailbox == "" {
		return gmail
	}
	return "https://accounts.google.com/AccountChooser?Email=" + url.QueryEscape(mailbox) + "&continue=" + url.QueryEscape(gmail)
}

// gmailLink opens a conversation in Gmail, in the account of the mailbox it is in.
func gmailLink(mailbox, threadID string) string {
	return inMailbox(mailbox, "https://mail.google.com/mail/?authuser="+url.QueryEscape(mailbox)+"#all/"+url.PathEscape(threadID))
}

// gmailSearchLink finds one email in Gmail by its Message-ID header, for when the link to the
// conversation does not find it. It is empty for an email without that header.
func gmailSearchLink(mailbox, headerID string) string {
	id := strings.Trim(strings.TrimSpace(headerID), "<>")
	if id == "" {
		return ""
	}
	return inMailbox(mailbox, "https://mail.google.com/mail/?authuser="+url.QueryEscape(mailbox)+"#search/"+url.PathEscape("rfc822msgid:"+id))
}

type matterRef struct {
	// ClioID is Clio's id of the matter: what the Matters screen opens it by.
	ClioID      string `json:"clioId"`
	Reference   string `json:"reference"`
	Description string `json:"description"`
}

type alertMailbox struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	Connected bool   `json:"connected"`
	// LastCheckedAt is when Gmail was last asked about this mailbox. Null before the first check.
	LastCheckedAt *time.Time `json:"lastCheckedAt"`
	// Count is how many of the alerts are in this mailbox.
	Count int `json:"count"`
}

type emailAlert struct {
	ID         string     `json:"id"`
	MailboxID  string     `json:"mailboxId"`
	ReceivedAt time.Time  `json:"receivedAt"`
	AgeMinutes int        `json:"ageMinutes"`
	FromName   string     `json:"fromName"`
	FromEmail  string     `json:"fromEmail"`
	Subject    string     `json:"subject"`
	Matter     *matterRef `json:"matter"`
	// Kinds are the lists the sender stands on: "priority", "vip", "lead". Every alert is in a
	// staff mailbox, so every alert counts for the staff responders too.
	Kinds []string `json:"kinds"`
	// FollowUp is true when the firm answered earlier in the conversation and a newer email waits.
	FollowUp       bool   `json:"followUp"`
	GmailURL       string `json:"gmailUrl"`
	GmailSearchURL string `json:"gmailSearchUrl"`
}

type alertCounts struct {
	Staff    int `json:"staff"`
	Priority int `json:"priority"`
	VIP      int `json:"vip"`
	Lead     int `json:"lead"`
}

// alertTotals is the mail of the last WindowHours in the connected mailboxes the answer is about,
// whatever became of it. A conversation counts once, by its last email from outside.
type alertTotals struct {
	// Mailboxes is how many mailboxes are connected: the ones that are read.
	Mailboxes int `json:"mailboxes"`
	// Received is how many conversations got an email from outside in that time.
	Received int `json:"received"`
	// Unread is how many of them are still unread in Gmail, answered or not.
	Unread int `json:"unread"`
}

type emailAlertsAnswer struct {
	// An email is listed once it has been unread and unanswered for ResponseMinutes, and while it
	// is no older than WindowHours.
	ResponseMinutes int            `json:"responseMinutes"`
	WindowHours     int            `json:"windowHours"`
	Counts          alertCounts    `json:"counts"`
	Totals          alertTotals    `json:"totals"`
	Mailboxes       []alertMailbox `json:"mailboxes"`
	Alerts          []emailAlert   `json:"alerts"`
}

// watchedMailboxes lists the Gmail mailboxes an answer is about.
func watchedMailboxes(ctx context.Context, tx pgx.Tx, mailbox chosen) ([]alertMailbox, error) {
	rows, err := tx.Query(ctx, `
		select id::text, name, coalesce(account_reference, ''), status = 'connected', last_successful_sync_at, 0
		from integrations where provider = 'gmail' and status <> 'not_connected' and ($1 or id::text = any($2))
		order by is_default desc, name, id`, mailbox.all, append([]string{}, mailbox.ids...))
	if err != nil {
		return nil, err
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[alertMailbox])
	for i := range found {
		if at := found[i].LastCheckedAt; at != nil {
			utc := at.UTC()
			found[i].LastCheckedAt = &utc
		}
	}
	return append([]alertMailbox{}, found...), err
}

// emailAlerts lists the emails that are unread and unanswered for longer than the response time,
// oldest first. An email leaves the list when somebody reads it or the firm answers it.
func (s *Server) emailAlerts(r *http.Request) (any, error) {
	now := s.Clock.Now()
	out := emailAlertsAnswer{ResponseMinutes: int(inbox.ResponseTime / time.Minute), WindowHours: int(inbox.Window / time.Hour), Alerts: []emailAlert{}}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		mailbox, err := chosenMailbox(ctx, tx, r, user)
		if err != nil {
			return err
		}
		if out.Mailboxes, err = watchedMailboxes(ctx, tx, mailbox); err != nil {
			return err
		}
		// Only a connected mailbox: what we know about another is as old as its last check.
		err = tx.QueryRow(ctx, `
			select count(*), count(*) filter (where t.unread)
			from email_threads t
			join integrations i on i.id = t.integration_id and i.provider = 'gmail' and i.status = 'connected'
			where t.incoming_at >= $1 and t.incoming_at <= $2 and ($3 or t.integration_id::text = any($4))`,
			now.Add(-inbox.Window), now, mailbox.all, append([]string{}, mailbox.ids...)).Scan(&out.Totals.Received, &out.Totals.Unread)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			select t.id::text, t.integration_id::text, t.provider_thread_id, t.subject, t.from_name, t.from_email, t.incoming_at,
			       t.incoming_header_id, t.replied_at is not null, coalesce(i.account_reference, ''),
			       coalesce(m.provider_matter_id, ''), coalesce(m.display_reference, ''), coalesce(m.description, ''),
			       array(select c.kind from watched_contacts c where lower(c.email) = t.from_email order by c.kind)
			from email_threads t
			join integrations i on i.id = t.integration_id and i.provider = 'gmail' and i.status = 'connected'
			left join matter_threads mt on mt.integration_id = t.integration_id and mt.provider_thread_id = t.provider_thread_id and mt.state = 'linked'
			left join matters m on m.id = mt.matter_id
			where t.waiting and t.unread and t.incoming_at >= $1 and t.incoming_at <= $2 and ($3 or t.integration_id::text = any($4))
			order by t.incoming_at, t.id`,
			now.Add(-inbox.Window), now.Add(-inbox.ResponseTime), mailbox.all, append([]string{}, mailbox.ids...))
		if err != nil {
			return err
		}
		var a emailAlert
		var threadID, headerID, address string
		var matter matterRef
		_, err = pgx.ForEachRow(rows, []any{&a.ID, &a.MailboxID, &threadID, &a.Subject, &a.FromName, &a.FromEmail, &a.ReceivedAt,
			&headerID, &a.FollowUp, &address, &matter.ClioID, &matter.Reference, &matter.Description, &a.Kinds}, func() error {
			row := a
			row.ReceivedAt = row.ReceivedAt.UTC()
			row.AgeMinutes = int(now.Sub(row.ReceivedAt) / time.Minute)
			row.Kinds = append([]string{}, row.Kinds...)
			row.GmailURL, row.GmailSearchURL = gmailLink(address, threadID), gmailSearchLink(address, headerID)
			if matter.ClioID != "" {
				m := matterRef{ClioID: matter.ClioID, Reference: matter.Reference, Description: oneLine(matter.Description)}
				row.Matter = &m
			}
			out.Alerts = append(out.Alerts, row)
			a, matter = emailAlert{}, matterRef{}
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, m := range out.Mailboxes {
		if m.Connected {
			out.Totals.Mailboxes++
		}
	}
	for _, a := range out.Alerts {
		out.Counts.Staff++
		for _, kind := range a.Kinds {
			switch kind {
			case "priority":
				out.Counts.Priority++
			case "vip":
				out.Counts.VIP++
			case "lead":
				out.Counts.Lead++
			}
		}
		if at := slices.IndexFunc(out.Mailboxes, func(m alertMailbox) bool { return m.ID == a.MailboxID }); at >= 0 {
			out.Mailboxes[at].Count++
		}
	}
	return out, nil
}

// emailPreviewAnswer is one email, read from Gmail for this answer. Its text is untrusted and
// is shown as plain text only. Reading it here does not mark it as read in Gmail.
type emailPreviewAnswer struct {
	Subject  string    `json:"subject"`
	FromName string    `json:"fromName"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Cc       string    `json:"cc"`
	SentAt   time.Time `json:"sentAt"`
	Body     string    `json:"body"`
	// Verified is false when Gmail could not confirm that the email came from the address in From.
	Verified bool `json:"verified"`
	// Uncertain is true when the text may not be all that a reader sees in Gmail.
	Uncertain bool `json:"uncertain"`
}

// emailPreview reads the email of one row of the dashboard or of the email replies: the last one
// in the conversation that the firm did not send.
func (s *Server) emailPreview(r *http.Request) (any, error) {
	id, err := uuidIn(r, "id")
	if err != nil {
		return nil, err
	}
	var firmID, mailboxID, threadID, messageID string
	err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		firmID = user.FirmID
		allowed, err := mayUse(ctx, tx, user)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, "select integration_id::text, provider_thread_id, incoming_message_id from email_threads where id = $1 and incoming_at is not null", id).
			Scan(&mailboxID, &threadID, &messageID)
		// A conversation of a mailbox that is not theirs is not there for them.
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !allowed.has(mailboxID) {
			return errNotFound
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	gone := &apiError{status: http.StatusNotFound, code: "not_found", message: "This email is no longer in the mailbox."}
	thread, err := s.readThread(r.Context(), firmID, mailboxID, threadID)
	switch {
	case errors.Is(err, gmail.ErrNotFound):
		return nil, gone
	case err != nil:
		s.Log.Warn("an email could not be read for its preview", "email_thread", id, "error", err.Error())
		return nil, gmailUnavailable(err, "this email cannot be shown")
	}
	at := slices.IndexFunc(thread.Messages, func(m core.Message) bool { return m.ID == messageID })
	if at < 0 {
		return nil, gone
	}
	m := thread.Messages[at]
	return emailPreviewAnswer{Subject: m.Subject, FromName: m.From.Name, From: m.From.Email, To: emails(m.To), Cc: emails(m.Cc),
		SentAt: m.SentAt.UTC(), Body: m.Body, Verified: m.SenderAuthenticated, Uncertain: m.BodyUncertain}, nil
}

// mostReplies is how many conversations the email replies list: the latest ones.
const mostReplies = 500

type emailReply struct {
	ID        string `json:"id"`
	MailboxID string `json:"mailboxId"`
	// State is "awaiting" (somebody else wrote last, and no draft waits), "in_progress" (somebody
	// else wrote last, and a draft waits in the conversation) or "completed" (the firm wrote last).
	// A draft never makes a conversation completed.
	State     string     `json:"state"`
	Subject   string     `json:"subject"`
	FromName  string     `json:"fromName"`
	FromEmail string     `json:"fromEmail"`
	Matter    *matterRef `json:"matter"`
	// ReceivedAt is when the last email from outside arrived.
	ReceivedAt time.Time `json:"receivedAt"`
	// RepliedAt and RepliedBy are the firm's last email in the conversation: null when it never
	// wrote in it. For a conversation that waits, that email is older than the one from outside.
	RepliedAt *time.Time    `json:"repliedAt"`
	RepliedBy *sentByAnswer `json:"repliedBy"`
	Unread    bool          `json:"unread"`
	// ThreadID is Gmail's id of the conversation.
	ThreadID string `json:"threadId"`
	GmailURL string `json:"gmailUrl"`
}

type emailRepliesAnswer struct {
	Mailboxes []alertMailbox `json:"mailboxes"`
	Replies   []emailReply   `json:"replies"`
}

// emailReplies lists the conversations in which somebody outside the firm wrote, the latest
// first, with what the firm did after it. Only a connected mailbox, as on the dashboard: what we
// know about another is as old as its last check, and "awaiting" or "completed" would be a guess.
func (s *Server) emailReplies(r *http.Request) (any, error) {
	out := emailRepliesAnswer{Replies: []emailReply{}}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		mailbox, err := chosenMailbox(ctx, tx, r, user)
		if err != nil {
			return err
		}
		if out.Mailboxes, err = watchedMailboxes(ctx, tx, mailbox); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			select t.id::text, t.integration_id::text, t.provider_thread_id, t.subject, t.from_name, t.from_email, t.incoming_at,
			       t.waiting, t.has_draft, t.unread, t.replied_at, t.replied_by, coalesce(i.account_reference, ''),
			       coalesce(m.provider_matter_id, ''), coalesce(m.display_reference, ''), coalesce(m.description, '')
			from email_threads t
			join integrations i on i.id = t.integration_id and i.provider = 'gmail' and i.status = 'connected'
			left join matter_threads mt on mt.integration_id = t.integration_id and mt.provider_thread_id = t.provider_thread_id and mt.state = 'linked'
			left join matters m on m.id = mt.matter_id
			where t.incoming_at is not null and ($1 or t.integration_id::text = any($2))
			order by greatest(t.incoming_at, coalesce(t.replied_at, t.incoming_at)) desc, t.id limit $3`,
			mailbox.all, append([]string{}, mailbox.ids...), mostReplies)
		if err != nil {
			return err
		}
		var e emailReply
		var waiting, draft bool
		var address string
		var by *rules.SentBy
		var matter matterRef
		_, err = pgx.ForEachRow(rows, []any{&e.ID, &e.MailboxID, &e.ThreadID, &e.Subject, &e.FromName, &e.FromEmail, &e.ReceivedAt,
			&waiting, &draft, &e.Unread, &e.RepliedAt, &by, &address, &matter.ClioID, &matter.Reference, &matter.Description}, func() error {
			row := e
			switch {
			case waiting && draft:
				row.State = "in_progress"
			case waiting:
				row.State = "awaiting"
			default:
				row.State = "completed"
			}
			row.ReceivedAt = row.ReceivedAt.UTC()
			if row.RepliedAt != nil {
				at := row.RepliedAt.UTC()
				row.RepliedAt = &at
			}
			if by != nil {
				row.RepliedBy = &sentByAnswer{How: by.How, Name: by.Name, Address: by.Address}
			}
			row.GmailURL = gmailLink(address, row.ThreadID)
			if matter.ClioID != "" {
				m := matterRef{ClioID: matter.ClioID, Reference: matter.Reference, Description: oneLine(matter.Description)}
				row.Matter = &m
			}
			out.Replies = append(out.Replies, row)
			e, by, matter = emailReply{}, nil, matterRef{}
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, e := range out.Replies {
		if at := slices.IndexFunc(out.Mailboxes, func(m alertMailbox) bool { return m.ID == e.MailboxID }); at >= 0 {
			out.Mailboxes[at].Count++
		}
	}
	return out, nil
}
