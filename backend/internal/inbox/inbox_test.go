package inbox

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

var (
	now    = time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	office = core.Address{Name: "Example Law", Email: testkit.MailboxAddress}
	dana   = core.Address{Name: "Dana Pike", Email: "Dana@Pike-Law.example"}
)

type world struct {
	*testkit.World
	deps    Deps
	mailbox gmail.Client
}

func newWorld(t *testing.T) *world {
	t.Parallel()
	w := &world{World: testkit.New(t, now)}
	w.deps = Deps{Pool: w.DB.App, Clock: w.Clock, Log: slog.New(slog.DiscardHandler)}
	var err error
	if w.mailbox, err = w.Connectors.Gmail(context.Background(), w.FirmID, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	return w
}

// read is the mailbox check reading one conversation because a message in it is new.
func (w *world) read(t *testing.T, threadID string) {
	t.Helper()
	thread, err := w.mailbox.Thread(context.Background(), threadID)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.deps.OnThread(context.Background(), w.FirmID, w.MailboxID, thread); err != nil {
		t.Fatal(err)
	}
}

func (w *world) afterCheck(t *testing.T) {
	t.Helper()
	if err := w.deps.AfterCheck(context.Background(), w.FirmID, w.MailboxID, w.mailbox); err != nil {
		t.Fatal(err)
	}
}

// row is what is kept about one conversation, or "" when nothing is.
func (w *world) row(t *testing.T, threadID string) string {
	t.Helper()
	var row string
	err := w.DB.Owner.QueryRow(context.Background(), `
		select coalesce((select concat_ws(' | ', subject, from_name, from_email,
			case when incoming_at is null then 'nobody outside' when waiting then 'waiting' else 'answered' end,
			case when unread then 'unread' else 'read' end,
			case when has_draft then 'draft' else 'no draft' end,
			coalesce(replied_by->>'how', 'no reply'))
		from email_threads where provider_thread_id = $1), '')`, threadID).Scan(&row)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (w *world) want(t *testing.T, what, threadID, want string) {
	t.Helper()
	if got := w.row(t, threadID); got != want {
		t.Errorf("%s:\n got %s\nwant %s", what, got, want)
	}
}

func from(who core.Address, subject string) gmailfake.Message {
	return gmailfake.Message{From: who, To: []core.Address{office}, Subject: subject, Text: "A private body.", Headers: testkit.Verified(who)}
}

func sent(subject string) gmailfake.Message {
	return gmailfake.Message{From: office, To: []core.Address{dana}, Subject: subject, Text: "A private answer.", Labels: []string{"SENT"}}
}

// PRD FR-18: what is kept is who wrote last and what the firm did after it, never what was said.
func TestAConversationIsFollowedFromItsFirstEmailToItsAnswer(t *testing.T) {
	w := newWorld(t)
	thread := w.Mailbox.AddThread(from(dana, "Payoff letter"))
	w.read(t, thread)
	w.want(t, "an email from outside", thread, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | unread | no draft | no reply")

	// A draft answers nothing.
	replyTo, err := w.mailbox.Thread(context.Background(), thread)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := w.mailbox.CreateReplyDraft(context.Background(), replyTo.Messages[0], []core.Address{dana}, nil, "A private draft.")
	if err != nil {
		t.Fatal(err)
	}
	w.read(t, thread)
	w.want(t, "a draft in it", thread, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | unread | draft | no reply")

	// The firm sends it. Nobody of the firm's users owns the shared mailbox, so the person is not known.
	w.Clock.Advance(10 * time.Minute)
	w.Mailbox.PersonSends(draft.ID)
	w.read(t, thread)
	w.want(t, "answered", thread, "Payoff letter | Dana Pike | dana@pike-law.example | answered | unread | no draft | unknown")

	// A newer email from outside makes it wait again. The firm's earlier answer stays on record.
	w.Clock.Advance(10 * time.Minute)
	w.Mailbox.AddMessage(thread, from(dana, "Re: Payoff letter"))
	w.read(t, thread)
	w.want(t, "a newer email", thread, "Re: Payoff letter | Dana Pike | dana@pike-law.example | waiting | unread | no draft | unknown")

	var kept string
	if err := w.DB.Owner.QueryRow(context.Background(), "select row_to_json(t)::text from email_threads t").Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(kept, "private") {
		t.Errorf("email text was kept: %s", kept)
	}
}

// A colleague who answers from a mailbox of their own has answered, when Gmail verified the
// address. A message that only claims to be a colleague's has not.
func TestOnlyProofMakesAnAnswer(t *testing.T) {
	w := newWorld(t)
	sam := core.Address{Name: "Sam Lee", Email: testkit.StaffEmail}

	claimed := w.Mailbox.AddThread(from(dana, "Survey"))
	w.Mailbox.AddMessage(claimed, gmailfake.Message{From: sam, To: []core.Address{dana, office}, Subject: "Re: Survey", Text: "Done."})
	w.read(t, claimed)
	// The unverified message is itself the last email that the firm did not provably send.
	w.want(t, "an unverified claim", claimed, "Re: Survey | Sam Lee | sam.lee@firm.example | waiting | unread | no draft | no reply")

	proven := w.Mailbox.AddThread(from(dana, "Title report"))
	w.Mailbox.AddMessage(proven, gmailfake.Message{From: sam, To: []core.Address{dana, office}, Subject: "Re: Title report", Text: "Done.", Headers: testkit.Verified(sam)})
	w.read(t, proven)
	w.want(t, "a verified colleague", proven, "Title report | Dana Pike | dana@pike-law.example | answered | unread | no draft | unknown")
}

// What the history of new messages never tells: an email that somebody read, a draft that
// somebody discarded, and the mail that was there before the mailbox was connected.
func TestAfterACheckTheRowsFollowGmail(t *testing.T) {
	w := newWorld(t)
	thread := w.Mailbox.AddThread(from(dana, "Payoff letter"))
	w.read(t, thread)
	replyTo, err := w.mailbox.Thread(context.Background(), thread)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := w.mailbox.CreateReplyDraft(context.Background(), replyTo.Messages[0], []core.Address{dana}, nil, "A private draft.")
	if err != nil {
		t.Fatal(err)
	}
	// The check never read these two: they were in the mailbox before it was connected.
	before := w.Mailbox.AddThread(from(dana, "Older question"))
	own := w.Mailbox.AddThread(gmailfake.Message{From: core.Address{Email: testkit.StaffEmail}, To: []core.Address{office}, Subject: "Lunch",
		Headers: testkit.Verified(core.Address{Email: testkit.StaffEmail})})

	w.afterCheck(t)
	w.want(t, "a draft appeared", thread, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | unread | draft | no reply")
	w.want(t, "unread mail from before", before, "Older question | Dana Pike | dana@pike-law.example | waiting | unread | no draft | no reply")
	// A colleague's own email waits for nobody, and has a row so that it is not read at every check.
	w.want(t, "the firm's own mail", own, "Lunch |  |  | nobody outside | read | no draft | unknown")

	w.Mailbox.PersonDiscards(draft.ID)
	w.Mailbox.PersonReads(replyTo.Messages[0].ID)
	w.afterCheck(t)
	w.want(t, "read, draft discarded", thread, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | read | no draft | no reply")
	w.want(t, "still unread", before, "Older question | Dana Pike | dana@pike-law.example | waiting | unread | no draft | no reply")

	// After a day the unread mark is no longer followed: the dashboard has let the email go.
	w.Clock.Advance(Window + time.Hour)
	beforeThread, err := w.mailbox.Thread(context.Background(), before)
	if err != nil {
		t.Fatal(err)
	}
	w.Mailbox.PersonReads(beforeThread.Messages[0].ID)
	w.afterCheck(t)
	w.want(t, "older than the window", before, "Older question | Dana Pike | dana@pike-law.example | waiting | unread | no draft | no reply")
}

// A failure of Gmail is an error, never "nothing to do" (PRD FR-12).
func TestAFailedSearchIsAnError(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.list", Status: 500})
	if err := w.deps.AfterCheck(context.Background(), w.FirmID, w.MailboxID, w.mailbox); err == nil {
		t.Error("a failed search was not reported")
	}
}

// Gmail's ids are unique within one mailbox only, so another mailbox of the firm, and a mailbox of
// another firm, can hold a conversation of the same id. The check of one mailbox changes the rows of
// that mailbox alone.
func TestACheckFollowsItsOwnMailboxOnly(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	desk := core.Address{Name: "Example Law", Email: "desk@firm.example"}
	fake, second := w.AddMailbox(t, "Desk", desk.Email)
	other := w.DB.Firm(t, "Second Example")
	var theirs string
	if err := w.DB.Owner.QueryRow(ctx, "insert into integrations (firm_id, provider, name, status) values ($1, 'gmail', 'Main', 'connected') returning id::text", other).Scan(&theirs); err != nil {
		t.Fatal(err)
	}
	id := w.Mailbox.AddThread(from(dana, "Payoff letter"))
	if fake.AddThread(from(dana, "Survey")) != id {
		t.Fatal("the conversations have different ids, so this test does not prove what it says")
	}
	inDesk, err := w.Connectors.Gmail(ctx, w.FirmID, second)
	if err != nil {
		t.Fatal(err)
	}
	for mailboxID, mailbox := range map[string]gmail.Client{w.MailboxID: w.mailbox, second: inDesk} {
		thread, err := mailbox.Thread(ctx, id)
		if err == nil {
			err = w.deps.OnThread(ctx, w.FirmID, mailboxID, thread)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	// Someone begins an answer in the second mailbox, and its row says so.
	survey, err := inDesk.Thread(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inDesk.CreateReplyDraft(ctx, survey.Messages[0], []core.Address{dana}, nil, "A private draft."); err != nil {
		t.Fatal(err)
	}
	if err := w.deps.AfterCheck(ctx, w.FirmID, second, inDesk); err != nil {
		t.Fatal(err)
	}
	if _, err := w.DB.Owner.Exec(ctx, `insert into email_threads (firm_id, integration_id, provider_thread_id, subject, from_email, incoming_message_id, incoming_at, waiting, unread, has_draft)
		values ($1, $2, $3, 'Theirs', 'x@elsewhere.example', 'm', $4, true, true, true)`, other, theirs, id, now); err != nil {
		t.Fatal(err)
	}
	state := func() (all string) {
		t.Helper()
		if err := w.DB.Owner.QueryRow(ctx, "select string_agg(subject || case when unread then ' unread' else ' read' end || case when has_draft then ' draft' else '' end, ', ' order by subject) from email_threads").Scan(&all); err != nil {
			t.Fatal(err)
		}
		return all
	}
	if got, want := state(), "Payoff letter unread, Survey unread draft, Theirs unread draft"; got != want {
		t.Fatalf("before: %s, want %s", got, want)
	}
	// The email in the first mailbox is read, and no draft waits there. Its check says so of that one
	// alone.
	w.Mailbox.PersonReads(w.message(t, id))
	w.afterCheck(t)
	if got, want := state(), "Payoff letter read, Survey unread draft, Theirs unread draft"; got != want {
		t.Errorf("after the check of the first mailbox: %s, want %s", got, want)
	}
	// The second mailbox's check reads its own, and the first one's stays read.
	if err := w.deps.AfterCheck(ctx, w.FirmID, second, inDesk); err != nil {
		t.Fatal(err)
	}
	if got, want := state(), "Payoff letter read, Survey unread draft, Theirs unread draft"; got != want {
		t.Errorf("after the check of the second mailbox: %s, want %s", got, want)
	}
	// A check that names another firm's mailbox finds none of its rows.
	if err := w.deps.AfterCheck(ctx, w.FirmID, theirs, w.mailbox); err != nil {
		t.Fatal(err)
	}
	if got, want := state(), "Payoff letter read, Survey unread draft, Theirs unread draft"; got != want {
		t.Errorf("after a check that named the other firm's mailbox: %s, want %s", got, want)
	}
}
