package drafts_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/ledger"
	"luxora/backend/internal/testkit"
)

// sentOnce checks what every sending must end in, whatever happened on the way: one message, no
// draft, the label on the message, and one record of the sending and of its label (PRD FR-08, FR-09).
func (f *fixture) sentOnce(t *testing.T) {
	t.Helper()
	sent := f.Mailbox.Sent()
	if len(sent) != 1 || len(f.Mailbox.Drafts()) != 0 {
		t.Fatalf("%d sent, %d drafts left", len(sent), len(f.Mailbox.Drafts()))
	}
	id := sent[0].MessageID
	if !slices.Contains(f.Mailbox.MessageLabels(id), "Email Replies") {
		t.Error("the sent message has no label")
	}
	for what, query := range map[string]string{
		"ledger entries":        "action_executions where action_type = 'gmail.send_answer' and execution_status = 'succeeded' and provider_response_reference = '" + id + "' and gmail_label_name = 'Email Replies' and gmail_label_id is not null",
		"audit records":         "audit_events where event_type = 'gmail.send_answer' and resource_id = '" + id + "'",
		"records of the label":  "audit_events where event_type = 'gmail.add_label' and resource_id = '" + id + "'",
		"sendings in the audit": "audit_events where event_type like 'gmail.send%'",
	} {
		if n := f.count(t, query); n != 1 {
			t.Errorf("%d %s, want 1", n, what)
		}
	}
}

func (f *fixture) notSent(t *testing.T, draftsLeft int) {
	t.Helper()
	if s, d := len(f.Mailbox.Sent()), len(f.Mailbox.Drafts()); s != 0 || d != draftsLeft {
		t.Errorf("%d sent, %d drafts; want none sent and %d left", s, d, draftsLeft)
	}
	if n := f.count(t, "audit_events where event_type like 'gmail.send%'"); n != 0 {
		t.Errorf("%d audit records of a sending that did not happen", n)
	}
}

// The ledger holds the claim: of many workers at one sending, one sends.
func TestManyWorkersSendOnce(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { _, _, errs[i] = f.send(s) })
	}
	wg.Wait()
	done := 0
	for _, err := range errs {
		if err == nil {
			done++
		} else if !errors.Is(err, ledger.ErrInProgress) {
			t.Errorf("a worker was told %v", err)
		}
	}
	if done == 0 {
		t.Error("no worker succeeded")
	}
	f.sentOnce(t)
}

// Gmail refuses or fails at any request of a sending. The next attempt ends it, once.
func TestASendingThatFailedIsDoneByTheNextAttempt(t *testing.T) {
	for name, tc := range map[string]struct {
		fail gmailfake.Failure
		sent bool // the message had left before the failure
		is   func(error) bool
	}{
		"the sending fails": {gmailfake.Failure{Method: "drafts.send", Status: 500}, false, nil},
		"too many requests": {gmailfake.Failure{Method: "drafts.send", Status: 429, RetryAfter: 40 * time.Second}, false, func(err error) bool {
			var limit *gmail.RateLimitError
			return errors.As(err, &limit) && limit.RetryAfter == 40*time.Second
		}},
		"the access is withdrawn":              {gmailfake.Failure{Method: "drafts.send", Status: 401}, false, func(err error) bool { return errors.Is(err, gmail.ErrNeedsReconnect) }},
		"the draft cannot be read":             {gmailfake.Failure{Method: "drafts.get", Status: 500}, false, nil},
		"the answer to the sending is lost":    {gmailfake.Failure{Method: "drafts.send", Status: 500, After: true}, true, nil},
		"the labels cannot be read":            {gmailfake.Failure{Method: "labels.list", Status: 500}, false, nil},
		"the label fails after the sending":    {gmailfake.Failure{Method: "messages.modify", Status: 500}, true, nil},
		"too many requests at the label":       {gmailfake.Failure{Method: "messages.modify", Status: 429}, true, nil},
		"the access is withdrawn at the label": {gmailfake.Failure{Method: "messages.modify", Status: 401}, true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			s := f.sending(t)
			f.Mailbox.FailNext(1, tc.fail)
			_, _, err := f.send(s)
			if err == nil || tc.is != nil && !tc.is(err) {
				t.Fatalf("the failure was told as %v", err)
			}
			if !tc.sent {
				f.notSent(t, 1)
			}
			id, already, err := f.send(s)
			if err != nil || id == "" || already != tc.sent {
				t.Errorf("the next attempt: %q, already %t, %v", id, already, err)
			}
			f.sentOnce(t)
			if _, already, err := f.send(s); err != nil || !already {
				t.Errorf("a third attempt: already %t, %v", already, err)
			}
			f.sentOnce(t)
		})
	}
}

