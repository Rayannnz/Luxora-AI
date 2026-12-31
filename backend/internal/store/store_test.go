package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/store"
)

type office struct {
	*testing.T
	d    *dbtest.DB
	firm string
}

func newOffice(t *testing.T) *office {
	t.Parallel()
	d := dbtest.New(t)
	return &office{t, d, d.Firm(t, "Example Law")}
}

// in runs fn as the program does, in a transaction of the firm.
func (o *office) in(fn func(ctx context.Context, tx pgx.Tx) error) {
	o.Helper()
	ctx := context.Background()
	if err := db.WithFirm(ctx, o.d.App, o.firm, func(tx pgx.Tx) error { return fn(ctx, tx) }); err != nil {
		o.Fatal(err)
	}
}

func (o *office) one(query string, args ...any) (out string) {
	o.Helper()
	if err := o.d.Owner.QueryRow(context.Background(), "select coalesce(("+query+")::text, 'null')", args...).Scan(&out); err != nil {
		o.Fatal(err)
	}
	return out
}

func (o *office) want(what, want, query string, args ...any) {
	o.Helper()
	if got := o.one(query, args...); got != want {
		o.Errorf("%s: got %q, want %q", what, got, want)
	}
}

func (o *office) exec(statement string, args ...any) {
	o.Helper()
	if _, err := o.d.Owner.Exec(context.Background(), statement, args...); err != nil {
		o.Fatal(err)
	}
}

func (o *office) matter(m core.Matter) (id string) {
	o.Helper()
	o.in(func(ctx context.Context, tx pgx.Tx) (err error) { id, err = store.SaveMatter(ctx, tx, m); return err })
	return id
}

func (o *office) task(t core.Task, status core.DueStatus) (id string) {
	o.Helper()
	o.in(func(ctx context.Context, tx pgx.Tx) (err error) {
		id, err = store.SaveTask(ctx, tx, t, status)
		return err
	})
	return id
}

func (o *office) known() (out []store.KnownMatter) {
	o.Helper()
	o.in(func(ctx context.Context, tx pgx.Tx) (err error) { out, err = store.KnownMatters(ctx, tx); return err })
	return out
}

// ---- The copy of Clio ----

// The copy says what Clio says now: a field that is gone from the matter is gone from the copy.
func TestAMatterIsReplacedByWhatClioSays(t *testing.T) {
	o := newOffice(t)
	const fields = "select string_agg(field_id || ':' || field_name || '=' || field_value, ' ' order by field_id) from matter_custom_fields"
	first := core.Matter{ProviderID: "9101", DisplayNumber: "00012-Rivera", Description: "Rivera purchase", Status: "Open", ETag: "v1",
		UpdatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		CustomFields: []core.CustomField{{FieldID: "1", Name: "DEAD", Value: "No"}, {FieldID: "2", Name: "TITLE COMPANY", Value: "Example Title"},
			{Name: " Notes ", Value: "a"}}}
	id := o.matter(first)
	o.want("fields", "1:DEAD=No 2:TITLE COMPANY=Example Title name:notes: Notes =a", fields)

	changed := core.Matter{ProviderID: "9101", DisplayNumber: "00012-Rivera", Status: "Closed", ETag: "v2",
		CustomFields: []core.CustomField{{FieldID: "1", Name: "DEAD FILE", Value: "Yes"}}}
	if again := o.matter(changed); again != id {
		t.Errorf("the same matter has two rows: %s and %s", id, again)
	}
	o.want("fields after a change", "1:DEAD FILE=Yes", fields)
	o.want("matter", "Closed||v2|t", "select concat_ws('|', status, description, etag, provider_updated_at is null) from matters")
	o.matter(core.Matter{ProviderID: "9101"})
	o.want("a matter with no fields", "null", fields)
	o.want("matters", "1", "select count(*) from matters")
}

