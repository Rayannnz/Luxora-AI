package sync

import (
	"context"
	"testing"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

// What the system sends comes back in Gmail's list of changes. It is not incoming mail: neither the
// draft nor the sent message is recorded or handed on, by the ordinary check and by the full
// resynchronisation. A message the firm sent to itself as well is the firm's too.
func TestWhatTheSystemSentIsNotIncomingMail(t *testing.T) {
	w := newWorld(t, at("2026-12-23T15:00:00Z"))
	ctx := w.start(t)
	thread := w.Mailbox.AddThread(mail("Survey"))
	w.checkMail(t, ctx) // the first check only saves the position

	mailbox := w.gmail(t)
	read, err := mailbox.Thread(context.Background(), thread)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := mailbox.CreateReplyDraft(context.Background(), read.Messages[0], []core.Address{read.Messages[0].From}, nil, "Dear Counsel,\n\nThank you.")
	if err != nil {
		t.Fatal(err)
	}
	w.checkMail(t, ctx)
	if _, err := mailbox.SendDraft(context.Background(), draft.ID); err != nil {
		t.Fatal(err)
	}
	w.Mailbox.AddMessage(thread, gmailfake.Message{From: core.Address{Email: testkit.MailboxAddress}, To: []core.Address{{Email: testkit.MailboxAddress}},
		Subject: "Survey", Text: "To ourselves.", Labels: []string{"SENT", "INBOX"}})
	w.checkMail(t, ctx)
	w.want(t, "messages recorded by the ordinary check", "0", "select count(*)::text from email_messages")
	w.Mailbox.ExpireHistory()
	w.checkMail(t, ctx)

	if len(w.Mailbox.Sent()) != 1 {
		t.Fatal("nothing was sent")
	}
	w.want(t, "messages recorded", "1", "select count(*)::text from email_messages") // the survey email, found by the resynchronisation
	if len(w.mail) != 1 {
		t.Errorf("%d messages were handed on, want only the one from outside", len(w.mail))
	}
}