// A worker died in the middle and left its entry "running". While its claim holds nobody else
// sends. After that the next one looks in the conversation first.
func TestAnEntryLeftRunning(t *testing.T) {
	for name, left := range map[string]bool{"before the email left": false, "after the email left": true} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			s := f.sending(t)
			real := f.mailbox
			if left {
				f.mailbox = lostSend{real}
			} else {
				f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500})
			}
			if _, _, err := f.send(s); err == nil {
				t.Fatal("no error")
			}
			f.mailbox = real
			running := func(since string) {
				t.Helper()
				if _, err := f.DB.Owner.Exec(context.Background(), `update action_executions set execution_status = 'running',
					started_at = now() - $1::interval where action_type = 'gmail.send_answer'`, since); err != nil {
					t.Fatal(err)
				}
			}
			before := len(f.Mailbox.Sent())
			running("5 minutes")
			if _, _, err := f.send(s); !errors.Is(err, ledger.ErrInProgress) || len(f.Mailbox.Sent()) != before {
				t.Errorf("while the claim holds: %v, %d sent", err, len(f.Mailbox.Sent()))
			}
			running("11 minutes")
			if _, already, err := f.send(s); err != nil || already != left {
				t.Errorf("once the claim ran out: already %t, %v", already, err)
			}
			f.sentOnce(t)
		})
	}
}

// Gmail may wrap a draft anew, and that is no change. Any other difference is a person's.
func TestWhichDraftIsSent(t *testing.T) {
	const ours = "Dear Pat Example,\n\nTomorrow at noon.\n\nRegards,\nExample Law Closing"
	for name, tc := range map[string]struct {
		body string
		sent bool
	}{
		"wrapped by Gmail":     {"Dear Pat Example,\n\nTomorrow\nat  noon.\n\n\nRegards,\nExample Law Closing\n", true},
		"one word changed":     {strings.Replace(ours, "noon", "one", 1), false},
		"one word taken out":   {strings.Replace(ours, "Tomorrow at", "At", 1), false},
		"a letter in capitals": {strings.Replace(ours, "noon", "NOON", 1), false},
		"another greeting":     {strings.Replace(ours, "Pat Example", "Pat", 1), false},
		"another sign-off":     {strings.Replace(ours, "Example Law Closing", "Sam Lee", 1), false},
		"a line at the end":    {ours + "\n\nPS: bring the deed.", false},
		"emptied":              {"Dear Pat Example,", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			s := f.sending(t)
			if _, err := f.mailbox.UpdateDraft(context.Background(), s.DraftID, f.reply.ReplyTo, f.reply.To, nil, tc.body); err != nil {
				t.Fatal(err)
			}
			_, _, err := f.send(s)
			if tc.sent {
				if err != nil {
					t.Fatal(err)
				}
				f.sentOnce(t)
				return
			}
			if !errors.Is(err, drafts.ErrNotOurs) {
				t.Errorf("error %v", err)
			}
			f.notSent(t, 1)
		})
	}
}

// A draft with the same text that answers another message of the conversation is not this one.
func TestADraftOfAnotherMessageIsNotSent(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	f.Mailbox.AddMessage(f.reply.ReplyTo.ThreadID, gmailfake.Message{From: f.reply.To[0], To: []core.Address{{Email: testkit.MailboxAddress}}, Subject: "Keys", Text: "Well?"})
	thread, err := f.mailbox.Thread(context.Background(), f.reply.ReplyTo.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	s.ReplyTo = thread.Messages[len(thread.Messages)-1]
	if s.ReplyTo.IsDraft || s.ReplyTo.ID == f.reply.ReplyTo.ID {
		t.Fatalf("the newer message was not found: %+v", s.ReplyTo)
	}
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
		t.Errorf("error %v", err)
	}
	f.notSent(t, 1)
}

