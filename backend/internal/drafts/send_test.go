package drafts_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

// sending is the draft of the fixture, made and ready to be sent, for a firm that switched the
// sending of answers on.
func (f *fixture) sending(t *testing.T) drafts.Sending {
	t.Helper()
	f.set(t, "update integrations set send_answers = true")
	draft, _, err := f.create()
	if err != nil || draft.ID == "" {
		t.Fatalf("no draft to send: %+v %v", draft, err)
	}
	return drafts.Sending{Type: drafts.Answer, Key: "send-key", MailboxID: f.MailboxID, DraftID: draft.ID, ReplyTo: f.reply.ReplyTo, To: f.reply.To,
		Body: f.reply.Body, Label: f.reply.Label, Summary: "Sent an answer.", Clock: f.Clock}
}

func (f *fixture) set(t *testing.T, statement string) {
	t.Helper()
	if _, err := f.DB.Owner.Exec(context.Background(), statement); err != nil {
		t.Fatal(err)
	}
}

// untouched checks that nothing was sent and the draft is still there.
func (f *fixture) untouched(t *testing.T) {
	t.Helper()
	if len(f.Mailbox.Sent()) != 0 || len(f.Mailbox.Drafts()) == 0 {
		t.Errorf("%d sent, %d drafts", len(f.Mailbox.Sent()), len(f.Mailbox.Drafts()))
	}
}

func (f *fixture) send(s drafts.Sending) (string, bool, error) {
	return drafts.Send(context.Background(), f.DB.App, f.mailbox, f.FirmID, s)
}

// ledgerRows counts the ledger's entries of one type and status.
func (f *fixture) ledgerRows(t *testing.T, actionType, status string) int {
	t.Helper()
	var n int
	err := f.DB.Owner.QueryRow(context.Background(),
		"select count(*) from action_executions where action_type = $1 and execution_status = $2", actionType, status).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// PRD FR-09: a draft is sent once, however often the job runs, and the sent message carries
// the label (FR-08).
func TestSendOnce(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	first, already, err := f.send(s)
	if err != nil || already || first == "" {
		t.Fatalf("first: %q %t %v", first, already, err)
	}
	sent := f.Mailbox.Sent()
	if len(sent) != 1 || len(f.Mailbox.Drafts()) != 0 {
		t.Fatalf("%d sent, %d drafts left", len(sent), len(f.Mailbox.Drafts()))
	}
	if sent[0].MessageID != first || sent[0].ThreadID != f.reply.ReplyTo.ThreadID || sent[0].Body != f.reply.Body ||
		len(sent[0].To) != 1 || sent[0].To[0].Email != "pat@other.example" || len(sent[0].Cc) != 0 {
		t.Errorf("sent: %+v", sent[0])
	}
	if !slices.Contains(f.Mailbox.MessageLabels(first), string(core.LabelEmailReplies)) {
		t.Error("the sent message has no label")
	}

	second, already, err := f.send(s)
	if err != nil || !already || second != first || len(f.Mailbox.Sent()) != 1 {
		t.Errorf("second: %q %t %v, %d sent", second, already, err, len(f.Mailbox.Sent()))
	}
	if n := f.ledgerRows(t, drafts.Answer, "succeeded"); n != 1 {
		t.Errorf("%d ledger entries for the sending", n)
	}
	var events int
	if err := f.DB.Owner.QueryRow(context.Background(),
		"select count(*) from audit_events where event_type = $1", drafts.Answer).Scan(&events); err != nil || events != 1 {
		t.Errorf("%d audit records for the sending (%v)", events, err)
	}
}

// What a person touched is theirs: a draft whose text was changed in Gmail is not sent.
func TestAChangedDraftIsNotSent(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	if _, err := f.mailbox.UpdateDraft(context.Background(), s.DraftID, f.reply.ReplyTo, f.reply.To, nil,
		"Dear Pat Example,\n\nNot before Friday, and bring the deed.\n\nRegards,\nExample Law Closing"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
		t.Fatalf("error: %v", err)
	}
	if len(f.Mailbox.Sent()) != 0 || len(f.Mailbox.Drafts()) != 1 {
		t.Errorf("%d sent, %d drafts", len(f.Mailbox.Sent()), len(f.Mailbox.Drafts()))
	}
}

// A person can change a draft without touching a word of it. Whoever they added gets nothing
// from the system: such a draft is theirs to send.
func TestADraftWithOtherRecipientsOrAnAttachmentIsNotSent(t *testing.T) {
	stranger := core.Address{Email: "kim@elsewhere.example"}
	for name, change := range map[string]func(f *fixture, s drafts.Sending){
		"another recipient": func(f *fixture, s drafts.Sending) {
			if _, err := f.mailbox.UpdateDraft(context.Background(), s.DraftID, f.reply.ReplyTo, []core.Address{stranger}, f.reply.To, f.reply.Body); err != nil {
				t.Fatal(err)
			}
		},
		"a copy to someone": func(f *fixture, s drafts.Sending) {
			if _, err := f.mailbox.UpdateDraft(context.Background(), s.DraftID, f.reply.ReplyTo, f.reply.To, []core.Address{stranger}, f.reply.Body); err != nil {
				t.Fatal(err)
			}
		},
		"a blind copy": func(f *fixture, s drafts.Sending) {
			f.Mailbox.ChangeDraft(s.DraftID, map[string]string{"Bcc": "<kim@elsewhere.example>"})
		},
		"an attachment": func(f *fixture, s drafts.Sending) {
			f.Mailbox.ChangeDraft(s.DraftID, nil, core.Attachment{Filename: "wire-instructions.pdf", MimeType: "application/pdf", Size: 2048})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			s := f.sending(t)
			change(f, s)
			if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
				t.Fatalf("error: %v", err)
			}
			f.untouched(t)
		})
	}
}

