// Package drafts creates a labelled reply draft in Gmail, or leaves nothing behind (PRD FR-08).
// It also holds Send, the one place in the product that sends email (PRD FR-09).
//
// Gmail cannot label a draft, so the label goes on the message the draft replies to. That
// makes the order free, and it is label first, then draft: whatever fails or crashes in
// between, a draft without its label cannot exist, and there is never one to clean up. The
// worst case is a labelled conversation whose draft follows with the next attempt.
package drafts

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/ledger"
)

// Reply is one draft to create.
type Reply struct {
	// Key is the idempotency key of the draft, from the rules package: ReminderDraftKey or
	// ReplyDraftKey.
	Key     string
	ReplyTo core.Message // read from Gmail just now
	To, Cc  []core.Address
	Body    string // from rules.ComposeEmail
	Label   core.GmailLabel
	Summary string // the audit log's sentence; no email text
}

var (
	// ErrNoLabel means the mailbox does not have the label. Nothing was written. Retrying does
	// not help until the label exists.
	ErrNoLabel = errors.New("drafts: the Gmail label does not exist in the mailbox")
	// ErrCannotReply means no draft in this conversation can answer this message. Nothing was
	// left in Gmail. Queue it for a person.
	ErrCannotReply = errors.New("drafts: the message cannot be answered with a draft")
	// ErrLeftBehind means Gmail put the draft outside the conversation and it could not be
	// removed. A person must delete it.
	ErrLeftBehind = errors.New("drafts: a draft outside the conversation could not be removed")
)

// limit is well under the time the ledger holds a claim, so no second worker can start the
// same draft while this one is still at it.
const limit = 3 * time.Minute