func TestContactsAreReplaced(t *testing.T) {
	o := newOffice(t)
	matter, other := o.matter(core.Matter{ProviderID: "9101"}), o.matter(core.Matter{ProviderID: "9102"})
	save := func(matter string, contacts ...core.Contact) {
		t.Helper()
		o.in(func(ctx context.Context, tx pgx.Tx) error { return store.SaveContacts(ctx, tx, matter, contacts) })
	}
	const contacts = "select string_agg(concat_ws(':', name, role, email, phone, is_client), ' ' order by role) from matter_contacts where matter_id = $1"
	dana := core.Contact{ProviderID: "7", Name: "Dana", Role: "Seller Attorney", Email: "dana@pike-law.example", Phone: "555-0100"}
	asClient := dana
	asClient.Role, asClient.IsClient = "Client", true
	save(other, dana)
	save(matter, dana, dana, asClient) // Clio can list a person twice, and in two roles
	o.want("contacts", "Dana:Client:dana@pike-law.example:555-0100:t Dana:Seller Attorney:dana@pike-law.example:555-0100:f", contacts, matter)
	dana.Email = "dana@new-office.example"
	save(matter, dana)
	o.want("after a change", "Dana:Seller Attorney:dana@new-office.example:555-0100:f", contacts, matter)
	save(matter)
	o.want("with nobody left", "null", contacts, matter)
	o.want("the other matter", "Dana:Seller Attorney:dana@pike-law.example:555-0100:f", contacts, other)
}

func TestATaskIsReplacedByWhatClioSays(t *testing.T) {
	o := newOffice(t)
	matter := o.matter(core.Matter{ProviderID: "9101"})
	due := core.MustDate("2026-12-23")
	task := core.Task{ProviderID: "9201", MatterProviderID: "9101", Name: "Follow up", Description: "Called 12/1", DueDate: &due, ProviderStatus: "pending",
		Priority: "High", AssigneeID: "5", AssigneeName: "Jordan Lee", ETag: "v1"}
	id := o.task(task, core.DueToday)
	const row = "select concat_ws('|', matter_id, name, description, coalesce(due_date::text, '-'), complete, provider_status, priority, assignee_reference, assignee_name, due_status, etag) from clio_tasks"
	o.want("task", matter+"|Follow up|Called 12/1|2026-12-23|f|pending|High|5|Jordan Lee|due_today|v1", row)
	// The date and the matter can be taken away again in Clio.
	if again := o.task(core.Task{ProviderID: "9201", Name: "Done", Complete: true, ProviderStatus: "complete", Priority: "Low", ETag: "v2"}, core.Completed); again != id {
		t.Error("the same task has two rows")
	}
	o.want("task after a change", "Done||-|t|complete|Low|||completed|v2", row)
	// A matter that Clio does not let us see, and another firm's matter with that number, are none.
	other := o.d.Firm(t, "Other")
	o.exec("insert into matters (firm_id, provider_matter_id) values ($1, '9999')", other)
	task.MatterProviderID = "9999"
	o.task(task, core.DueToday)
	o.want("a task with a matter we do not hold", "null", "select matter_id from clio_tasks")
}

