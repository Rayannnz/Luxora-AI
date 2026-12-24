package drafts_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

// In a long conversation a message refers to everything before it. The draft of a lost answer is
// known by the message it answers, the last reference, and is not made a second time.
func TestDraftOfALostAnswerIsFoundInALongConversation(t *testing.T) {
	f := setup(t)
	pat := f.reply.To[0]
	thread := f.reply.ReplyTo.ThreadID
	f.Mailbox.AddMessage(thread, gmailfake.Message{From: core.Address{Email: testkit.MailboxAddress}, To: []core.Address{pat},
		Subject: "Re: Keys", Text: "Soon.", Labels: []string{"SENT"}})
	f.Mailbox.AddMessage(thread, gmailfake.Message{From: pat, To: []core.Address{{Email: testkit.MailboxAddress}}, Subject: "Re: Keys", Text: "And now?"})
	read, err := f.mailbox.Thread(context.Background(), thread)
	if err != nil {
		t.Fatal(err)
	}
	if f.reply.ReplyTo = read.Messages[2]; len(f.reply.ReplyTo.References) != 2 {
		t.Fatalf("the last message refers to %v, want the two before it", f.reply.ReplyTo.References)
	}

	mailbox := f.mailbox
	f.mailbox = lostAnswer{mailbox}
	if _, _, err := f.create(); err == nil {
		t.Fatal("the lost answer was no error")
	}
	f.mailbox = mailbox
	if _, already, err := f.create(); err != nil || !already || len(f.Mailbox.Drafts()) != 1 {
		t.Errorf("the next attempt: already %t, %v, %d drafts; want the one that was made", already, err, len(f.Mailbox.Drafts()))
	}
}

// stopping is a mailbox that puts the draft elsewhere, and the job is stopped at that moment.
type stopping struct {
	gmail.Client
	stop context.CancelFunc
}

func (s stopping) CreateReplyDraft(ctx context.Context, replyTo core.Message, to, cc []core.Address, body string) (gmail.Draft, error) {
	d, err := s.Client.CreateReplyDraft(ctx, replyTo, to, cc, body)
	d.ThreadID = "elsewhere"
	s.stop()
	return d, err
}

// A misplaced draft has no label, so it may not stay behind when the program stops.
func TestMisplacedDraftIsRemovedAlsoWhenTheJobIsStopped(t *testing.T) {
	f := setup(t)
	ctx, stop := context.WithCancel(context.Background())
	_, _, err := drafts.Create(ctx, f.DB.App, stopping{f.mailbox, stop}, f.FirmID, f.reply)
	if !errors.Is(err, drafts.ErrCannotReply) || len(f.Mailbox.Drafts()) != 0 {
		t.Errorf("%v, %d drafts left", err, len(f.Mailbox.Drafts()))
	}
}

// timed records until when a draft may still be written.
type timed struct {
	gmail.Client
	until *time.Time
}

func (m timed) CreateReplyDraft(ctx context.Context, replyTo core.Message, to, cc []core.Address, body string) (gmail.Draft, error) {
	*m.until, _ = ctx.Deadline()
	return m.Client.CreateReplyDraft(ctx, replyTo, to, cc, body)
}

// After ten minutes another worker may take the work over (ledger). By then this one must have
// stopped, or both could make the draft.
func TestADraftIsGivenUpBeforeAnotherWorkerMayTakeOver(t *testing.T) {
	f := setup(t)
	var until time.Time
	f.mailbox = timed{f.mailbox, &until}
	began := time.Now()
	if _, _, err := f.create(); err != nil {
		t.Fatal(err)
	}
	if until.IsZero() || until.After(began.Add(9*time.Minute)) {
		t.Errorf("the draft may still be written at %v, the work began at %v", until, began)
	}
}
