package drafts_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

type fixture struct {
	*testkit.World
	mailbox gmail.Client
	reply   drafts.Reply
}

func setup(t *testing.T) *fixture {
	t.Parallel()
	w := testkit.New(t, time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC))
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	pat := core.Address{Name: "Pat Example", Email: "pat@other.example"}
	thread := w.Mailbox.AddThread(gmailfake.Message{From: pat, To: []core.Address{{Email: testkit.MailboxAddress}}, Subject: "Keys", Text: "When?"})
	mailbox, err := w.Connectors.Gmail(context.Background(), w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	read, err := mailbox.Thread(context.Background(), thread)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{w, mailbox, drafts.Reply{Key: "key", ReplyTo: read.Messages[0], To: []core.Address{pat},
		Body: "Dear Pat Example,\n\nTomorrow at noon.\n\nRegards,\nExample Law Closing", Label: core.LabelEmailReplies, Summary: "Drafted a reply."}}
}

func (f *fixture) create() (gmail.Draft, bool, error) {
	return drafts.Create(context.Background(), f.DB.App, f.mailbox, f.FirmID, f.reply)
}

func TestCreateOnce(t *testing.T) {
	f := setup(t)
	first, already, err := f.create()
	if err != nil || already || first.ID == "" || first.MessageID == "" || first.ThreadID != f.reply.ReplyTo.ThreadID {
		t.Fatalf("first: %+v %t %v", first, already, err)
	}
	second, already, err := f.create()
	if err != nil || !already || second.ID != first.ID || len(f.Mailbox.Drafts()) != 1 {
		t.Errorf("second: %+v %t %v", second, already, err)
	}
	if !slices.Contains(f.Mailbox.MessageLabels(f.reply.ReplyTo.ID), string(core.LabelEmailReplies)) {
		t.Error("the conversation has no label")
	}
}

// lostAnswer is a mailbox whose answer to a created draft never arrives.
type lostAnswer struct{ gmail.Client }

func (l lostAnswer) CreateReplyDraft(ctx context.Context, replyTo core.Message, to, cc []core.Address, body string) (gmail.Draft, error) {
	if _, err := l.Client.CreateReplyDraft(ctx, replyTo, to, cc, body); err != nil {
		return gmail.Draft{}, err
	}
	return gmail.Draft{}, errors.New("gmail: the connection was lost")
}

func TestDraftOfALostAnswerIsFoundAgain(t *testing.T) {
	f := setup(t)
	real := f.mailbox
	f.mailbox = lostAnswer{real}
	if _, _, err := f.create(); err == nil {
		t.Fatal("no error")
	}
	f.mailbox = real
	f.reply.Body = "Dear Pat Example,\n\nWe can meet at noon.\n\nRegards,\nExample Law Closing" // the AI wrote it anew
	draft, already, err := f.create()
	if err != nil || !already || draft.MessageID == "" || draft.ID != "" || len(f.Mailbox.Drafts()) != 1 {
		t.Errorf("%+v %t %v, %d drafts", draft, already, err, len(f.Mailbox.Drafts()))
	}
}

// elsewhere is a mailbox that puts a draft into a conversation of its own.
type elsewhere struct {
	gmail.Client
	stuck bool
}

func (e elsewhere) CreateReplyDraft(ctx context.Context, replyTo core.Message, to, cc []core.Address, body string) (gmail.Draft, error) {
	replyTo.Subject = "Another subject"
	return e.Client.CreateReplyDraft(ctx, replyTo, to, cc, body)
}

func (e elsewhere) DeleteDraft(ctx context.Context, id string) error {
	if e.stuck {
		return errors.New("gmail: no")
	}
	return e.Client.DeleteDraft(ctx, id)
}

func TestNothingIsLeftBehind(t *testing.T) {
	for name, c := range map[string]struct {
		change func(f *fixture)
		want   error
		left   int
	}{
		"no label": {func(f *fixture) { f.Mailbox.DeleteLabel(string(core.LabelEmailReplies)) }, drafts.ErrNoLabel, 0},
		"label refused": {func(f *fixture) {
			f.Mailbox.FailNext(1, gmailfake.Failure{Method: "messages.modify", Status: 500})
		}, nil, 0},
		"another conversation":            {func(f *fixture) { f.mailbox = elsewhere{f.mailbox, false} }, drafts.ErrCannotReply, 0},
		"another conversation, and stuck": {func(f *fixture) { f.mailbox = elsewhere{f.mailbox, true} }, drafts.ErrLeftBehind, 1},
		"no Message-ID":                   {func(f *fixture) { f.reply.ReplyTo.MessageIDHeader = "" }, drafts.ErrCannotReply, 0},
		"no recipient":                    {func(f *fixture) { f.reply.To = nil }, drafts.ErrCannotReply, 0},
		"bad recipient":                   {func(f *fixture) { f.reply.Cc = []core.Address{{Email: "not an address"}} }, drafts.ErrCannotReply, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			c.change(f)
			_, _, err := f.create()
			if err == nil || c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("error %v, want %v", err, c.want)
			}
			if n := len(f.Mailbox.Drafts()); n != c.left {
				t.Errorf("%d drafts", n)
			}
		})
	}
}