// What the reply feature compares an email with.
func TestKnownMatters(t *testing.T) {
	o := newOffice(t)
	if got := o.known(); len(got) != 0 {
		t.Errorf("a new firm knows %+v", got)
	}
	rivera := o.matter(core.Matter{ProviderID: "9101", DisplayNumber: "00012-Rivera", Description: "Rivera purchase", Status: "Open",
		CustomFields: []core.CustomField{{FieldID: "2", Name: "TITLE COMPANY", Value: "Example Title"}, {FieldID: "1", Name: "DEAD", Value: "No"}}})
	o.matter(core.Matter{ProviderID: "9102", DisplayNumber: "00013-Osei", Status: "Closed"})
	o.in(func(ctx context.Context, tx pgx.Tx) error {
		return store.SaveContacts(ctx, tx, rivera, []core.Contact{{ProviderID: "7", Name: "Dana", Role: "Seller Attorney", Email: "dana@pike-law.example", IsClient: true, Phone: "555"}})
	})
	open := o.task(core.Task{ProviderID: "9201", MatterProviderID: "9101", Name: "Follow up", Description: "INTERNAL: do not tell them"}, core.Upcoming)
	unclear := o.task(core.Task{ProviderID: "9202", MatterProviderID: "9101", Name: "No date"}, core.NeedsReview)
	o.task(core.Task{ProviderID: "9203", MatterProviderID: "9101", Name: "Done"}, core.Completed)
	o.task(core.Task{ProviderID: "9204", MatterProviderID: "9101", Name: "Gone"}, core.Inactive)
	o.task(core.Task{ProviderID: "9205", Name: "Without a matter"}, core.DueToday)
	other := o.d.Firm(t, "Other")
	o.exec("insert into matters (firm_id, provider_matter_id, display_reference) values ($1, '9103', 'Theirs')", other)

	got := o.known()
	if len(got) != 2 || got[0].ID != rivera || got[0].Matter.DisplayNumber != "00012-Rivera" || got[1].Matter.DisplayNumber != "00013-Osei" || !got[1].Matter.IsClosed() {
		t.Fatalf("got %+v, want the firm's two matters, the closed one too", got)
	}
	m := got[0]
	if v, _ := m.Matter.Field("title company"); v != "Example Title" || len(m.Matter.CustomFields) != 2 {
		t.Errorf("fields %+v", m.Matter.CustomFields)
	}
	if len(m.Contacts) != 1 || m.Contacts[0] != (core.Contact{ProviderID: "7", Name: "Dana", Role: "Seller Attorney", Email: "dana@pike-law.example", IsClient: true, Phone: "555"}) {
		t.Errorf("contacts %+v", m.Contacts)
	}
	if len(m.Tasks) != 2 || m.Tasks[0].Name != "Follow up" || m.TaskIDs["9201"] != open || m.TaskIDs["9202"] != unclear || len(m.TaskIDs) != 2 || len(got[1].Tasks) != 0 {
		t.Errorf("tasks %+v, ids %v; want the two that are open", m.Tasks, m.TaskIDs)
	}
	// Staff keep internal notes in a task's description. Nothing here may carry them on.
	if encoded, _ := json.Marshal(got); strings.Contains(string(encoded), "INTERNAL") {
		t.Error("a task's description is among the matters an email is compared with")
	}
}

// The firm's own addresses: its mailboxes and its people, whoever has left included (DECISIONS 4.3).
func TestFirmAddresses(t *testing.T) {
	o := newOffice(t)
	o.d.User(t, o.firm, "Alex@Firm.example", "administrator")
	o.d.User(t, o.firm, "gone@firm.example", "none")
	o.d.User(t, o.firm, "closings@firm.example", "staff") // a person who signs in with the mailbox itself
	o.d.User(t, o.d.Firm(t, "Other"), "someone@other.example", "staff")
	o.exec(`insert into integrations (firm_id, provider, name, account_reference) values ($1, 'gmail', 'a', 'Closings@Firm.example'),
		($1, 'gmail', 'b', null), ($1, 'gmail', 'c', ''), ($1, 'clio', 'Clio', 'Firm account')`, o.firm)
	o.in(func(ctx context.Context, tx pgx.Tx) error {
		got, err := store.FirmAddresses(ctx, tx)
		if want := []string{"alex@firm.example", "closings@firm.example", "gone@firm.example"}; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
		return err
	})
}

// ---- Which matter an email belongs to ----

func (o *office) mailbox(isDefault bool) string {
	o.Helper()
	return o.insert("insert into integrations (firm_id, provider, name, is_default) values ($1, 'gmail', 'm', $2) returning id::text", o.firm, isDefault)
}

