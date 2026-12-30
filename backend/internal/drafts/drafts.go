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
	"crypto/sha256"
	"encoding/hex"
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
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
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
	// Key is the idempotency key of the sending: rules.SendKey for a reminder,
	// rules.AnswerSendKey for an answer.
	Key string
	// MailboxID is our id of the mailbox the draft is in. Its own switch decides whether this
	// kind of email may be sent from it.
	MailboxID string
	// DraftID is Gmail's id of the draft, as Create returned it.
	DraftID string
	ReplyTo core.Message   // the message the draft answers
	To, Cc  []core.Address // whom the system addressed the draft to
	Body    string         // the text the system wrote in the draft
	Label   core.GmailLabel
	Summary string // the audit log's sentence; no email text
	// Approval names the approval and the person behind a sending that a person approved in
	// the review queue. Empty when the system sends what passed every check by itself.
	Approval ledger.Action
	// Clock tells the time at the moment of sending, for the firm's business hours.
	Clock core.Clock
}

var (
	// ErrNotOurs means the draft is no longer in Gmail as the system wrote it: a person
	// changed its words, its recipients or its attachments, or sent or deleted it. Nothing was
	// sent. What a person touched is theirs.
	ErrNotOurs = errors.New("drafts: the draft is gone or was changed by a person")
	// ErrSwitchedOff means the firm's administrator has not switched this kind of sending on for
	// the mailbox, or switched it off while the draft was being written. Nothing was sent.
	ErrSwitchedOff = errors.New("drafts: this sending is not switched on for the mailbox")
	// ErrClosed means the firm is closed at this moment. Nothing was sent.
	ErrClosed = errors.New("drafts: the firm is closed")
	// ErrSentElsewhere means the ledger holds this sending as done, and the sent message is
	// not in this mailbox: the same email was answered from another mailbox of the firm.
	ErrSentElsewhere = errors.New("drafts: this was already sent from another mailbox")

	errNotSent = errors.New("drafts: the draft was not sent")
)

