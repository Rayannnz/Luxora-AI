package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// withoutColumn makes every statement that names the column fail.
func (o *office) withoutColumn(table, column string) (restore func()) {
	o.Helper()
	o.exec("alter table " + table + " rename column " + column + " to out_of_reach")
	return func() { o.Helper(); o.exec("alter table " + table + " rename column out_of_reach to " + column) }
}

// refusing makes every statement of these kinds ("insert or update") on the table fail.
func (o *office) refusing(table, events string) (restore func()) {
	o.Helper()
	o.exec(`create or replace function refuse() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$`)
	o.exec("create trigger refuse before " + events + " on " + table + " for each statement execute function refuse()")
	return func() { o.Helper(); o.exec("drop trigger refuse on " + table) }
}

// A question that the database does not answer is an error. It is never an empty answer, which the
// rules would read as "no matter", "nobody" or "may not send".
func TestAQuestionTheDatabaseDoesNotAnswerIsAnError(t *testing.T) {
	const mailboxThread = "t1"
	for _, c := range []struct {
		name, table, column, says string
		ask                       func(ctx context.Context, tx pgx.Tx, mailbox, email string) (any, error)
	}{
		{"matters", "matters", "status", "reading matters", func(ctx context.Context, tx pgx.Tx, _, _ string) (any, error) { return store.KnownMatters(ctx, tx) }},
		{"custom fields", "matter_custom_fields", "field_value", "reading custom fields", func(ctx context.Context, tx pgx.Tx, _, _ string) (any, error) { return store.KnownMatters(ctx, tx) }},
		{"contacts", "matter_contacts", "phone", "reading contacts", func(ctx context.Context, tx pgx.Tx, _, _ string) (any, error) { return store.KnownMatters(ctx, tx) }},
		{"tasks", "clio_tasks", "name", "reading tasks", func(ctx context.Context, tx pgx.Tx, _, _ string) (any, error) { return store.KnownMatters(ctx, tx) }},
		{"the firm's addresses", "integrations", "account_reference", "store: ", func(ctx context.Context, tx pgx.Tx, _, _ string) (any, error) { return store.FirmAddresses(ctx, tx) }},
		{"what a person chose", "email_task_matches", "evidence", "reading the match of an email", func(ctx context.Context, tx pgx.Tx, _, email string) (any, error) {
			_, found, err := store.ChosenMatch(ctx, tx, email)
			return found, err
		}},
		{"the matter of a conversation", "matters", "provider_matter_id", "reading the matter of a conversation", func(ctx context.Context, tx pgx.Tx, mailbox, _ string) (any, error) {
			return store.ThreadMatter(ctx, tx, mailbox, mailboxThread)
		}},
		{"the follow-up of a conversation", "follow_up_groups", "thread_tied", "reading the follow-up of a conversation", func(ctx context.Context, tx pgx.Tx, mailbox, _ string) (any, error) {
			return store.FollowUpMatter(ctx, tx, mailbox, mailboxThread)
		}},
		{"what a mailbox may send", "integrations", "send_answers", "reading what a mailbox may send", func(ctx context.Context, tx pgx.Tx, mailbox, _ string) (any, error) {
			return store.MailboxSending(ctx, tx, mailbox)
		}},
		{"the mailbox of the senders", "integrations", "account_reference", "reading a mailbox's address", loadSenders},
		{"the staff", "users", "name", "reading users", loadSenders},
		{"what the system sent", "action_executions", "target_record_id", "reading sendings", loadSenders},
		{"the conversations of a matter", "matter_threads", "senders", "reading conversations", func(ctx context.Context, tx pgx.Tx, _, _ string) (any, error) {
			return store.MatterThreads(ctx, tx, "")
		}},
		{"the custom reminders of tasks", "task_reminders", "written_on", "reading custom reminders", func(ctx context.Context, tx pgx.Tx, _, _ string) (any, error) {
			return store.TaskReminders(ctx, tx, []string{"9201"})
		}},
		{"the contacts staff took from Clio", "watched_contacts", "provider_contact_id", "provider_contact_id", func(ctx context.Context, tx pgx.Tx, _, _ string) (any, error) {
			return store.PickedContacts(ctx, tx)
		}},
		{"the lists a contact is on", "watched_contacts", "kind", "following Clio's contacts", func(ctx context.Context, tx pgx.Tx, _, _ string) (any, error) {
			_, _, err := store.FollowPicked(ctx, tx, []string{"8"}, nil)
			return nil, err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := newOffice(t)
			mailbox := o.mailbox(true)
			email := o.email(mailbox, mailboxThread, "m1")
			ask := func() error {
				ctx := context.Background()
				return db.WithFirm(ctx, o.d.App, o.firm, func(tx pgx.Tx) error { _, err := c.ask(ctx, tx, mailbox, email); return err })
			}
			if err := ask(); err != nil {
				t.Fatalf("before the fault: %v", err)
			}
			restore := o.withoutColumn(c.table, c.column)
			// The first time the statement is still prepared and fails when it runs. The second
			// time the database refuses to prepare it.
			for range 2 {
				if err := ask(); err == nil || !strings.Contains(err.Error(), c.says) {
					t.Errorf("got %v, want an error that says %q", err, c.says)
				}
			}
			restore()
			if err := ask(); err != nil {
				t.Errorf("once the database answers again: %v", err)
			}
		})
	}
}