func (o *office) insert(statement string, args ...any) (id string) {
	o.Helper()
	if err := o.d.Owner.QueryRow(context.Background(), statement, args...).Scan(&id); err != nil {
		o.Fatal(err)
	}
	return id
}

func (o *office) email(mailbox, thread, message string) string {
	o.Helper()
	return o.insert(`insert into email_messages (firm_id, integration_id, provider_thread_id, provider_message_id, received_at) values ($1, $2, $3, $4, now()) returning id::text`,
		o.firm, mailbox, thread, message)
}

func (o *office) match(m store.EmailMatch) (added bool) {
	o.Helper()
	o.in(func(ctx context.Context, tx pgx.Tx) (err error) {
		added, err = store.SaveEmailMatch(ctx, tx, m)
		return err
	})
	return added
}

// A person's choice stands beside the rules' own, is found again, and counts for the rest of the
// conversation from then on.
func TestTheMatterOfAConversation(t *testing.T) {
	o := newOffice(t)
	mailbox, second := o.mailbox(true), o.mailbox(false)
	rivera, osei := o.matter(core.Matter{ProviderID: "9101"}), o.matter(core.Matter{ProviderID: "9102"})
	task := o.task(core.Task{ProviderID: "9201", MatterProviderID: "9102", Name: "Follow up"}, core.DueToday)
	email := o.email(mailbox, "t1", "m1")
	o.email(second, "t1", "m1") // another mailbox has conversation ids of its own
	thread := func(mailbox, id string) (matter string) {
		t.Helper()
		o.in(func(ctx context.Context, tx pgx.Tx) (err error) {
			matter, err = store.ThreadMatter(ctx, tx, mailbox, id)
			return err
		})
		return matter
	}
	chosen := func() (m store.EmailMatch, found bool) {
		t.Helper()
		o.in(func(ctx context.Context, tx pgx.Tx) (err error) {
			m, found, err = store.ChosenMatch(ctx, tx, email)
			return err
		})
		return m, found
	}
	if got := thread(mailbox, "t1"); got != "" {
		t.Errorf("a conversation nobody matched belongs to %q", got)
	}

	rules := store.EmailMatch{EmailMessageID: email, MatterID: rivera, Method: "sender", Confidence: 0.85, Settled: store.MatchAccepted}
	if !o.match(rules) || o.match(rules) {
		t.Error("the same match must be added once")
	}
	if _, found := chosen(); found || thread(mailbox, "t1") != "9101" || thread(second, "t1") != "" || thread(mailbox, "t2") != "" {
		t.Error("only this conversation in this mailbox belongs to the first matter, and no person chose it")
	}
	person := store.EmailMatch{EmailMessageID: email, MatterID: osei, TaskID: task, Method: "person", Confidence: 1, Evidence: []string{"Chosen by Alex"}, Settled: store.MatchChosen}
	if !o.match(person) {
		t.Error("a person's choice was not added")
	}
	got, found := chosen()
	if !found || fmt.Sprint(got) != fmt.Sprint(person) {
		t.Errorf("the choice reads back as %+v, %t", got, found)
	}
	if got := thread(mailbox, "t1"); got != "9102" {
		t.Errorf("after a person's choice the conversation belongs to %q, want 9102", got)
	}
}

