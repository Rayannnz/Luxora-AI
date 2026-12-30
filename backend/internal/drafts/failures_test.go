package drafts_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/ledger"
)

// PRD FR-08 and FR-09: whatever statement the database fails at, the caller hears of it, and the
// attempts after it end with one draft, sent once, both labelled and on record once.
func TestOneDraftIsSentOnceWhereverTheDatabaseFails(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	atEachStatement(t, f.World, func(pool *pgxpool.Pool) error {
		_, _, err := drafts.Create(ctx, pool, f.mailbox, f.FirmID, f.reply)
		return err
	}, func(statement string, err error) {
		if err == nil || len(f.Mailbox.Drafts()) > 1 {
			t.Errorf("failing at %q: %v, %d drafts", statement, err, len(f.Mailbox.Drafts()))
		}
	})
	if d, n := f.Mailbox.Drafts(), f.count(t, "audit_events where event_type = 'gmail.create_draft'"); len(d) != 1 || n != 1 {
		t.Fatalf("%d drafts, %d records", len(d), n)
	}

	f.set(t, "update integrations set send_answers = true")
	s := drafts.Sending{Type: drafts.Answer, Key: "send-key", MailboxID: f.MailboxID, DraftID: f.Mailbox.Drafts()[0].ID, ReplyTo: f.reply.ReplyTo, To: f.reply.To,
		Body: f.reply.Body, Label: f.reply.Label, Summary: "Sent an answer.", Clock: f.Clock}
	var id string
	atEachStatement(t, f.World, func(pool *pgxpool.Pool) (err error) {
		// As every job that sends does it.
		if id, err = drafts.Confirm(ctx, pool, f.mailbox, f.FirmID, s); err != nil || id != "" {
			return err
		}
		id, _, err = drafts.Send(ctx, pool, f.mailbox, f.FirmID, s)
		return err
	}, func(statement string, err error) {
		if err == nil || len(f.Mailbox.Sent()) > 1 {
			t.Errorf("failing at %q: %v, %d sent", statement, err, len(f.Mailbox.Sent()))
		}
	})
	sent := f.Mailbox.Sent()
	if len(sent) != 1 || sent[0].MessageID != id || len(f.Mailbox.Drafts()) != 0 {
		t.Fatalf("%d sent, %d drafts left, and the caller was told %q", len(sent), len(f.Mailbox.Drafts()), id)
	}
	if !slices.Contains(f.Mailbox.MessageLabels(id), string(core.LabelEmailReplies)) {
		t.Error("the sent message has no label")
	}
	if n := f.count(t, "audit_events where event_type = 'gmail.send_answer'"); n != 1 || f.ledgerRows(t, drafts.Answer, "succeeded") != 1 {
		t.Errorf("%d audit records of one sending", n)
	}
	if n := f.count(t, "audit_events where event_type = 'gmail.add_label' and summary like '%to a sent message.'"); n != 1 {
		t.Errorf("%d records of its label", n)
	}
}

// Gmail that cannot be asked for its labels, or for the conversation that may hold the draft of
// an earlier attempt, gets no draft: a guess could make a second one.
func TestNoDraftIsMadeOnAGuess(t *testing.T) {
	f := setup(t)
	f.Mailbox.FailNext(1, gmailfake.Failure{Method: "labels.list", Status: 500})
	if _, _, err := f.create(); err == nil || errors.Is(err, drafts.ErrNoLabel) || f.count(t, "action_executions") != 0 {
		t.Errorf("labels that could not be read: %v", err)
	}
	f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.create", Status: 500, After: true}) // made, and not heard of
	if _, _, err := f.create(); err == nil {
		t.Fatal("no error")
	}
	f.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.get", Status: 500})
	if _, _, err := f.create(); err == nil || len(f.Mailbox.Drafts()) != 1 {
		t.Errorf("a conversation that could not be read: %v, %d drafts", err, len(f.Mailbox.Drafts()))
	}
	if _, already, err := f.create(); err != nil || !already || len(f.Mailbox.Drafts()) != 1 {
		t.Errorf("in the end: already %t, %v, %d drafts", already, err, len(f.Mailbox.Drafts()))
	}
}

