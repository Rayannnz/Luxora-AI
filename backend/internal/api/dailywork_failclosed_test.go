package api

import (
	"encoding/json"
	"strings"
	"testing"

	"luxora/backend/internal/core"
	"luxora/backend/internal/testkit"
)

// The screens of the firm's daily work (PRD 2.0) fail closed like the older ones: whichever
// statement the database refuses, the person gets the 500 that tells nothing about the inside,
// nothing is half saved, and the same request is answered once the database is whole again.

func TestTheEmailScreensThatCannotBeReadAreErrors(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	mailboxes := denied("select", "integrations", "last_successful_sync_at") // the mailboxes an answer is about
	emails := denied("select", "email_threads", "subject")
	for _, c := range []struct {
		path   string
		faults []fault
	}{
		// A dashboard that cannot be read is never an empty dashboard.
		{"/v1/email-alerts", []fault{noLimits, mailboxes, missing("integrations", "last_successful_sync_at"), emails, missing("email_threads", "waiting"),
			denied("select", "email_threads", "unread")}}, // the totals
		{"/v1/email-replies", []fault{noLimits, mailboxes, emails, missing("email_threads", "replied_by")}},
		{"/v1/email-alerts/" + s.emailThread + "/preview", []fault{noLimits, denied("select", "email_threads", "incoming_message_id")}},
		{"/v1/contacts?kind=vip", []fault{denied("select", "watched_contacts", ""), missing("watched_contacts", "kind"),
			missing("watched_contacts", "provider_contact_id")}}, // the count is read, and the list is not
		// What a list holds already is left out of what Clio offers: that must be known.
		{"/v1/clio-contacts?kind=vip", []fault{denied("select", "watched_contacts", ""), missing("watched_contacts", "provider_contact_id")}},
	} {
		t.Run(c.path, func(t *testing.T) { s.failsClosed(t, 200, testkit.StaffEmail, "GET", c.path, nil, c.faults...) })
	}
}

func TestAListOfContactsIsChangedWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	record := denied("insert", "audit_events", "")
	const path = "/v1/contacts"
	s.failsClosed(t, 204, testkit.StaffEmail, "POST", path, map[string]string{"kind": "lead", "name": "Avery Stone", "email": "avery@stone-title.example"},
		denied("insert", "watched_contacts", ""), record)
	id := s.one(t, "select id::text from watched_contacts where email = 'avery@stone-title.example'")
	s.failsClosed(t, 204, testkit.StaffEmail, "PUT", path+"/"+id, map[string]string{"name": "Avery Stone-Hale", "email": "avery@stone-title.example"},
		denied("select", "watched_contacts", "kind"), denied("update", "watched_contacts", "name"), record)
	// Whether it follows Clio must be known before it goes.
	s.failsClosed(t, 204, testkit.StaffEmail, "DELETE", path+"/"+id, nil, denied("select", "watched_contacts", "automatic"), denied("delete", "watched_contacts", ""), record)
	if got := s.one(t, "select count(*)::text from watched_contacts where email = 'avery@stone-title.example'"); got != "0" {
		t.Errorf("%s contacts are left after the delete that was accepted", got)
	}

	// A contact of Clio, with its two addresses: both are on the list, or neither is.
	inClio := s.Clio.AddContact(core.Contact{Name: "Rosa Ibarra", Email: "rosa@ibarra.example"})
	s.Clio.SetMoreEmails(inClio, "rosa.ibarra@work.example")
	rows := func() string {
		return s.one(t, "select count(*)::text from watched_contacts where provider_contact_id = $1", inClio)
	}
	s.failsClosed(t, 204, testkit.StaffEmail, "POST", path, map[string]string{"kind": "vip", "clioContactId": inClio},
		denied("insert", "watched_contacts", ""), record)
	if got := rows(); got != "2" {
		t.Fatalf("%s addresses of the contact are on the list, want 2", got)
	}
	one := s.one(t, "select id::text from watched_contacts where email = 'rosa.ibarra@work.example'")
	s.failsClosed(t, 204, testkit.StaffEmail, "DELETE", path+"/"+one, nil, denied("delete", "watched_contacts", ""), record)
	if got := rows(); got != "0" {
		t.Errorf("%s addresses are left after the contact was removed", got)
	}
	// One line for each change that happened, and none for one that was refused.
	if got := s.one(t, "select string_agg(event_type, ' ' order by created_at, id) from audit_events where event_type like 'contact.%'"); got != "contact.added contact.changed contact.removed contact.added contact.removed" {
		t.Errorf("the audit log has: %s", got)
	}
}

func TestABankFileIsSavedWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	const path = "/v1/bank-files"
	record := denied("insert", "audit_events", "")
	s.failsClosed(t, 204, testkit.StaffEmail, "POST", path, newBankFile(nil), denied("insert", "bank_files", ""), record)
	s.failsClosed(t, 200, testkit.StaffEmail, "GET", path, nil, denied("select", "bank_files", "remarks"), missing("bank_files", "lender"))
	files := s.bankFiles(t, testkit.StaffEmail)
	if len(files) != 1 {
		t.Fatalf("%d files after one accepted request", len(files))
	}
	file := path + "/" + files[0].ID
	edit := newBankFile(map[string]any{"status": "Hold", "remarks": "Waiting for the payoff letter", "version": 1})
	// "for update" needs the right to change some column: with all but the version it passes, and
	// the change itself is refused.
	s.failsClosed(t, 204, testkit.StaffEmail, "PUT", file, edit,
		denied("select", "bank_files", "remarks"), denied("update", "bank_files", "version"), record)
	if got := s.bankFiles(t, testkit.StaffEmail)[0]; got.Status != "Hold" || got.Version != 2 {
		t.Errorf("after the change that was accepted: status %s, version %d", got.Status, got.Version)
	}

	// A save that changes nothing is accepted and leaves no line in the audit log: there is
	// nothing to say. The file counts as saved again, so someone who still holds the earlier
	// version is told that it changed.
	lines := s.one(t, "select count(*)::text from audit_events where event_type like 'bank_file.%'")
	edit["version"] = 2
	s.want(t, 204, "", testkit.StaffEmail, "PUT", file, edit)
	if got := s.one(t, "select count(*)::text from audit_events where event_type like 'bank_file.%'"); got != lines {
		t.Errorf("a save without a change wrote a line: %s lines, %s before", got, lines)
	}
	if got := s.bankFiles(t, testkit.StaffEmail)[0]; got.Status != "Hold" || got.Version != 3 {
		t.Errorf("after a save without a change: status %s, version %d", got.Status, got.Version)
	}
	s.want(t, 409, `"changed"`, testkit.StaffEmail, "PUT", file, edit)
}