// DECISIONS 3.3: the conversation of a follow-up counts as the matter's under conditions.
func TestTheFollowUpOfAConversation(t *testing.T) {
	type group struct {
		matter, thread string
		tied           bool
	}
	for _, c := range []struct {
		name   string
		groups []group
		want   string
	}{
		{"one follow-up whose words name the matter", []group{{"9101", "t1", true}}, "9101"},
		{"the firm's words name nothing", []group{{"9101", "t1", false}}, ""},
		{"two follow-ups on one matter, one of them named", []group{{"9101", "t1", true}, {"9101", "t1", false}}, "9101"},
		{"two follow-ups on two matters", []group{{"9101", "t1", true}, {"9102", "t1", true}}, ""},
		{"another conversation", []group{{"9101", "t2", true}}, ""},
		{"no follow-up", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := newOffice(t)
			reminders, other := o.mailbox(true), o.mailbox(false)
			for i, g := range c.groups {
				o.exec(`insert into daily_runs (firm_id, run_date) values ($1, '2026-12-23') on conflict do nothing`, o.firm)
				o.exec(`insert into follow_up_groups (firm_id, daily_run_id, position, provider_matter_id, person, person_key, provider_task_ids, provider_thread_id, thread_tied, integration_id)
					select $1, id, $2::int, $3, '{}', $2::text, '{}', $4, $5, $6 from daily_runs`, o.firm, i, g.matter, g.thread, g.tied, reminders)
			}
			for mailbox, want := range map[string]string{reminders: c.want, other: ""} { // a follow-up has its conversation in its own mailbox
				o.in(func(ctx context.Context, tx pgx.Tx) error {
					got, err := store.FollowUpMatter(ctx, tx, mailbox, "t1")
					if got != want {
						t.Errorf("got %q, want %q (the mailbox of the follow-up: %t)", got, want, mailbox == reminders)
					}
					return err
				})
			}
		})
	}
}

// ---- The review queue ----

func (o *office) review(item store.ReviewItem) (id string, added bool) {
	o.Helper()
	o.in(func(ctx context.Context, tx pgx.Tx) (err error) {
		id, added, err = store.AddReviewItem(ctx, tx, item)
		return err
	})
	return id, added
}

func TestAReviewItemHoldsWhatAPersonNeeds(t *testing.T) {
	o := newOffice(t)
	mailbox, matter := o.mailbox(true), o.matter(core.Matter{ProviderID: "9101"})
	task, email := o.task(core.Task{ProviderID: "9201", Name: "Follow up"}, core.Overdue), o.email(mailbox, "t1", "m1")
	confidence := 0.65
	id, added := o.review(store.ReviewItem{Kind: "draft_check", Title: "Check a reminder", Reason: "The AI was not sure.", DedupeKey: "k", MatterID: matter, TaskID: task,
		EmailMessageID: email, IntegrationID: mailbox, ProviderThreadID: "t1", Person: "Dana Pike", DueStatus: core.Overdue, GmailLabel: core.LabelTaskDraft,
		Confidence: &confidence, InstructionVersion: 4, Model: "stand-in", Payload: core.ReviewPayload{MatterLabel: "9101 · Rivera", Draft: "Dear Counsel,"}})
	if !added || !strings.HasPrefix(id, "R-") {
		t.Fatalf("got %q, %t", id, added)
	}
	o.want("item", strings.Join([]string{id, "draft_check", "pending", "Check a reminder", "The AI was not sure.", matter, task, email, mailbox, "t1", "Dana Pike",
		"overdue", "Task Draft (Clio)", "0.650", "4", "stand-in", "9101 · Rivera", "Dear Counsel,"}, "|"),
		`select concat_ws('|', 'R-' || number, kind, status, title, reason, matter_id, clio_task_id, email_message_id, integration_id, provider_thread_id, person,
			due_status, gmail_label, confidence, instruction_version, model_identifier, payload ->> 'matterLabel', payload ->> 'draft') from review_items`)
	o.want("audit record", "system|review.queued|review_item|"+id+"|Check a reminder|draft_check",
		"select concat_ws('|', actor_type, event_type, resource_type, resource_id, summary, metadata_redacted ->> 'kind') from audit_events")

	// With no AI involved there is no confidence, no model and no version, rather than a zero.
	bare, _ := o.review(store.ReviewItem{Kind: "manual", Title: "Look", Reason: "Unclear."})
	o.want("what is not known", "true", `select confidence is null and instruction_version is null and model_identifier is null and matter_id is null and due_status is null
		and gmail_label is null and person is null and dedupe_key is null from review_items where 'R-' || number = $1`, bare)
}