// The draft that is sent is the one that was looked at. A second draft in the conversation
// with the right words does not make up for the system's own draft having been rewritten.
func TestTheDraftThatIsCheckedIsTheOneThatIsSent(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	if _, err := f.mailbox.UpdateDraft(context.Background(), s.DraftID, f.reply.ReplyTo, f.reply.To, nil, "PRIVATE unfinished note by staff"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mailbox.CreateReplyDraft(context.Background(), f.reply.ReplyTo, f.reply.To, nil, f.reply.Body); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
		t.Fatalf("error: %v", err)
	}
	if len(f.Mailbox.Sent()) != 0 || len(f.Mailbox.Drafts()) != 2 {
		t.Errorf("%d sent, %d drafts", len(f.Mailbox.Sent()), len(f.Mailbox.Drafts()))
	}
}

// The switch and the hours are read again at the moment of sending, whatever the job knew when
// it started: an administrator may have switched sending off since, or the firm has closed.
func TestTheSwitchAndTheHoursAreReadAtTheMomentOfSending(t *testing.T) {
	t.Run("switched off meanwhile", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		f.set(t, "update integrations set send_answers = false")
		if _, _, err := f.send(s); !errors.Is(err, drafts.ErrSwitchedOff) {
			t.Fatalf("error: %v", err)
		}
		f.untouched(t)
	})
	t.Run("the other switch is not this one", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		f.set(t, "update integrations set send_answers = false, send_reminders = true")
		if _, _, err := f.send(s); !errors.Is(err, drafts.ErrSwitchedOff) {
			t.Fatalf("an answer with only reminders on: %v", err)
		}
		s.Type, s.Key = drafts.Reminder, "reminder-key"
		if _, _, err := f.send(s); err != nil || len(f.Mailbox.Sent()) != 1 {
			t.Fatalf("a reminder with reminders on: %v, %d sent", err, len(f.Mailbox.Sent()))
		}
	})
	// A firm switches sending on for each mailbox by itself (DECISIONS.md 14.1).
	t.Run("another mailbox's switch is not this one's", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		f.set(t, "update integrations set send_answers = false")
		f.set(t, "insert into integrations (firm_id, provider, name, send_answers, send_reminders) select id, 'gmail', 'Other', true, true from firms")
		if _, _, err := f.send(s); !errors.Is(err, drafts.ErrSwitchedOff) {
			t.Fatalf("an answer from a mailbox that is switched off, while another is on: %v", err)
		}
		f.untouched(t)
		s.MailboxID = ""
		if _, _, err := f.send(s); err == nil || errors.Is(err, drafts.ErrSwitchedOff) {
			t.Fatalf("a sending that names no mailbox: %v", err)
		}
		f.untouched(t)
	})
	t.Run("closed meanwhile", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		f.Clock.Advance(10 * time.Hour) // 8 PM in New York
		if _, _, err := f.send(s); !errors.Is(err, drafts.ErrClosed) {
			t.Fatalf("error: %v", err)
		}
		f.untouched(t)
		f.Clock.Advance(14 * time.Hour) // 10 AM the next day
		if _, _, err := f.send(s); err != nil || len(f.Mailbox.Sent()) != 1 {
			t.Fatalf("after opening: %v, %d sent", err, len(f.Mailbox.Sent()))
		}
	})
}