// Create labels the message and creates the draft that replies to it, once per key. already is
// true when an earlier call made the draft. The ID of the draft is then the saved one; it is
// empty when that call crashed before it could save it, because Gmail names only the message of
// a draft found in a thread.
//
// Check business hours just before calling. ledger.ErrInProgress, a gmail.RateLimitError and
// other errors pass through: retry with the same key.
func Create(ctx context.Context, pool *pgxpool.Pool, mailbox gmail.Client, firmID string, r Reply) (draft gmail.Draft, already bool, err error) {
	if err := answerable(r); err != nil {
		return gmail.Draft{}, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	labelID, found, err := mailbox.FindLabel(ctx, r.Label)
	if err != nil {
		return gmail.Draft{}, false, err
	}
	if !found {
		return gmail.Draft{}, false, ErrNoLabel
	}

	draft.ThreadID = r.ReplyTo.ThreadID
	action := ledger.Action{Key: r.Key, Type: "gmail.create_draft", TargetID: r.ReplyTo.ThreadID, Summary: r.Summary}
	reference, already, err := ledger.Do(ctx, pool, firmID, action,
		func(ctx context.Context) (string, bool, error) {
			thread, err := mailbox.Thread(ctx, r.ReplyTo.ThreadID)
			if err != nil {
				return "", false, err
			}
			for _, m := range thread.Messages {
				if m.IsDraft && looksLike(m, r) {
					return foundMessage + m.ID, true, nil
				}
			}
			return "", false, nil
		},
		func(ctx context.Context) (string, error) {
			// Adding a label twice changes nothing, so this needs no ledger entry of its own.
			if err := mailbox.AddLabel(ctx, r.ReplyTo.ID, labelID); err != nil {
				return "", err
			}
			created, err := mailbox.CreateReplyDraft(ctx, r.ReplyTo, r.To, r.Cc, r.Body)
			if err != nil {
				return "", err
			}
			if created.ThreadID != r.ReplyTo.ThreadID {
				if err := remove(ctx, mailbox, created.ID); err != nil {
					return "", ErrLeftBehind
				}
				return "", fmt.Errorf("%w: Gmail put the draft in another conversation", ErrCannotReply)
			}
			draft = created
			return created.ID, nil
		})
	if err != nil {
		return gmail.Draft{}, false, err
	}
	if messageID, ok := strings.CutPrefix(reference, foundMessage); ok {
		draft.MessageID = messageID
	} else {
		draft.ID = reference
	}
	return draft, already, recordLabel(ctx, pool, firmID, r.Key, r.Label, labelID, r.ReplyTo, reference, "the conversation of a draft")
}

// What is sent, as the ledger names it. The two are told apart so that the answers sent in a
// conversation can be counted without the reminders.
const (
	Reminder = "gmail.send_reminder"
	Answer   = "gmail.send_answer"
)

// Sending is one draft to send.
type Sending struct {
	// Type is Reminder or Answer.
	Type string
	// Key is the idempotency key of the sending, from rules.SendKey.
	Key string
	// DraftID is Gmail's id of the draft, as Create returned it.
	DraftID string
	ReplyTo core.Message // the message the draft answers
	Body    string       // the text the system wrote in the draft
	Label   core.GmailLabel
	Summary string // the audit log's sentence; no email text
	// Approval names the approval and the person behind a sending that a person approved in
	// the review queue. Empty when the system sends what passed every check by itself.
	Approval ledger.Action
}

// ErrNotOurs means the draft is no longer in the conversation as the system wrote it: a person
// changed, sent or deleted it. Nothing was sent. What a person touched is theirs.
var ErrNotOurs = errors.New("drafts: the draft is gone or was changed by a person")

// Send sends a draft that Create made, once per key, and puts the label on the sent message
// too (PRD FR-08: every draft or sent message is labelled). It returns the id of the sent
// message. already is true when the draft had been sent before, by an earlier call or by a
// person in Gmail.
//
// This is the only caller of gmail.Client.SendDraft, and so the only place that sends email.
// Call it only for a firm whose administrator switched sending on, and check business hours
// just before. It sends only what the system wrote: the draft is read again first, and one
// that a person changed is left alone (ErrNotOurs).
//
// ErrNoLabel, ledger.ErrInProgress, a gmail.RateLimitError and other errors pass through: retry
// with the same key.
//
// ponytail: between that last look and the sending a person could still save a change to the
// draft in Gmail, and the change would be sent. The gap is one request long. Gmail has no
// "send only if unchanged".
func Send(ctx context.Context, pool *pgxpool.Pool, mailbox gmail.Client, firmID string, s Sending) (messageID string, already bool, err error) {
	if (s.Type != Reminder && s.Type != Answer) || s.Key == "" || s.DraftID == "" || s.Body == "" || s.Label == "" || s.Summary == "" || s.ReplyTo.ThreadID == "" {
		return "", false, errors.New("drafts: a sending needs a type, a key, a draft, its text, a label and a summary")
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	labelID, found, err := mailbox.FindLabel(ctx, s.Label)
	if err != nil {
		return "", false, err
	}
	if !found {
		return "", false, ErrNoLabel
	}

	asWritten := Reply{ReplyTo: s.ReplyTo, Body: s.Body}
	action := s.Approval
	action.Key, action.Type, action.TargetID, action.Summary = s.Key, s.Type, s.ReplyTo.ThreadID, s.Summary
	messageID, already, err = ledger.Do(ctx, pool, firmID, action,
		func(ctx context.Context) (string, bool, error) {
			thread, err := mailbox.Thread(ctx, s.ReplyTo.ThreadID)
			if err != nil {
				return "", false, err
			}
			for _, m := range thread.Messages {
				if !m.IsDraft && slices.Contains(m.LabelIDs, "SENT") && looksLike(m, asWritten) {
					return m.ID, true, nil
				}
			}
			return "", false, nil
		},
		func(ctx context.Context) (string, error) {
			thread, err := mailbox.Thread(ctx, s.ReplyTo.ThreadID)
			if err != nil {
				return "", err
			}
			if !slices.ContainsFunc(thread.Messages, func(m core.Message) bool {
				return m.IsDraft && looksLike(m, asWritten) && sameText(m.Body, s.Body)
			}) {
				return "", ErrNotOurs
			}
			sent, err := mailbox.SendDraft(ctx, s.DraftID)
			if errors.Is(err, gmail.ErrNotFound) {
				return "", ErrNotOurs
			}
			return sent, err
		})
	if err != nil {
		return "", false, err
	}
	// After the ledger, not inside it: when this fails, the next attempt finds the message
	// sent and still comes here. Adding a label twice changes nothing.
	if err := mailbox.AddLabel(ctx, messageID, labelID); err != nil {
		return "", false, err
	}
	return messageID, already, recordLabel(ctx, pool, firmID, s.Key, s.Label, labelID,
		core.Message{ID: messageID, ThreadID: s.ReplyTo.ThreadID}, messageID, "a sent message")
}

// sameText compares two bodies word by word. Gmail may wrap lines differently from how they
// were written.
func sameText(a, b string) bool {
	return slices.Equal(strings.Fields(a), strings.Fields(b))
}

// foundMessage marks a ledger reference that is the id of a draft's message, not of the draft.
const foundMessage = "message:"

var messageID = regexp.MustCompile(`^<[^<>\s]+>$`)

// answerable refuses what the Gmail adapter would refuse, before anything is written and with
// an error the caller can tell from a passing one.
func answerable(r Reply) error {
	switch {
	case r.Key == "" || r.Body == "" || r.Label == "" || r.Summary == "":
		return errors.New("drafts: a reply needs a key, a body, a label and a summary")
	case r.ReplyTo.IsDraft || r.ReplyTo.ThreadID == "" || !messageID.MatchString(r.ReplyTo.MessageIDHeader):
		return fmt.Errorf("%w: it has no valid Message-ID", ErrCannotReply)
	case strings.ContainsAny(r.ReplyTo.Subject, "\r\n\x00"):
		return fmt.Errorf("%w: its subject has a line break", ErrCannotReply)
	case len(r.To) == 0:
		return fmt.Errorf("%w: it has no recipient", ErrCannotReply)
	}
	for _, a := range slices.Concat(r.To, r.Cc) {
		parsed, err := mail.ParseAddress(a.Email)
		if err != nil || parsed.Address != a.Email || strings.ContainsAny(a.Name, "\r\n\x00") ||
			strings.ContainsFunc(a.Email, func(c rune) bool { return c > 126 }) {
			return fmt.Errorf("%w: a recipient's address is not valid", ErrCannotReply)
		}
	}
	return nil
}

func remove(ctx context.Context, mailbox gmail.Client, draftID string) (err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	for range 3 {
		if err = mailbox.DeleteDraft(ctx, draftID); err == nil {
			return nil
		}
	}
	return err
}

// looksLike reports whether a draft in the thread is the one an earlier attempt made. The AI
// may have worded that one differently, so only the frame is compared: the message it answers,
// the greeting, and everything from "Regards,". If a person wrote a draft that fits all that,
// a second one is not wanted either.
func looksLike(m core.Message, r Reply) bool {
	return len(m.References) > 0 && m.References[len(m.References)-1] == r.ReplyTo.MessageIDHeader && frame(m.Body) == frame(r.Body)
}

func frame(body string) string {
	greeting, rest, _ := strings.Cut(strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n")), "\n")
	if i := strings.Index(rest, "Regards,"); i >= 0 {
		rest = rest[i:]
	}
	return strings.Join(strings.Fields(greeting+"\n"+rest), " ")
}

// recordLabel writes the label, its Gmail id and the labelled message down once (PRD FR-08).
// When a crash skipped it, the next attempt catches up.
func recordLabel(ctx context.Context, pool *pgxpool.Pool, firmID, key string, label core.GmailLabel, labelID string, labelled core.Message, reference, what string) error {
	err := db.WithFirm(ctx, pool, firmID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			update action_executions set gmail_label_name = $2, gmail_label_id = $3
			where idempotency_key = $1 and gmail_label_id is null`, key, string(label), labelID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{
			Type: "gmail.add_label", ResourceType: "gmail", ResourceID: labelled.ID,
			Summary:  fmt.Sprintf("Applied the Gmail label %s to %s.", label, what),
			Metadata: map[string]any{"label": label, "label_id": labelID, "thread": labelled.ThreadID, "draft": reference},
		})
	})
	if err != nil {
		return fmt.Errorf("drafts: recording the label: %w", err)
	}
	return nil
}