func loadSenders(ctx context.Context, tx pgx.Tx, mailbox, _ string) (any, error) {
	return store.LoadSenders(ctx, tx, mailbox, core.Thread{ID: "t1", Messages: []core.Message{{ID: "m1"}}})
}

// Something that is saved in several steps is saved whole or not at all.
func TestWhatCannotBeSavedWholeIsNotSaved(t *testing.T) {
	matter := core.Matter{ProviderID: "9101", DisplayNumber: "new", CustomFields: []core.CustomField{{FieldID: "1", Name: "DEAD", Value: "Yes"}}}
	type ids struct{ mailbox, email, matter string }
	link := func(ctx context.Context, tx pgx.Tx, id ids) error {
		return store.LinkThread(ctx, tx, store.ThreadLink{IntegrationID: id.mailbox, ThreadID: "t1", MatterID: id.matter, Method: rules.MatchChosen, Confidence: 1, ByPerson: true})
	}
	match := func(ctx context.Context, tx pgx.Tx, id ids) error {
		_, err := store.SaveEmailMatch(ctx, tx, store.EmailMatch{EmailMessageID: id.email, MatterID: id.matter, Method: "sender", Confidence: 0.9, Settled: store.MatchAccepted})
		return err
	}
	saveMatter := func(ctx context.Context, tx pgx.Tx, _ ids) error {
		_, err := store.SaveMatter(ctx, tx, matter)
		return err
	}
	saveContacts := func(ctx context.Context, tx pgx.Tx, id ids) error {
		return store.SaveContacts(ctx, tx, id.matter, []core.Contact{{ProviderID: "8", Name: "New", Role: "Client"}})
	}
	// What Clio says of the lists of contacts: one address left, one name changed, one address came.
	followClients := func(ctx context.Context, tx pgx.Tx, _ ids) error {
		_, _, err := store.FollowClients(ctx, tx, []core.DirectoryContact{{ProviderID: "5", Name: "Rosa Rivera", Emails: []string{"rosa@rivera.example"}}})
		return err
	}
	followPicked := func(ctx context.Context, tx pgx.Tx, _ ids) error {
		_, _, err := store.FollowPicked(ctx, tx, []string{"8"}, []core.DirectoryContact{{ProviderID: "8", Name: "Northgate Title", Emails: []string{"desk@northgate.example"}}})
		return err
	}
	for _, c := range []struct {
		name  string
		fault func(o *office) func()
		says  string
		save  func(ctx context.Context, tx pgx.Tx, id ids) error
	}{
		{"a matter", func(o *office) func() { return o.refusing("matters", "insert") }, "saving matter", saveMatter},
		{"a custom field", func(o *office) func() { return o.refusing("matter_custom_fields", "insert") }, "saving a custom field", saveMatter},
		{"a custom field that is gone", func(o *office) func() { return o.refusing("matter_custom_fields", "delete") }, "store: ", saveMatter},
		{"the contacts before", func(o *office) func() { return o.refusing("matter_contacts", "delete") }, "store: ", saveContacts},
		{"a contact", func(o *office) func() { return o.refusing("matter_contacts", "insert") }, "saving a contact", saveContacts},
		{"a task", func(o *office) func() { return o.refusing("clio_tasks", "insert") }, "saving task", func(ctx context.Context, tx pgx.Tx, _ ids) error {
			_, err := store.SaveTask(ctx, tx, core.Task{ProviderID: "9201", Name: "Follow up"}, core.DueToday)
			return err
		}},
		{"a match", func(o *office) func() { return o.refusing("email_task_matches", "insert") }, "saving the match of an email", match},
		{"the conversation of a match", func(o *office) func() { return o.withoutColumn("email_messages", "provider_thread_id") }, "reading the conversation of an email", match},
		{"the link of a match", func(o *office) func() { return o.refusing("matter_threads", "insert") }, "linking a conversation to a matter", match},
		{"a link", func(o *office) func() { return o.refusing("matter_threads", "insert") }, "linking a conversation to a matter", link},
		{"a summary", func(o *office) func() { return o.refusing("matter_threads", "update") }, "saving the summary of a conversation", func(ctx context.Context, tx pgx.Tx, id ids) error {
			_, err := store.SaveThreadSummary(ctx, tx, id.mailbox, "t0", rules.ThreadSummary{Subject: "new"})
			return err
		}},
		{"a review item", func(o *office) func() { return o.refusing("review_items", "insert") }, "queueing a review item", func(ctx context.Context, tx pgx.Tx, _ ids) error {
			_, _, err := store.AddReviewItem(ctx, tx, store.ReviewItem{Kind: "manual", Title: "Look", Reason: "Because"})
			return err
		}},
		{"a client who left", func(o *office) func() { return o.refusing("watched_contacts", "delete") }, "following Clio's clients", followClients},
		{"a client who came", func(o *office) func() { return o.refusing("watched_contacts", "insert") }, "following Clio's clients", followClients},
		{"an address that a contact no longer has", func(o *office) func() { return o.refusing("watched_contacts", "delete") }, "following Clio's contacts", followPicked},
		{"an address that a contact now has", func(o *office) func() { return o.refusing("watched_contacts", "insert") }, "following Clio's contacts", followPicked},
		{"a contact put on a list", func(o *office) func() { return o.refusing("watched_contacts", "insert") }, "adding a contact from Clio", func(ctx context.Context, tx pgx.Tx, _ ids) error {
			_, err := store.PickContact(ctx, tx, "vip", core.DirectoryContact{ProviderID: "9", Name: "Morgan Ellis", Emails: []string{"morgan@ellis.example"}})
			return err
		}},
		{"a custom reminder that was written", func(o *office) func() { return o.refusing("task_reminders", "update") }, "a custom reminder was written", func(ctx context.Context, tx pgx.Tx, _ ids) error {
			return store.TaskReminderWritten(ctx, tx, []string{"9201"}, core.MustDate("2026-12-23"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := newOffice(t)
			id := ids{mailbox: o.mailbox(true)}
			id.email = o.email(id.mailbox, "t1", "m1")
			id.matter = o.matter(core.Matter{ProviderID: "9101", DisplayNumber: "old", CustomFields: []core.CustomField{{FieldID: "2", Name: "Old", Value: "Old"}}})
			o.in(func(ctx context.Context, tx pgx.Tx) error {
				if err := store.SaveContacts(ctx, tx, id.matter, []core.Contact{{ProviderID: "7", Name: "Old", Role: "Client"}}); err != nil {
					return err
				}
				return store.LinkThread(ctx, tx, store.ThreadLink{IntegrationID: id.mailbox, ThreadID: "t0", MatterID: id.matter, Method: rules.MatchChosen, Confidence: 1})
			})
			o.exec(`insert into watched_contacts (firm_id, kind, name, email, provider_contact_id, automatic) values
				($1, 'priority', 'Ada Okafor', 'ada@okafor.example', '4', true), ($1, 'vip', 'Northgate Title', 'orders@northgate.example', '8', false)`, o.firm)
			o.exec("insert into task_reminders (firm_id, provider_task_id, remind_on, set_by) values ($1, '9201', '2026-12-23', $2)",
				o.firm, o.d.User(t, o.firm, "sam.lee@firm.example", "staff"))
			const all = `select concat_ws(' | ', (select string_agg(m::text, ',') from matters m), (select string_agg(f::text, ',') from matter_custom_fields f),
				(select string_agg(c::text, ',') from matter_contacts c), (select string_agg(x::text, ',') from clio_tasks x),
				(select string_agg(e::text, ',') from email_task_matches e), (select string_agg(l::text, ',') from matter_threads l),
				(select string_agg(r::text, ',') from review_items r), (select count(*) from audit_events),
				(select string_agg(w::text, ',') from watched_contacts w), (select string_agg(c::text, ',') from task_reminders c))`
			before := o.one(all)
			save := func() error {
				ctx := context.Background()
				return db.WithFirm(ctx, o.d.App, o.firm, func(tx pgx.Tx) error { return c.save(ctx, tx, id) })
			}
			restore := c.fault(o)
			if err := save(); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("got %v, want an error that says %q", err, c.says)
			}
			if after := o.one(all); after != before {
				t.Errorf("part of it was saved:\n%s\nbefore:\n%s", after, before)
			}
			restore()
			if err := save(); err != nil {
				t.Errorf("once the database takes it: %v", err)
			}
			if o.one(all) == before {
				t.Error("nothing was saved the second time")
			}
		})
	}
}

// A person decides on the waiting item in the moment between "it waits already" and the question
// for its number. The job then fails and is tried again: the problem is not lost in silence.
func TestAnItemDecidedInTheSameMomentIsAnError(t *testing.T) {
	o := newOffice(t)
	item := store.ReviewItem{Kind: "manual", Title: "Look", Reason: "Because", DedupeKey: "k"}
	o.review(item)
	o.exec(`create function decide() returns trigger language plpgsql as $$ begin update review_items set status = 'rejected'; return null; end $$`)
	o.exec("create trigger decide after insert on review_items for each statement execute function decide()")
	add := func() (added bool, err error) {
		ctx := context.Background()
		err = db.WithFirm(ctx, o.d.App, o.firm, func(tx pgx.Tx) (err error) { _, added, err = store.AddReviewItem(ctx, tx, item); return err })
		return added, err
	}
	if added, err := add(); added || !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("added %t, %v; want an error", added, err)
	}
	// The next attempt finds it decided, and queues the problem again.
	o.exec("drop trigger decide on review_items")
	o.exec("update review_items set status = 'rejected'")
	if added, err := add(); !added || err != nil {
		t.Errorf("the next attempt: added %t, %v", added, err)
	}
	o.want("items waiting", "1", "select count(*) from review_items where status = 'pending'")
}

