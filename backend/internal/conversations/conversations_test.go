package conversations

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/store"
	"luxora/backend/internal/testkit"
)

var (
	now    = time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	office = core.Address{Name: "Example Law", Email: testkit.MailboxAddress}
	dana   = core.Address{Name: "Dana Pike", Email: "dana@pike-law.example"}
)

type world struct {
	*testkit.World
	deps Deps
}

// newWorld is a firm with one matter, 2026-0377, whose contact is Dana Pike.
func newWorld(t *testing.T) *world {
	t.Parallel()
	w := &world{World: testkit.New(t, now)}
	w.deps = Deps{Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock, Log: slog.New(slog.DiscardHandler)}
	w.InFirm(t, func(tx pgx.Tx) error {
		id, err := store.SaveMatter(context.Background(), tx, core.Matter{ProviderID: "m-1", DisplayNumber: "2026-0377", Status: "Open"})
		if err != nil {
			return err
		}
		return store.SaveContacts(context.Background(), tx, id, []core.Contact{{ProviderID: "c-1", Name: "Dana Pike", Email: dana.Email}})
	})
	return w
}

// read is the mailbox check: it reads the conversation from the mailbox and passes it on.
func (w *world) read(t *testing.T, threadID string) {
	t.Helper()
	mailbox, err := w.Connectors.Gmail(context.Background(), w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := mailbox.Thread(context.Background(), threadID)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.deps.OnThread(context.Background(), w.FirmID, w.MailboxID, thread); err != nil {
		t.Fatal(err)
	}
}

func (w *world) one(t *testing.T, query string, args ...any) (value string) {
	t.Helper()
	if err := w.DB.Owner.QueryRow(context.Background(), query, args...).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

// row is what the firm keeps about one conversation, or "" when it keeps nothing.
func (w *world) row(t *testing.T, threadID string) string {
	t.Helper()
	return w.one(t, `select coalesce((select link_method || ' ' || message_count || ' ' || subject || ' ' || people::text || ' ' || senders::text
		from matter_threads where provider_thread_id = $1), '')`, threadID)
}

func sent(subject string, to core.Address, headers map[string]string) gmailfake.Message {
	return gmailfake.Message{From: office, To: []core.Address{to}, Subject: subject, Text: "A private body.", Labels: []string{"SENT"}, Headers: headers}
}

// PRD FR-17: a conversation that the firm itself began is a matter's when its own words or its
// recipient name one matter. What is kept is who and when, never what was said.
func TestAConversationTheFirmBeganIsNotedUnderItsMatter(t *testing.T) {
	w := newWorld(t)
	stranger := core.Address{Email: "someone@elsewhere.example"}

	byContact := w.Mailbox.AddThread(sent("Survey", dana, map[string]string{"X-Google-Sender-Delegation": testkit.StaffEmail + " Trusted Delivery"}))
	w.read(t, byContact)
	want := `sender_address 1 Survey [{"firm": true, "email": "closings@firm.example"}, {"firm": false, "email": "dana@pike-law.example"}] ` +
		`[{"how": "delegation", "name": "` + testkit.StaffEmail + `", "address": "` + testkit.StaffEmail + `"}]`
	if got := w.row(t, byContact); got != want {
		t.Errorf("written to a contact of the matter:\n%s\nwant\n%s", got, want)
	}

	byNumber := w.Mailbox.AddThread(sent("Re 2026-0377", stranger, nil))
	w.read(t, byNumber)
	if got := w.one(t, "select link_method || ' ' || link_confidence from matter_threads where provider_thread_id = $1", byNumber); got != "matter_number 0.950" {
		t.Errorf("the firm wrote the matter's number: %s", got)
	}

	// Nothing names a matter, or nothing was sent: the conversation is nobody's.
	nothing := w.Mailbox.AddThread(sent("Lunch", stranger, nil))
	arrived := w.Mailbox.AddThread(gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "2026-0377", Text: "Hello.", Headers: testkit.Verified(dana)})
	for _, id := range []string{nothing, arrived} {
		w.read(t, id)
		if got := w.row(t, id); got != "" {
			t.Errorf("a conversation that is no matter's was kept: %s", got)
		}
	}

	// A reply arrives in a conversation that is the matter's: the summary follows.
	w.Mailbox.AddMessage(byContact, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Re: Survey", Text: "Next week.", Headers: testkit.Verified(dana)})
	w.read(t, byContact)
	if got := w.one(t, "select message_count::text || ' ' || array_length(message_ids, 1) from matter_threads where provider_thread_id = $1", byContact); got != "2 2" {
		t.Errorf("after a reply: %s", got)
	}
	if n := w.one(t, "select count(*)::text from matter_threads t where t::text like '%private body%' or t::text like '%Next week%'"); n != "0" {
		t.Errorf("%s rows hold email text", n)
	}

	// A person said that a conversation is not this matter's. The rules never bring it back.
	w.InFirm(t, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), "update matter_threads set state = 'not_related' where provider_thread_id = $1", byNumber)
		return err
	})
	w.Mailbox.AddMessage(byNumber, sent("Re 2026-0377 again", stranger, nil))
	w.read(t, byNumber)
	if got := w.one(t, "select state || ' ' || message_count from matter_threads where provider_thread_id = $1", byNumber); got != "not_related 2" {
		t.Errorf("after a person took it off the matter: %s", got)
	}
}

// A conversation that another workflow linked, or that was there before this feature, is read
// by the sweep. One that is gone from Gmail is not asked for again.
func TestTheSweepReadsWhatWasLinkedButNeverRead(t *testing.T) {
	w := newWorld(t)
	there := w.Mailbox.AddThread(sent("Survey", dana, nil))
	w.InFirm(t, func(tx pgx.Tx) error {
		for _, id := range []string{there, "gone-from-gmail"} {
			err := store.LinkThread(context.Background(), tx, store.ThreadLink{IntegrationID: w.MailboxID, ThreadID: id, MatterProviderID: "m-1", Method: "follow_up", Confidence: 1})
			if err != nil {
				return err
			}
		}
		return nil
	})
	sweep := &sweepWorker{Deps: w.deps}
	if err := sweep.firm(context.Background(), w.FirmID); err != nil {
		t.Fatal(err)
	}
	if got := w.one(t, "select string_agg(message_count::text || ' ' || (summarised_at is not null), ', ' order by message_count desc) from matter_threads"); got != "1 true, 0 true" {
		t.Errorf("after the sweep: %s", got)
	}
	// Nothing is left to read: a conversation that is gone is not asked for again.
	if n := w.one(t, "select count(*)::text from matter_threads where summarised_at is null"); n != "0" {
		t.Errorf("%s conversations are still to read", n)
	}

	// A mailbox that is not connected is left for later, without an error that fails the sweep.
	w.InFirm(t, func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), "update matter_threads set summarised_at = null"); err != nil {
			return err
		}
		_, err := tx.Exec(context.Background(), "update integrations set status = 'not_connected' where id = $1", w.MailboxID)
		return err
	})
	if err := sweep.firm(context.Background(), w.FirmID); err != nil {
		t.Errorf("with the mailbox not connected: %v", err)
	}
}