// A draft that a person deleted is not sent, and nothing else is sent in its place.
func TestADeletedDraftIsNotSent(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	if err := f.mailbox.DeleteDraft(context.Background(), s.DraftID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
		t.Fatalf("error: %v", err)
	}
	if len(f.Mailbox.Sent()) != 0 {
		t.Errorf("%d sent", len(f.Mailbox.Sent()))
	}
}

// A draft that a person sent from Gmail is not sent a second time.
func TestADraftAPersonSentIsNotSentAgain(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	if _, err := f.mailbox.SendDraft(context.Background(), s.DraftID); err != nil { // the person, in Gmail
		t.Fatal(err)
	}
	_, already, err := f.send(s)
	if !already && !errors.Is(err, drafts.ErrNotOurs) {
		t.Errorf("already %t, error %v", already, err)
	}
	if len(f.Mailbox.Sent()) != 1 {
		t.Errorf("%d sent", len(f.Mailbox.Sent()))
	}
}

// lostSend is a mailbox whose answer to a sending never arrives, although Gmail sent the draft.
type lostSend struct{ gmail.Client }

func (l lostSend) SendDraft(ctx context.Context, draftID string) (string, error) {
	if _, err := l.Client.SendDraft(ctx, draftID); err != nil {
		return "", err
	}
	return "", errors.New("gmail: the connection was lost")
}

// The worst moment to lose a connection: Gmail has sent, and we do not know. The next attempt
// finds the message in the conversation, sends nothing, and still labels it.
func TestALostAnswerToASendingDoesNotSendTwice(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	real := f.mailbox
	f.mailbox = lostSend{real}
	if _, _, err := f.send(s); err == nil {
		t.Fatal("no error")
	}
	f.mailbox = real
	id, already, err := f.send(s)
	if err != nil || !already || id == "" {
		t.Fatalf("%q %t %v", id, already, err)
	}
	if sent := f.Mailbox.Sent(); len(sent) != 1 || sent[0].MessageID != id {
		t.Fatalf("sent: %+v", sent)
	}
	if !slices.Contains(f.Mailbox.MessageLabels(id), string(core.LabelEmailReplies)) {
		t.Error("the sent message has no label")
	}
}

// PRD FR-08: without the label nothing goes out.
func TestNothingIsSentWithoutTheLabel(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	f.Mailbox.DeleteLabel(string(core.LabelEmailReplies))
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNoLabel) {
		t.Fatalf("error: %v", err)
	}
	if len(f.Mailbox.Sent()) != 0 || len(f.Mailbox.Drafts()) != 1 {
		t.Errorf("%d sent, %d drafts", len(f.Mailbox.Sent()), len(f.Mailbox.Drafts()))
	}
}

// When the first attempt really failed and a person then answered the email themselves, in the
// firm's usual form, their answer is not taken for the system's sending: the record would name
// a message the system never sent.
func TestAPersonsOwnAnswerIsNotTakenForTheSending(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500, Reason: "backendError"})
	if _, _, err := f.send(s); err == nil {
		t.Fatal("no error")
	}
	f.untouched(t)
	theirs := f.Mailbox.AddMessage(f.reply.ReplyTo.ThreadID, gmailfake.Message{From: core.Address{Email: testkit.MailboxAddress}, To: f.reply.To,
		Subject: "Re: Keys", Text: "Dear Pat Example,\n\nCome by on Thursday instead.\n\nRegards,\nExample Law Closing", Labels: []string{"SENT"}})
	id, already, err := f.send(s)
	if err != nil || already || id == "" || id == theirs {
		t.Fatalf("%q %t %v", id, already, err)
	}
	if sent := f.Mailbox.Sent(); len(sent) != 1 || sent[0].MessageID != id || sent[0].Body != f.reply.Body {
		t.Errorf("sent: %+v", sent)
	}
}