// Only a mailbox of the firm that is there can send. Anything else sends nothing.
func TestAMailboxThatIsNotThereSendsNothing(t *testing.T) {
	o := newOffice(t)
	on := o.mailbox(true)
	o.exec("update integrations set send_reminders = true, send_answers = true where id = $1", on)
	other := o.insert("insert into integrations (firm_id, provider, name, send_reminders, send_answers) values ($1, 'gmail', 'theirs', true, true) returning id::text", o.d.Firm(t, "Another Firm"))
	for name, c := range map[string]struct {
		id   string
		want store.Sending
	}{
		"switched on":           {on, store.Sending{Reminders: true, Answers: true}},
		"no mailbox":            {"", store.Sending{}},
		"one that was deleted":  {"00000000-0000-0000-0000-000000000001", store.Sending{}},
		"one of the other firm": {other, store.Sending{}},
	} {
		o.in(func(ctx context.Context, tx pgx.Tx) error {
			got, err := store.MailboxSending(ctx, tx, c.id)
			if got != c.want {
				t.Errorf("%s: %+v, want %+v", name, got, c.want)
			}
			return err
		})
	}
}

// A summary without times keeps the time of the last email that was known.
func TestASummaryWithoutTimes(t *testing.T) {
	o := newOffice(t)
	mailbox, matter := o.mailbox(true), o.matter(core.Matter{ProviderID: "9101"})
	last := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	o.in(func(ctx context.Context, tx pgx.Tx) error {
		if err := store.LinkThread(ctx, tx, store.ThreadLink{IntegrationID: mailbox, ThreadID: "t1", MatterID: matter, Method: rules.MatchChosen, Confidence: 1}); err != nil {
			return err
		}
		for _, s := range []rules.ThreadSummary{{First: last.Add(-time.Hour), Last: last}, {}} {
			if linked, err := store.SaveThreadSummary(ctx, tx, mailbox, "t1", s); err != nil || !linked {
				t.Errorf("linked %t, %v", linked, err)
			}
		}
		threads, err := store.MatterThreads(ctx, tx, matter)
		if err != nil || len(threads) != 1 || !threads[0].First.IsZero() || !threads[0].Last.Equal(last) {
			t.Errorf("got %+v, %v", threads, err)
		}
		return nil
	})
}