// AGENTS rule 18: the same problem found again does not queue a second item while the first waits.
func TestTheSameProblemWaitsOnce(t *testing.T) {
	o := newOffice(t)
	item := store.ReviewItem{Kind: "manual", Title: "No conversation found", Reason: "None fits.", DedupeKey: "no_thread:9101"}
	first, added := o.review(item)
	if !added {
		t.Fatal("nothing was added")
	}
	item.Title = "Found again"
	if again, added := o.review(item); added || again != first {
		t.Errorf("found again: %q, %t; want %q and nothing added", again, added, first)
	}
	o.want("titles and audit records", "No conversation found 1", "select (select string_agg(title, ',') from review_items) || ' ' || (select count(*) from audit_events)")

	// Another problem, a problem with no key, and the same one at another firm all count.
	other := item
	other.DedupeKey = "no_thread:9102"
	if _, added := o.review(other); !added {
		t.Error("another problem was dropped")
	}
	other.DedupeKey = ""
	for range 2 {
		if _, added := o.review(other); !added {
			t.Error("an item without a key was dropped")
		}
	}
	neighbour := &office{t, o.d, o.d.Firm(t, "Other")}
	if _, added := neighbour.review(item); !added {
		t.Error("another firm's waiting item held this firm's back")
	}

	// Once a person has dealt with it, the problem can come back.
	for _, status := range []string{"approved", "rejected", "matched", "reviewed", "superseded"} {
		o.exec("update review_items set status = $2 where firm_id = $1 and dedupe_key = 'no_thread:9101' and status = 'pending'", o.firm, status)
		if next, added := o.review(item); !added || next == first {
			t.Errorf("after it was %s: %q, %t; want a new item", status, next, added)
		}
	}
}

// Two jobs can find the same problem at the same moment.
func TestManyJobsFindTheSameProblem(t *testing.T) {
	o := newOffice(t)
	var group sync.WaitGroup
	var mu sync.Mutex
	ids, news := map[string]bool{}, 0
	for range 10 {
		group.Go(func() {
			id, added := "", false
			err := db.WithFirm(context.Background(), o.d.App, o.firm, func(tx pgx.Tx) (err error) {
				id, added, err = store.AddReviewItem(context.Background(), tx, store.ReviewItem{Kind: "manual", Title: "Look", Reason: "Unclear.", DedupeKey: "k"})
				return err
			})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
			}
			if ids[id] = true; added {
				news++
			}
		})
	}
	group.Wait()
	if len(ids) != 1 || news != 1 {
		t.Errorf("%d items, %d said to be new; want one", len(ids), news)
	}
	o.want("items and audit records", "1 1", "select (select count(*) from review_items) || ' ' || (select count(*) from audit_events)")
}