// Send sends a draft that Create made, once per key, and puts the label on the sent message
// too (PRD FR-08: every draft or sent message is labelled). It returns the id of the sent
// message. already is true when the draft had been sent before.
//
// This is the only caller of gmail.Client.SendDraft, and so the only place that sends email.
// Whatever its caller checked, it checks the things that must hold at the moment of sending
// itself, immediately before Gmail is asked:
//
//   - the mailbox's switch for this kind of sending is on now (ErrSwitchedOff),
//   - the firm is open now (ErrClosed),
//   - the draft with this id still is what the system wrote: the same words, the same
//     recipients, no blind copy, no attachment, in the same conversation and answering the
//     same message (ErrNotOurs).
//
// ErrNoLabel, ledger.ErrInProgress, a gmail.RateLimitError and other errors pass through: retry
// with the same key. When Gmail's answer to the sending is lost, the next call under the same
// key, or Confirm, finds the sent message in the conversation by the mark that was written
// down just before, and sends nothing.
//
// ponytail: between the look at the draft and the send call a person could still save a change
// in Gmail, and the change would be sent. The gap is one request long. Gmail has no "send only
// if unchanged".
func Send(ctx context.Context, pool *pgxpool.Pool, mailbox gmail.Client, firmID string, s Sending) (messageID string, already bool, err error) {
	if (s.Type != Reminder && s.Type != Answer) || s.Key == "" || s.MailboxID == "" || s.DraftID == "" || s.Body == "" || s.Label == "" || s.Summary == "" ||
		s.ReplyTo.ThreadID == "" || s.ReplyTo.MessageIDHeader == "" || len(s.To) == 0 || s.Clock == nil {
		return "", false, errors.New("drafts: a sending needs a type, a key, a mailbox, a draft, its text and recipients, a label, a summary and a clock")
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

	messageID, already, err = ledger.Do(ctx, pool, firmID, s.action(), sentBefore(pool, mailbox, firmID, s),
		func(ctx context.Context) (string, error) {
			if err := allowedNow(ctx, pool, firmID, s); err != nil {
				return "", err
			}
			draft, err := mailbox.Draft(ctx, s.DraftID)
			if errors.Is(err, gmail.ErrNotFound) {
				return "", ErrNotOurs
			}
			if err != nil {
				return "", err
			}
			if !draft.IsDraft || draft.ThreadID != s.ReplyTo.ThreadID || lastReference(draft) != s.ReplyTo.MessageIDHeader ||
				!sameText(draft.Body, s.Body) || !sameAddresses(draft.To, s.To) || !sameAddresses(draft.Cc, s.Cc) ||
				len(draft.Bcc) > 0 || len(draft.Attachments) > 0 {
				return "", ErrNotOurs
			}
			// Written down before Gmail is asked. From here on the message may exist without
			// our hearing of it, and this is how it is recognised then.
			err = db.WithFirm(ctx, pool, firmID, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, "update action_executions set send_mark = $2, sent_to = $3 where idempotency_key = $1",
					s.Key, sendMark(s.Body, s.ReplyTo.MessageIDHeader), strings.ToLower(strings.TrimSpace(s.To[0].Email)))
				return err
			})
			if err != nil {
				return "", fmt.Errorf("drafts: %w", err)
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
	return messageID, already, labelSent(ctx, pool, mailbox, firmID, s, labelID, messageID, already)
}

// Confirm settles a sending whose outcome is not known. Gmail may have sent the draft although
// its answer was lost, the label call failed, or the job died before it could write the result
// down. Confirm sends nothing. When the conversation holds the message that this sending left
// there, the sending is recorded and the message labelled, as Send would have done.
//
// It returns the id of the sent message when the ledger holds the sending as done, now or from
// before. "" means that nothing was sent under this key.
//
// Every job that may send calls this before it looks at the conversation. Without it, a
// message that the system sent itself would look like one that staff sent: it would be in no
// audit record, it would carry no label, and the rules that count the system's own sendings
// would not see it.
func Confirm(ctx context.Context, pool *pgxpool.Pool, mailbox gmail.Client, firmID string, s Sending) (messageID string, err error) {
	if (s.Type != Reminder && s.Type != Answer) || s.Key == "" || s.Label == "" || s.Summary == "" || s.ReplyTo.ThreadID == "" {
		return "", errors.New("drafts: a sending to confirm needs a type, a key, a label, a summary and a conversation")
	}
	var status string
	var reference, mark *string
	var labelled bool
	err = db.WithFirm(ctx, pool, firmID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select execution_status, provider_response_reference, send_mark, gmail_label_id is not null
			from action_executions where idempotency_key = $1`, s.Key).Scan(&status, &reference, &mark, &labelled)
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", nil // no sending was begun
	case err != nil:
		return "", fmt.Errorf("drafts: %w", err)
	case status == "succeeded" && labelled && reference != nil:
		return *reference, nil
	case status != "succeeded" && mark == nil:
		return "", nil // Gmail was never asked
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	labelID, found, err := mailbox.FindLabel(ctx, s.Label)
	if err != nil {
		return "", err
	}
	if !found {
		return "", ErrNoLabel
	}
	messageID, already, err := ledger.Do(ctx, pool, firmID, s.action(), sentBefore(pool, mailbox, firmID, s),
		func(context.Context) (string, error) { return "", errNotSent })
	if errors.Is(err, errNotSent) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return messageID, labelSent(ctx, pool, mailbox, firmID, s, labelID, messageID, already)
}

func (s Sending) action() ledger.Action {
	action := s.Approval
	action.Key, action.Type, action.TargetID, action.Summary = s.Key, s.Type, s.ReplyTo.ThreadID, s.Summary
	return action
}

// allowedNow reads the firm and the mailbox again and says whether this kind of email may be sent
// from this mailbox at this moment. The job that asks read them when it started, which can be
// many minutes ago: an administrator may have switched sending off since, or the firm may have
// closed.
func allowedNow(ctx context.Context, pool *pgxpool.Pool, firmID string, s Sending) error {
	var firm core.Firm
	var may store.Sending
	err := db.WithFirm(ctx, pool, firmID, func(tx pgx.Tx) (err error) {
		if firm, err = db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		may, err = store.MailboxSending(ctx, tx, s.MailboxID)
		return err
	})
	if err != nil {
		return err
	}
	if s.Type == Reminder && !may.Reminders || s.Type == Answer && !may.Answers {
		return ErrSwitchedOff
	}
	hours, err := rules.NewBusinessHours(firm)
	if err != nil {
		return fmt.Errorf("drafts: %w", err)
	}
	if !hours.IsOpen(s.Clock.Now()) {
		return ErrClosed
	}
	return nil
}

// sentBefore looks in the conversation for the message that an earlier attempt of this sending
// left there. It goes by the mark that the attempt wrote down before it asked Gmail, so only
// that very text, as an answer to that very message, is taken for it: not an answer that a
// person wrote in the same form. Without a mark Gmail was never asked.
func sentBefore(pool *pgxpool.Pool, mailbox gmail.Client, firmID string, s Sending) func(context.Context) (string, bool, error) {
	return func(ctx context.Context) (string, bool, error) {
		var mark *string
		err := db.WithFirm(ctx, pool, firmID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "select send_mark from action_executions where idempotency_key = $1", s.Key).Scan(&mark)
		})
		if err != nil {
			return "", false, fmt.Errorf("drafts: %w", err)
		}
		if mark == nil {
			return "", false, nil
		}
		thread, err := mailbox.Thread(ctx, s.ReplyTo.ThreadID)
		if errors.Is(err, gmail.ErrNotFound) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		for _, m := range thread.Messages {
			if !m.IsDraft && slices.Contains(m.LabelIDs, "SENT") && sendMark(m.Body, lastReference(m)) == *mark {
				return m.ID, true, nil
			}
		}
		return "", false, nil
	}
}

// labelSent puts the label on the sent message and writes that down. It runs after the ledger
// and at every attempt, so a label call that failed is caught up: adding a label twice changes
// nothing. fromLedger is true when the ledger said the sending was done before: when the
// message is then not in this mailbox, it was sent from another one.
func labelSent(ctx context.Context, pool *pgxpool.Pool, mailbox gmail.Client, firmID string, s Sending, labelID, messageID string, fromLedger bool) error {
	err := mailbox.AddLabel(ctx, messageID, labelID)
	if errors.Is(err, gmail.ErrNotFound) && fromLedger {
		return ErrSentElsewhere
	}
	if err != nil {
		return err
	}
	return recordLabel(ctx, pool, firmID, s.Key, s.Label, labelID,
		core.Message{ID: messageID, ThreadID: s.ReplyTo.ThreadID}, messageID, "a sent message")
}

// sendMark names a text as the answer to one message, whatever its line breaks: Gmail may wrap
// a message differently from how it was written.
func sendMark(body, inReplyTo string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(body), " ") + "\n" + strings.TrimSpace(inReplyTo)))
	return hex.EncodeToString(sum[:])
}

func lastReference(m core.Message) string {
	if len(m.References) == 0 {
		return ""
	}
	return m.References[len(m.References)-1]
}

// sameText compares two bodies word by word.
func sameText(a, b string) bool {
	return slices.Equal(strings.Fields(a), strings.Fields(b))
}

// sameAddresses compares two lists of recipients as sets of addresses.
func sameAddresses(a, b []core.Address) bool {
	set := func(list []core.Address) []string {
		var out []string
		for _, x := range list {
			out = append(out, strings.ToLower(strings.TrimSpace(x.Email)))
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return slices.Equal(set(a), set(b))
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