func TestTheClioScreensThatCannotBeReadAreErrors(t *testing.T) {
	s := newSite(t)
	matter := s.Clio.AddMatter(core.Matter{DisplayNumber: "1", Description: "Harlow purchase"})
	s.Clio.SetClient(matter, core.Contact{Name: "Morgan Harlow", Email: "morgan@harlow.example"})
	late := s.Clio.AddTask(core.Task{Name: "late", MatterProviderID: matter, DueDate: day("2026-12-22")})
	alone := s.Clio.AddTask(core.Task{Name: "no matter", DueDate: day("2026-12-22")})
	check, err := json.Marshal(core.DailyReport{Date: core.MustDate("2026-12-23"), Exceptions: []core.ReportException{
		{Kind: "excluded_matter", Matter: "1 · Harlow purchase", Task: "late", Detail: "Skipped: the matter is closed.", MailboxID: s.MailboxID},
		// A task without a matter is named by its name alone, and no line of the check can be its.
		{Kind: "excluded_matter", Matter: "", Task: "no matter", Detail: "Skipped: private words.", MailboxID: s.MailboxID}}})
	if err != nil {
		t.Fatal(err)
	}
	s.exec(t, "insert into daily_runs (firm_id, run_date, collected) values ($1, '2026-12-23', $2)", s.FirmID, check)
	s.exec(t, `insert into follow_up_groups (firm_id, daily_run_id, position, provider_matter_id, person_key, person, provider_task_ids, status)
		select firm_id, id, 0, $2, 'a', '{}', $3, 'waiting' from daily_runs where firm_id = $1`, s.FirmID, matter, []string{late})

	notes := denied("select", "follow_up_groups", "outcome")
	lastCheck := denied("select", "daily_runs", "collected")
	for _, c := range []struct {
		path   string
		faults []fault
	}{
		// What Lexora did stands beside Clio's tasks. When it cannot be read, the list is an
		// error: a list without the notes would say that Lexora did nothing.
		{"/v1/tasks", []fault{noSettings, noLimits, notes, missing("follow_up_groups", "outcome"), lastCheck}},
		{"/v1/tasks?view=overdue", []fault{noSettings, notes}},
		{"/v1/matters/" + matter, []fault{noSettings, noLimits, notes, lastCheck}},
	} {
		t.Run(c.path, func(t *testing.T) { s.failsClosed(t, 200, testkit.StaffEmail, "GET", c.path, nil, c.faults...) })
	}
	got := map[string]*lexoraNote{}
	for _, task := range read[tasksAnswer](t, s, testkit.StaffEmail, "/v1/tasks").Tasks {
		got[task.ID] = task.Lexora
	}
	if n := got[late]; n == nil || n.Text != "Skipped: the matter is closed." {
		t.Errorf("the task the check left out: %+v", n)
	}
	if got[alone] != nil {
		t.Errorf("a task without a matter got another task's note: %+v", got[alone])
	}

	// One matter's page asks Clio three times. Whichever answer is missing, the page says that
	// Clio could not be read: never a matter without its people or its tasks.
	for _, kind := range []string{"contacts", "tasks"} {
		s.Clio.Forbid(kind)
		s.want(t, 503, `"clio_unavailable"`, testkit.StaffEmail, "GET", "/v1/matters/"+matter, nil)
	}
	s.Clio.Forbid()
	s.want(t, 200, `"Morgan Harlow"`, testkit.StaffEmail, "GET", "/v1/matters/"+matter, nil)

	// A record of our own that cannot be understood is an error too, and its words stay out of
	// the log and out of the answer.
	logged := len(s.log.String())
	s.exec(t, `update follow_up_groups set outcome = '"private words"'`)
	answer := s.want(t, 500, `"internal"`, testkit.StaffEmail, "GET", "/v1/tasks", nil)
	s.exec(t, "update follow_up_groups set outcome = null")
	s.exec(t, `update daily_runs set collected = '"private words"'`)
	answer += s.want(t, 500, `"internal"`, testkit.StaffEmail, "GET", "/v1/tasks", nil)
	log := s.log.String()[logged:]
	for _, said := range []string{"the record of a follow-up cannot be read", "the last check of the tasks cannot be read"} {
		if !strings.Contains(log, said) {
			t.Errorf("the log does not say %q: %s", said, log)
		}
	}
	if strings.Contains(log+answer, "private words") {
		t.Errorf("the saved words left the database: %s %s", log, answer)
	}
	s.exec(t, "update daily_runs set collected = $1", check)

	// "Overdue" is the firm's day. A firm whose timezone cannot be understood has no day, and
	// the view is an error and not a guess.
	s.exec(t, "update firms set timezone = 'Mars/Olympus' where id = $1", s.FirmID)
	for _, path := range []string{"/v1/tasks?view=overdue", "/v1/tasks", "/v1/matters/" + matter} {
		s.want(t, 500, `"internal"`, testkit.StaffEmail, "GET", path, nil)
	}
	s.exec(t, "update firms set timezone = 'America/New_York' where id = $1", s.FirmID)
	s.want(t, 200, `"late"`, testkit.StaffEmail, "GET", "/v1/tasks?view=overdue", nil)
}