func TestAnItemThatSaysNothingIsRefused(t *testing.T) {
	o := newOffice(t)
	for name, item := range map[string]store.ReviewItem{
		"no kind":         {Title: "t", Reason: "r"},
		"no title":        {Kind: "manual", Reason: "r"},
		"no reason":       {Kind: "manual", Title: "t"},
		"an unknown kind": {Kind: "other", Title: "t", Reason: "r"},
	} {
		err := db.WithFirm(context.Background(), o.d.App, o.firm, func(tx pgx.Tx) error {
			_, _, err := store.AddReviewItem(context.Background(), tx, item)
			return err
		})
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	o.want("items and audit records", "0 0", "select (select count(*) from review_items) || ' ' || (select count(*) from audit_events)")
}

// ---- Custom reminders and the lists of contacts ----

// Only a custom reminder whose day has come is used up, only for the tasks that were reminded, and
// only once: one that staff moved to a later day meanwhile, one that was written before, another
// task's and another firm's stay as they are.
func TestAWrittenReminderUsesUpItsOwnTasksOnly(t *testing.T) {
	o := newOffice(t)
	neighbour := &office{t, o.d, o.d.Firm(t, "Other")}
	add := func(o *office, by, task, on string, written any) {
		o.exec("insert into task_reminders (firm_id, provider_task_id, remind_on, set_by, written_on) values ($1, $2, $3, $4, $5)", o.firm, task, on, by, written)
	}
	sam, kim := o.d.User(t, o.firm, "sam.lee@firm.example", "staff"), o.d.User(t, neighbour.firm, "kim.park@second.example", "staff")
	add(o, sam, "due", "2026-12-23", nil)
	add(o, sam, "overdue", "2026-12-21", nil)
	add(o, sam, "moved", "2026-12-28", nil)
	add(o, sam, "written", "2026-12-18", "2026-12-18")
	add(o, sam, "not asked", "2026-12-23", nil)
	add(neighbour, kim, "due", "2026-12-23", nil)
	o.in(func(ctx context.Context, tx pgx.Tx) error {
		return store.TaskReminderWritten(ctx, tx, []string{"due", "overdue", "moved", "written"}, core.MustDate("2026-12-23"))
	})
	const state = "select string_agg(provider_task_id || ' ' || coalesce(written_on::text, 'open'), ', ' order by provider_task_id) from task_reminders where firm_id = $1"
	o.want("ours", "due 2026-12-23, moved open, not asked open, overdue 2026-12-23, written 2026-12-18", state, o.firm)
	o.want("the other firm's", "due open", state, neighbour.firm)
	// What the monitor then reads: the name of who set it, or their address, and the firm's own rows.
	o.exec("update users set name = 'Sam Lee' where id = $1", sam)
	o.in(func(ctx context.Context, tx pgx.Tx) error {
		got, err := store.TaskReminders(ctx, tx, []string{"due", "moved", "unknown"})
		today := core.MustDate("2026-12-23")
		if len(got) != 2 || got["due"].SetBy != "Sam Lee" || !got["due"].DueToday(today) || got["due"].Waits(today) || got["due"].DueToday(today.AddDays(1)) ||
			!got["moved"].Waits(today) || got["moved"].DueToday(today) {
			t.Errorf("read: %+v", got)
		}
		return err
	})
}

// Two firms can have the same client, under the same id of Clio. What Clio says at one firm changes
// the lists of that firm alone, also when it says that nobody is a client any more.
func TestTheListsOfContactsAreAFirmsOwn(t *testing.T) {
	o := newOffice(t)
	neighbour := &office{t, o.d, o.d.Firm(t, "Other")}
	for _, firm := range []string{o.firm, neighbour.firm} {
		o.exec(`insert into watched_contacts (firm_id, kind, name, email, provider_contact_id, automatic) values
			($1, 'priority', 'Rosa Ibarra', 'rosa@ibarra.example', '5', true), ($1, 'vip', 'Northgate Title', 'orders@northgate.example', '8', false),
			($1, 'lead', 'Website form', 'forms@intake.example', '', false)`, firm)
	}
	o.in(func(ctx context.Context, tx pgx.Tx) error {
		gone, added, err := store.FollowPicked(ctx, tx, []string{"8"}, nil)
		if err == nil && (gone != 1 || added != 0) {
			t.Errorf("the contact that left: %d gone, %d added", gone, added)
		}
		if err != nil {
			return err
		}
		gone, added, err = store.FollowClients(ctx, tx, nil)
		if gone != 1 || added != 0 {
			t.Errorf("the client who left: %d gone, %d added", gone, added)
		}
		return err
	})
	const list = "select string_agg(kind || ' ' || email, ', ' order by kind) from watched_contacts where firm_id = $1"
	o.want("ours", "lead forms@intake.example", list, o.firm)
	o.want("the other firm's", "lead forms@intake.example, priority rosa@ibarra.example, vip orders@northgate.example", list, neighbour.firm)
}