// Confirm settles what is not known, and sends nothing itself.
func TestConfirm(t *testing.T) {
	confirm := func(f *fixture, s drafts.Sending) (string, error) {
		return drafts.Confirm(context.Background(), f.DB.App, f.mailbox, f.FirmID, s)
	}
	t.Run("nothing was begun", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		if id, err := confirm(f, s); err != nil || id != "" {
			t.Fatalf("%q %v", id, err)
		}
		f.untouched(t)
		if n := f.ledgerRows(t, drafts.Answer, "succeeded") + f.ledgerRows(t, drafts.Answer, "failed"); n != 0 {
			t.Errorf("%d ledger entries were made by asking", n)
		}
	})
	t.Run("Gmail refused before it sent", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500, Reason: "backendError"})
		if _, _, err := f.send(s); err == nil {
			t.Fatal("no error")
		}
		if id, err := confirm(f, s); err != nil || id != "" {
			t.Fatalf("%q %v", id, err)
		}
		f.untouched(t)
	})
	t.Run("Gmail sent and its answer was lost", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500, Reason: "backendError", After: true})
		if _, _, err := f.send(s); err == nil {
			t.Fatal("no error")
		}
		if len(f.Mailbox.Sent()) != 1 || f.ledgerRows(t, drafts.Answer, "succeeded") != 0 {
			t.Fatalf("%d sent, and the ledger already knows", len(f.Mailbox.Sent()))
		}
		id, err := confirm(f, s)
		if err != nil || id != f.Mailbox.Sent()[0].MessageID {
			t.Fatalf("%q %v", id, err)
		}
		if !slices.Contains(f.Mailbox.MessageLabels(id), string(core.LabelEmailReplies)) || f.ledgerRows(t, drafts.Answer, "succeeded") != 1 {
			t.Error("the sending was not labelled and recorded")
		}
		var events int
		if err := f.DB.Owner.QueryRow(context.Background(), "select count(*) from audit_events where event_type = $1", drafts.Answer).Scan(&events); err != nil || events != 1 {
			t.Errorf("%d audit records of the sending (%v)", events, err)
		}
		if again, err := confirm(f, s); err != nil || again != id || len(f.Mailbox.Sent()) != 1 {
			t.Errorf("asked again: %q %v", again, err)
		}
	})
	t.Run("the label call failed after the sending", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		real := f.mailbox
		f.mailbox = noLabel{real}
		if _, _, err := f.send(s); err == nil {
			t.Fatal("no error")
		}
		f.mailbox = real
		if len(f.Mailbox.Sent()) != 1 {
			t.Fatalf("%d sent", len(f.Mailbox.Sent()))
		}
		id, err := confirm(f, s)
		if err != nil || id == "" || !slices.Contains(f.Mailbox.MessageLabels(id), string(core.LabelEmailReplies)) {
			t.Fatalf("%q %v, labels %v", id, err, f.Mailbox.MessageLabels(id))
		}
	})
}

// noLabel is a mailbox in which labelling fails.
type noLabel struct{ gmail.Client }

func (noLabel) AddLabel(context.Context, string, string) error {
	return errors.New("gmail: the connection was lost")
}

func TestASendingMustSayWhatItIs(t *testing.T) {
	f := setup(t)
	whole := f.sending(t)
	for name, change := range map[string]func(*drafts.Sending){
		"type":       func(s *drafts.Sending) { s.Type = "gmail.create_draft" },
		"key":        func(s *drafts.Sending) { s.Key = "" },
		"draft":      func(s *drafts.Sending) { s.DraftID = "" },
		"text":       func(s *drafts.Sending) { s.Body = "" },
		"label":      func(s *drafts.Sending) { s.Label = "" },
		"summary":    func(s *drafts.Sending) { s.Summary = "" },
		"recipients": func(s *drafts.Sending) { s.To = nil },
		"clock":      func(s *drafts.Sending) { s.Clock = nil },
	} {
		s := whole
		change(&s)
		if _, _, err := f.send(s); err == nil {
			t.Errorf("a sending without its %s was accepted", name)
		}
	}
	if len(f.Mailbox.Sent()) != 0 {
		t.Errorf("%d sent", len(f.Mailbox.Sent()))
	}
}

// PRD FR-09 and CLAUDE.md, rule 1: email is sent in one place. The Gmail connector offers
// SendDraft, and this package's Send is its only caller in the product. Whoever adds another
// caller must have a reason that survives this test's failure.
func TestOnlyThisPackageSends(t *testing.T) {
	var callers []string
	err := filepath.WalkDir(filepath.Join("..", ".."), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// A call, not the method's declaration in the connector or in its stand-ins.
		for _, line := range strings.Split(string(source), "\n") {
			if strings.Contains(line, ".SendDraft(") && !strings.HasPrefix(strings.TrimSpace(line), "func ") {
				callers = append(callers, filepath.ToSlash(path))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"../../internal/drafts/drafts.go"}; !slices.Equal(callers, want) {
		t.Errorf("SendDraft is called in %v, want %v", callers, want)
	}
}