// PRD FR-10: hours that cannot be read are no open hours.
func TestNothingIsSentWithoutValidHours(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	f.set(t, "update firms set working_days = '{}'")
	if _, _, err := f.send(s); err == nil || errors.Is(err, drafts.ErrClosed) {
		t.Errorf("error %v", err)
	}
	f.untouched(t)
}

// goneThread is a mailbox whose conversation was deleted.
type goneThread struct{ gmail.Client }

func (goneThread) Thread(context.Context, string) (core.Thread, error) {
	return core.Thread{}, gmail.ErrNotFound
}

// What Confirm cannot find out stays unknown: it says so, or that nothing is known to be sent, and
// the record of the sending is not made up. It never sends.
func TestWhatConfirmCannotFindOut(t *testing.T) {
	ctx := context.Background()
	confirm := func(f *fixture, s drafts.Sending) (string, error) {
		return drafts.Confirm(ctx, f.DB.App, f.mailbox, f.FirmID, s)
	}
	t.Run("an incomplete question", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		for name, change := range map[string]func(*drafts.Sending){
			"type": func(s *drafts.Sending) { s.Type = "gmail.create_draft" }, "key": func(s *drafts.Sending) { s.Key = "" },
			"label": func(s *drafts.Sending) { s.Label = "" }, "summary": func(s *drafts.Sending) { s.Summary = "" },
			"conversation": func(s *drafts.Sending) { s.ReplyTo.ThreadID = "" },
		} {
			wrong := s
			change(&wrong)
			if id, err := confirm(f, wrong); err == nil || id != "" {
				t.Errorf("without its %s: %q %v", name, id, err)
			}
		}
		f.untouched(t)
	})
	t.Run("Gmail was never asked", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.get", Status: 500})
		if _, _, err := f.send(s); err == nil {
			t.Fatal("no error")
		}
		// Gmail is not needed to know it.
		f.Mailbox.FailNext(1, gmailfake.Failure{Status: 500})
		if id, err := confirm(f, s); err != nil || id != "" || f.ledgerRows(t, drafts.Answer, "failed") != 1 {
			t.Errorf("%q %v", id, err)
		}
		f.untouched(t)
	})
	t.Run("the answer was lost", func(t *testing.T) {
		f := setup(t)
		s := f.sending(t)
		f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500, After: true})
		if _, _, err := f.send(s); err == nil {
			t.Fatal("no error")
		}
		for _, method := range []string{"labels.list", "threads.get"} {
			f.Mailbox.FailNext(1, gmailfake.Failure{Method: method, Status: 500})
			if id, err := confirm(f, s); err == nil || id != "" || f.ledgerRows(t, drafts.Answer, "succeeded") != 0 {
				t.Errorf("%s failed: %q %v", method, id, err)
			}
		}
		f.set(t, "update action_executions set execution_status = 'running', started_at = now() where action_type = 'gmail.send_answer'")
		if id, err := confirm(f, s); !errors.Is(err, ledger.ErrInProgress) || id != "" {
			t.Errorf("while another worker sends: %q %v", id, err)
		}
		f.set(t, "update action_executions set execution_status = 'failed' where action_type = 'gmail.send_answer'")

		real := f.mailbox
		f.mailbox = goneThread{real}
		if id, err := confirm(f, s); err != nil || id != "" || f.ledgerRows(t, drafts.Answer, "succeeded") != 0 {
			t.Errorf("the conversation was deleted: %q %v", id, err)
		}
		f.mailbox = real

		f.Mailbox.DeleteLabel(string(core.LabelEmailReplies))
		if id, err := confirm(f, s); !errors.Is(err, drafts.ErrNoLabel) || id != "" {
			t.Errorf("without the label: %q %v", id, err)
		}
		f.Mailbox.AddLabel(string(core.LabelEmailReplies))
		if id, err := confirm(f, s); err != nil || id != f.Mailbox.Sent()[0].MessageID || len(f.Mailbox.Sent()) != 1 {
			t.Errorf("in the end: %q %v, %d sent", id, err, len(f.Mailbox.Sent()))
		}
	})
}