// After a failed attempt the conversation is searched for the sent message. Only one that Gmail
// marks as sent is it: someone outside can send our own words back.
func TestAReceivedCopyIsNotTakenForTheSentMessage(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500})
	if _, _, err := f.send(s); err == nil {
		t.Fatal("no error")
	}
	f.Mailbox.AddMessage(f.reply.ReplyTo.ThreadID, gmailfake.Message{From: f.reply.To[0], To: []core.Address{{Email: testkit.MailboxAddress}},
		Subject: "Keys", Text: f.reply.Body, References: []string{f.reply.ReplyTo.MessageIDHeader}})
	if _, already, err := f.send(s); err != nil || already {
		t.Errorf("already %t, %v", already, err)
	}
	f.sentOnce(t)
}

// sendDeadline notes how long a sending may take.
type sendDeadline struct {
	gmail.Client
	left *time.Duration
}

func (d sendDeadline) SendDraft(ctx context.Context, id string) (string, error) {
	if until, ok := ctx.Deadline(); ok {
		*d.left = time.Until(until)
	}
	return d.Client.SendDraft(ctx, id)
}

// A sending is given up well before the ten minutes after which another worker may take it over:
// otherwise both could send.
func TestASendingIsGivenUpBeforeAnotherWorkerMayTakeOver(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	var left time.Duration
	f.mailbox = sendDeadline{f.mailbox, &left}
	if _, _, err := f.send(s); err != nil {
		t.Fatal(err)
	}
	if left <= 0 || left > 5*time.Minute {
		t.Errorf("a sending may take %s", left)
	}
}

// vanishing is a mailbox in which a person deletes the draft right after the last look at it.
type vanishing struct{ gmail.Client }

func (v vanishing) SendDraft(ctx context.Context, id string) (string, error) {
	if err := v.Client.DeleteDraft(ctx, id); err != nil {
		return "", err
	}
	return v.Client.SendDraft(ctx, id)
}

func TestADraftThatVanishesAtTheLastMoment(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	f.mailbox = vanishing{f.mailbox}
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
		t.Errorf("error %v, want the one that says a person got to it", err)
	}
	f.notSent(t, 0)
}

// Someone put another person in the place of the one the system wrote to, and touched nothing else.
func TestADraftToAnotherPersonIsNotSent(t *testing.T) {
	for name, to := range map[string]string{"another person": "<robin@vale.example>", "one more person": "<pat@other.example>, <robin@vale.example>"} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			s := f.sending(t)
			f.Mailbox.ChangeDraft(s.DraftID, map[string]string{"To": to})
			if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
				t.Errorf("error %v", err)
			}
			f.notSent(t, 1)
		})
	}
}

// moved is a mailbox that says the draft is in another conversation.
type moved struct{ gmail.Client }

func (m moved) Draft(ctx context.Context, id string) (core.Message, error) {
	d, err := m.Client.Draft(ctx, id)
	d.ThreadID = "elsewhere"
	return d, err
}

func TestADraftInAnotherConversationIsNotSent(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	f.mailbox = moved{f.mailbox}
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
		t.Errorf("error %v", err)
	}
	f.notSent(t, 1)
}

// The same words went out in the conversation as the answer to another message. They do not stand
// for this answer, whose first attempt failed.
func TestTheSameWordsToAnotherMessageAreAnotherEmail(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500})
	if _, _, err := f.send(s); err == nil {
		t.Fatal("no error")
	}
	f.Mailbox.AddMessage(f.reply.ReplyTo.ThreadID, gmailfake.Message{From: core.Address{Email: testkit.MailboxAddress}, To: f.reply.To, Subject: "Keys",
		Text: f.reply.Body, Labels: []string{"SENT"}, References: []string{"<earlier@other.example>"}})
	if _, already, err := f.send(s); err != nil || already {
		t.Errorf("already %t, %v", already, err)
	}
	f.sentOnce(t)
}

// strange is a mailbox that does not hold the message that was sent: it went out from another one.
type strange struct{ gmail.Client }

func (strange) AddLabel(context.Context, string, string) error { return gmail.ErrNotFound }

// Two mailboxes of the firm got one email and its key is the same in both. The second finds the
// sending done, sends nothing, and is told where the answer went.
func TestWhatAnotherMailboxSentIsNotSentAgain(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	if _, _, err := f.send(s); err != nil {
		t.Fatal(err)
	}
	f.mailbox = strange{f.mailbox}
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrSentElsewhere) {
		t.Errorf("error %v", err)
	}
	f.sentOnce(t)
}
