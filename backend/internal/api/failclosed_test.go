package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/auth/authfake"
	"luxora/backend/internal/testkit"
)

// Fail closed, at every step: whichever statement of a request the database refuses, the person
// gets the 500 that says nothing about the inside, what the request already changed is undone,
// and nothing happened in Gmail, in Clio or at the AI provider.

// fault is one thing the database refuses, until it is repaired.
type fault struct {
	name          string
	cause, repair string // SQL, run as the owner
	logged        string // what the log then says, so that no other failure passes for this one
}

const riverTable = "river.river_job"

func bare(table string) string { return table[strings.LastIndex(table, ".")+1:] }

// denied takes a right on a table from the program's role: on one column, or on all of them when
// column is "". The query is understood and then refused.
func denied(right, table, column string) fault {
	f := fault{
		name:   strings.TrimSpace(right + " " + table + " " + column),
		cause:  fmt.Sprintf("revoke %s on %s from luxora_app;", right, table),
		repair: fmt.Sprintf("revoke %[1]s on %[2]s from luxora_app; grant %[1]s on %[2]s to luxora_app", right, table),
		logged: "permission denied for table " + bare(table),
	}
	if column != "" {
		f.cause += fmt.Sprintf(` do $$ begin execute (select format('grant %s (%%s) on %s to luxora_app', string_agg(quote_ident(attname), ', '))
			from pg_attribute where attrelid = '%s'::regclass and attnum > 0 and not attisdropped and attname <> '%s'); end $$`, right, table, table, column)
	}
	return f
}

// missing takes a column away, as a migration that did not run would: the query is not understood.
func missing(table, column string) fault {
	return fault{
		name:   "no column " + table + "." + column,
		cause:  fmt.Sprintf("alter table %s rename column %s to gone_%s", table, column, column),
		repair: fmt.Sprintf("alter table %s rename column gone_%s to %s", table, column, column),
		logged: "does not exist",
	}
}

func deniedFunction(signature string) fault {
	name, _, _ := strings.Cut(signature, "(")
	return fault{name: "execute " + name, cause: "revoke execute on function " + signature + " from luxora_app",
		repair: "grant execute on function " + signature + " to luxora_app", logged: "permission denied for function " + name}
}

// The faults of the statements that nearly every action begins with.
var (
	noLock     = denied("update", "firms", "")                 // lockFirm
	noSettings = denied("select", "firms", "attorney_roles")   // db.LoadFirm
	noLimits   = denied("select", "users", "all_mailboxes")    // which mailboxes a staff member sees
	noMatters  = denied("select", "matters", "description")    // store.KnownMatters
	noThreads  = denied("select", "matter_threads", "subject") // store.MatterThreads
	noLookSoon = denied("update", "daily_runs", "checked_at")
	noSenders  = denied("select", "action_executions", "provider_response_reference") // store.LoadSenders
	noNewJob   = denied("insert", riverTable, "")
)

func (s *site) broken(t *testing.T, f fault, during func()) {
	t.Helper()
	s.exec(t, f.cause)
	defer s.exec(t, f.repair)
	during()
}

// everything is the state of the whole database, and of what the stand-ins were asked to do.
func (s *site) everything(t *testing.T) string {
	t.Helper()
	var parts []string
	for _, table := range append(s.firmTables(t), "firms", riverTable) {
		parts = append(parts, fmt.Sprintf("(select '%s ' || coalesce(md5(string_agg(x::text, '' order by x::text)), '-') from %s x)", table, table))
	}
	return s.one(t, "select concat_ws(E'\\n', "+strings.Join(parts, ", ")+")") +
		fmt.Sprintf("\nlabels %v, drafts %+v, sent %d, tasks %d, AI %d", s.Mailbox.Labels(), s.Mailbox.Drafts(), len(s.Mailbox.Sent()), len(s.Clio.CreatedTasks()), len(s.AI.Requests()))
}

// failsClosed sends one request once for each fault, and then once with nothing broken: it is
// answered with the status in then, so it was the fault and not the request that was refused.
func (s *site) failsClosed(t *testing.T, then int, email, method, path string, body any, faults ...fault) {
	t.Helper()
	for _, f := range faults {
		s.undone(t, f, method+" "+path, func(status int, part string) string { return s.want(t, status, part, email, method, path, body) })
	}
	s.want(t, then, "", email, method, path, body)
}

// undone breaks one thing, sends one request with ask, and checks the 500, the log, and that
// nothing changed.
func (s *site) undone(t *testing.T, f fault, request string, ask func(status int, part string) string) {
	t.Helper()
	before, logged := s.everything(t), len(s.log.String())
	s.broken(t, f, func() {
		answer := ask(500, `"code":"internal","message":"Something went wrong. Try again in a moment."`)
		if strings.Contains(answer, "permission") || strings.Contains(answer, "column") {
			t.Errorf("%s: the answer tells about the inside: %s", f.name, answer)
		}
	})
	if log := s.log.String()[logged:]; !strings.Contains(log, "request failed") || !strings.Contains(log, f.logged) {
		t.Errorf("%s with %q: the log does not name the failure: %s", request, f.name, log)
	}
	if after := s.everything(t); after != before {
		t.Errorf("%s with %q changed something:\n%s\n\n%s", request, f.name, before, after)
	}
}

func TestAScreenThatCannotBeReadIsAnError(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.failJob(t, s.FirmID)
	for _, c := range []struct {
		email, path string
		faults      []fault
	}{
		{testkit.StaffEmail, "/v1/me", []fault{deniedFunction("auth_find_user(text)"), noLimits, denied("select", "firms", "name")}},
		{testkit.StaffEmail, "/v1/mailboxes", []fault{noLimits, missing("integrations", "account_reference"), denied("select", "integrations", "account_reference")}},
		{testkit.StaffEmail, "/v1/daily-report", []fault{noLimits, denied("select", "daily_runs", "report")}},
		{testkit.StaffEmail, "/v1/review-items", []fault{noLimits, missing("review_items", "person"), denied("select", "review_items", "person")}},
		{testkit.StaffEmail, "/v1/review-items/" + s.change, []fault{noLimits, missing("review_items", "person"), noSettings,
			denied("select", "integrations", "account_reference"), noSenders}},
		{testkit.StaffEmail, "/v1/conversations", []fault{noLimits, noSettings, noMatters, noThreads,
			missing("matter_conversations", "conversations_at_decision"), denied("select", "matter_conversations", "conversations_at_decision")}},
		{testkit.StaffEmail, "/v1/conversations/" + s.matterID, []fault{noLimits, noMatters, denied("select", "integrations", "account_reference"),
			missing("integrations", "name"), denied("select", "integrations", "name"), missing("users", "created_at"), denied("select", "users", "created_at"),
			denied("select", "matter_conversations", "new_subject"), noSenders}},
		{testkit.AdminEmail, "/v1/connections", []fault{noSettings, missing("integrations", "status_note"), denied("select", "integrations", "status_note"),
			missing("gmail_labels", "found"), denied("select", "gmail_labels", "found")}},
		{testkit.AdminEmail, "/v1/settings", []fault{noSettings, denied("select", "ai_evaluations", ""), missing("instruction_versions", "body"),
			denied("select", "instruction_versions", "body")}},
		{testkit.AdminEmail, "/v1/users", []fault{missing("users", "last_sign_in_at"), denied("select", "users", "last_sign_in_at")}},
		{testkit.AdminEmail, "/v1/audit-events", []fault{missing("audit_events", "summary"), denied("select", "audit_events", "summary")}},
		{testkit.AdminEmail, "/v1/failed-jobs", []fault{missing(riverTable, "finalized_at"), denied("select", riverTable, "finalized_at")}},
	} {
		t.Run(c.path, func(t *testing.T) { s.failsClosed(t, 200, c.email, "GET", c.path, nil, c.faults...) })
	}
}

// A saved report that is no report is an error, never a day on which nothing happened.
func TestADailyReportThatCannotBeUnderstood(t *testing.T) {
	s := newSite(t)
	s.exec(t, `insert into daily_runs (firm_id, run_date, status, report) values ($1, '2026-12-23', 'completed', '{"date":"2026-12-23","errors":"private words"}')`, s.FirmID)
	s.want(t, 500, `"internal"`, testkit.StaffEmail, "GET", "/v1/daily-report", nil)
	if log := s.log.String(); !strings.Contains(log, "a saved daily report cannot be read") || strings.Contains(log, "private words") {
		t.Errorf("log: %s", log)
	}
}

func TestADecisionAboutConversationsIsSavedWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	page := "/v1/conversations/" + s.matterID
	ids := []string{s.one(t, "select id::text from matter_threads where provider_thread_id = $1", s.threadID),
		s.one(t, "select id::text from matter_threads where provider_thread_id = $1", s.second)}
	saved := denied("insert", "matter_conversations", "")
	record := denied("insert", "audit_events", "")

	s.failsClosed(t, 204, testkit.StaffEmail, "POST", page+"/decision", map[string]any{"action": "reviewed"}, noLock, noLimits, noThreads, saved, record)
	s.failsClosed(t, 204, testkit.StaffEmail, "POST", page+"/context", map[string]any{"conversations": ids}, noLock, noLimits, noThreads, saved, noNewJob)
	if n := s.Jobs(t, "conversation_context", "available"); n != 1 {
		t.Errorf("%d context jobs, want the one of the request that was accepted", n)
	}
	s.failsClosed(t, 204, testkit.StaffEmail, "POST", page+"/new-thread", map[string]any{"conversations": ids, "to": []string{dana.Email}, "cc": []string{},
		"subject": "One conversation", "text": "Dear Counsel,", "mailboxId": s.MailboxID},
		noLock, noLimits, noThreads, denied("select", "integrations", "status"), saved, noNewJob, record)
	if n := s.Jobs(t, "conversation_new_thread", "available"); n != 1 {
		t.Errorf("%d jobs for a new conversation, want 1", n)
	}
	// With files: the request and its files are saved together. And the decision that ends it takes them along.
	s.exec(t, "update matter_conversations set status = 'open'")
	form := newForm(t, map[string]any{"conversations": ids, "to": []string{dana.Email}, "subject": "One conversation", "text": "Dear Counsel,", "mailboxId": s.MailboxID},
		attached{"survey.pdf", []byte("The survey")})
	s.failsClosed(t, 204, testkit.StaffEmail, "POST", page+"/new-thread", form, denied("insert", "new_thread_files", ""), noNewJob, record)
	if n := s.one(t, "select count(*)::text from new_thread_files"); n != "1" {
		t.Errorf("%s files wait, want 1", n)
	}
	s.failsClosed(t, 204, testkit.StaffEmail, "POST", page+"/decision", map[string]any{"action": "reopen"}, denied("delete", "new_thread_files", ""), record)
	if n := s.one(t, "select count(*)::text from new_thread_files"); n != "0" {
		t.Errorf("%s files are left of a request that a person ended", n)
	}
	s.failsClosed(t, 204, testkit.StaffEmail, "POST", page+"/decision", map[string]any{"action": "not_related", "conversations": ids[:1]},
		denied("update", "matter_threads", "state"), record)
	if got := s.one(t, "select string_agg(state, ' ' order by state) from matter_threads"); got != "linked not_related" {
		t.Errorf("the conversations are %s", got)
	}
}

func TestSettingsAreSavedWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/instructions", map[string]string{"text": "Be kind."})
	form := func(pattern string, faults ...fault) {
		t.Helper()
		method, path, _ := strings.Cut(pattern, " ")
		s.failsClosed(t, 204, testkit.AdminEmail, method, path, forms[pattern], faults...)
	}
	record := denied("insert", "audit_events", "")
	form("PUT /v1/settings/ai", noLock, noSettings, denied("update", "firms", "ai_model"), record)
	form("PUT /v1/settings/business-hours", denied("update", "firms", "timezone"), denied("update", riverTable, "scheduled_at"), record)
	form("PUT /v1/settings/email-format", denied("update", "firms", "footer"), record)
	form("PUT /v1/settings/clio", noLock, noSettings, denied("update", "firms", "gmail_poll_seconds"), record)
	form("POST /v1/instructions", noLock, denied("insert", "instruction_versions", ""), record)

	// Between the two statements no version is active. A failure there must not leave it so.
	notActive := fault{name: "activating", logged: "refused by the test",
		cause: `create function refuse() returns trigger language plpgsql as $$ begin raise exception 'refused by the test'; end $$;
			create trigger refuse before update on instruction_versions for each row when (new.active) execute function refuse()`,
		repair: "drop trigger refuse on instruction_versions; drop function refuse()"}
	s.failsClosed(t, 204, testkit.AdminEmail, "POST", "/v1/instructions/v2/activate", nil, noLock,
		denied("select", "instruction_versions", "active"), denied("update", "instruction_versions", "active"), notActive, record)
	if got := s.one(t, "select string_agg(version::text, ' ') from instruction_versions where active"); got != "2" {
		t.Errorf("active: %s, want version 2 only", got)
	}
}

func TestAChangeOfAUserIsSavedWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	path := "/v1/users/" + s.StaffID
	s.exec(t, "insert into sessions (firm_id, user_id, token_hash, expires_at) values ($1, $2, 'hash', now() + interval '1 day')", s.FirmID, s.StaffID)
	record := denied("insert", "audit_events", "")

	s.failsClosed(t, 204, testkit.AdminEmail, "PUT", path+"/mailboxes", map[string]any{"all": false, "mailboxes": []string{s.MailboxID}}, noLock,
		denied("select", "users", "name"), missing("integrations", "name"), denied("select", "integrations", "name"), denied("update", "users", "all_mailboxes"),
		denied("delete", "user_mailboxes", ""), denied("insert", "user_mailboxes", ""), record)
	// A role that was changed without ending the sessions would leave the old rights in use.
	s.failsClosed(t, 204, testkit.AdminEmail, "PUT", path+"/role", map[string]string{"role": "administrator"}, noLock,
		denied("select", "users", "name"), denied("update", "users", "role"), denied("delete", "sessions", ""), record)
	if n := s.one(t, "select count(*)::text from sessions where user_id = $1", s.StaffID); n != "0" {
		t.Errorf("%s sessions are left after a change of role", n)
	}
	s.exec(t, "insert into sessions (firm_id, user_id, token_hash, expires_at) values ($1, $2, 'hash', now() + interval '1 day')", s.FirmID, s.StaffID)
	s.failsClosed(t, 204, testkit.AdminEmail, "DELETE", path, nil, noLock,
		denied("select", "users", "name"), denied("update", "users", "removed_at"), denied("delete", "sessions", ""), record)
	if got := s.one(t, "select role || ' ' || (select count(*) from sessions where user_id = $1) from users where id = $1", s.StaffID); got != "none 0" {
		t.Errorf("after the removal: %s", got)
	}
	// The same address again: the new row, and the old one, which counts as the firm's again.
	s.failsClosed(t, 204, testkit.AdminEmail, "POST", "/v1/users", map[string]string{"name": "Sam Lee", "email": testkit.StaffEmail, "role": "staff"},
		denied("insert", "users", ""), denied("update", "users", "removed_at"), record)
	if got := s.one(t, "select concat_ws(' ', count(*), count(*) filter (where role = 'staff'), count(removed_at)) from users where email = $1", testkit.StaffEmail); got != "2 1 0" {
		t.Errorf("after they were added again: %s", got)
	}
}

// A decision that is not recorded was not made: the item still waits, and nothing is carried out.
func TestADecisionInTheQueueIsSavedWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.failsClosed(t, 204, testkit.StaffEmail, "POST", "/v1/review-items/"+s.change+"/decision", map[string]string{"action": "approve"},
		noLimits, denied("select", "review_items", "payload"), denied("insert", "approvals", ""), denied("update", "review_items", "status"),
		denied("insert", "audit_events", ""), noNewJob)
	if got := s.one(t, "select concat_ws(' ', (select status from review_items where 'R-' || number = $1), (select count(*) from approvals), (select count(*) from river.river_job))", s.change); got != "approved 1 1" {
		t.Errorf("after the decision that was accepted: %s", got)
	}
}

// The evaluation is a row and a job. One without the other would say "running" for ever.
func TestAnEvaluationIsStartedWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	s.failsClosed(t, 204, testkit.AdminEmail, "POST", evaluationPath, nil, noLock, noSettings,
		denied("insert", "ai_evaluations", ""), noNewJob, denied("update", "ai_evaluations", "job_id"), denied("insert", "audit_events", ""))
	if runs := s.runs(t, testkit.AdminEmail); len(runs) != 1 || runs[0].Status != "running" {
		t.Errorf("after the start that was accepted: %+v", runs)
	}
}

// Without the settings nobody knows whether the saved key may go to the address in the form. The
// provider is then not asked at all, not even without a key.
func TestAProviderIsNotAskedWhenTheSettingsCannotBeRead(t *testing.T) {
	s := newSite(t)
	home, fake := aProvider(t)
	form := aiBody(map[string]any{"provider": "openai", "endpoint": home, "apiKey": "sk-example"})
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/ai", form)
	form["apiKey"] = ""
	for i, c := range []struct {
		path string
		then int
	}{{checkPath, 204}, {modelsPath, 200}} {
		asked := len(fake.Requests())
		s.undone(t, noSettings, c.path, func(status int, part string) string {
			return s.want(t, status, part, testkit.AdminEmail, "POST", c.path, form)
		})
		if n := len(fake.Requests()); n != asked {
			t.Errorf("%s: the provider was asked %d times (request %d)", c.path, n-asked, i)
		}
		s.want(t, c.then, "", testkit.AdminEmail, "POST", c.path, form)
	}
}

func TestAChangeOfAMailboxIsSavedWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	failed := s.failJob(t, s.FirmID)
	bank := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference)
		values ($1, 'gmail', 'Bank', 'connected', 'bank@firm.example') returning id::text`, s.FirmID)
	path := "/v1/connections/" + bank
	record := denied("insert", "audit_events", "")
	change := func(method, path string, body any, faults ...fault) {
		t.Helper()
		s.failsClosed(t, 204, testkit.AdminEmail, method, path, body, append(faults, record)...)
	}
	change("POST", "/v1/connections", map[string]string{"name": "Third"}, noLock, denied("insert", "integrations", ""))
	change("PUT", path+"/name", map[string]string{"name": "Bank closings"}, noLock, denied("update", "integrations", "name"))
	change("PUT", path+"/sending", map[string]bool{"reminders": true}, denied("update", "integrations", "send_reminders"))
	change("PUT", path+"/matters", map[string]any{"fields": []string{"BANK CLOSING"}},
		denied("select", "integrations", "handles_fields"), denied("update", "integrations", "handles_fields"), noLookSoon)
	change("POST", path+"/make-default", nil, denied("update", "integrations", "is_default"), noLookSoon)
	change("POST", "/v1/failed-jobs/"+failed+"/replay", nil, denied("select", riverTable, "state"))
}

// Both deletions run many statements. One that fails late brings back what the earlier ones deleted.
func TestADeletionIsWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.failJob(t, s.FirmID)
	old := s.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Old') returning id::text", s.FirmID)
	s.workOfEveryKind(t, s.FirmID, old)
	record := denied("insert", "audit_events", "")

	s.failsClosed(t, 204, testkit.AdminEmail, "DELETE", "/v1/connections/"+old, nil, noLock,
		denied("select", "email_messages", ""), denied("delete", "ai_calls", ""), missing("daily_runs", "collected"), denied("select", "daily_runs", "collected"),
		denied("update", "daily_runs", "report"), denied("delete", "integrations", ""), noLookSoon, record)
	if n := s.one(t, "select count(*)::text from email_messages where integration_id = $1", old); n != "0" {
		t.Errorf("%s emails of the deleted mailbox are left", n)
	}

	s.exec(t, "update integrations set send_reminders = true where id = $1", s.MailboxID)
	s.failsClosed(t, 204, testkit.AdminEmail, "POST", "/v1/settings/reset-data", nil, noLock,
		denied("delete", "matters", ""), deniedFunction("clear_audit_events()"), denied("update", "integrations", "send_answers"), denied("delete", riverTable, ""), record)
	if got := s.one(t, "select concat_ws(' ', (select count(*) from review_items), (select count(*) from matters), (select count(*) from audit_events), (select count(*) from river.river_job))"); got != "0 0 1 0" {
		t.Errorf("after the reset: %s", got)
	}
}

// Gmail made the label and the database then failed. Asking again finds it and makes no second one.
func TestALabelThatCouldNotBeNotedIsNotMadeTwice(t *testing.T) {
	s := newSite(t)
	body := map[string]string{"mailbox": testkit.MailboxAddress, "label": "Email Replies"}
	create := func(status int) {
		t.Helper()
		s.want(t, status, "", testkit.AdminEmail, "POST", "/v1/gmail-labels", body)
	}
	// Not knowing which mailbox is meant, it asks Gmail nothing.
	s.broken(t, denied("select", "integrations", "account_reference"), func() { create(500) })
	if labels := s.Mailbox.Labels(); len(labels) != 0 {
		t.Fatalf("labels: %v", labels)
	}
	s.broken(t, denied("insert", "gmail_labels", ""), func() { create(500) })
	if noted := s.one(t, "select count(*)::text from gmail_labels"); noted != "0" || !slices.Equal(s.Mailbox.Labels(), []string{"Email Replies"}) {
		t.Fatalf("%s labels noted, in Gmail: %v", noted, s.Mailbox.Labels())
	}
	create(204)
	if labels := s.Mailbox.Labels(); !slices.Equal(labels, []string{"Email Replies"}) {
		t.Errorf("labels: %v", labels)
	}
	if n := s.one(t, "select count(*)::text from audit_events where event_type = 'gmail.create_label'"); n != "1" {
		t.Errorf("%s records of making it, want 1", n)
	}
}

// Whether a service is a stand-in must be known before a person is sent to the provider.
func TestConnectingStopsWhenTheAccountCannotBeRead(t *testing.T) {
	s := newSite(t)
	s.config.StandInGmailURL = "http://standins:8080"
	s.failsClosed(t, 409, testkit.AdminEmail, "POST", "/v1/connections/"+s.MailboxID+"/authorize", nil, denied("select", "integrations", "provider"))
}

func TestDisconnectingWhileSomethingElseHappens(t *testing.T) {
	o := newOffice(t)
	admin := o.signIn(t, testkit.AdminEmail)
	o.providers.SetPerson(authfake.Account{Subject: "x", Email: testkit.MailboxAddress})
	path := "/v1/connections/" + o.MailboxID
	connect := func() {
		t.Helper()
		o.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", o.MailboxID)
		o.send(t, 204, "", admin, "POST", "/v1/connections/finish", o.answerOf(t, o.send(t, 200, "", admin, "POST", path+"/authorize", "")))
	}
	state := func() string {
		return o.one(t, `select status || ' ' || (credentials_encrypted is not null) || ' ' ||
			(select count(*) from audit_events where event_type = 'integration.disconnected') from integrations where id = $1`, o.MailboxID)
	}

	// The database fails after the access was withdrawn: the account stays as it was, to be tried again.
	connect()
	o.broken(t, denied("update", "integrations", "status_note"), func() { o.send(t, 500, `"internal"`, admin, "POST", path+"/disconnect", "") })
	if got := state(); got != "connected true 0" {
		t.Errorf("after a failure: %s", got)
	}

	// Another administrator disconnects it while Google is being asked: it is recorded by them only.
	connect()
	revoked := 0
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/google/revoke" {
			revoked++
			if _, err := o.DB.Owner.Exec(context.Background(), "update integrations set status = 'not_connected', credentials_encrypted = null where id = $1", o.MailboxID); err != nil {
				t.Error(err)
			}
		}
		o.providers.ServeHTTP(w, r)
	}))
	t.Cleanup(google.Close)
	log := slog.New(slog.NewTextHandler(&o.log, nil))
	service := auth.New(auth.Settings{WebURL: "https://app.example", Google: o.providers.App(), Clio: o.providers.App(), Endpoints: o.providers.Endpoints(google.URL)},
		o.DB.App, o.Box, o.Clock, log)
	o.handler = (&Server{Pool: o.DB.App, Log: log, Clock: o.Clock, Connectors: service.Connectors(), Auth: service, Box: o.Box, Queue: o.queue}).Handler()
	o.send(t, 409, `"not_connected"`, admin, "POST", path+"/disconnect", "")
	if got := state(); got != "not_connected false 0" || revoked != 1 {
		t.Errorf("after two at once: %s, Google was asked %d times", got, revoked)
	}
}

// A saved key that cannot be opened (the installation's encryption key changed) is an error. The
// provider is not asked without it.
func TestASavedKeyThatCannotBeOpened(t *testing.T) {
	s := newSite(t)
	home, fake := aProvider(t)
	form := aiBody(map[string]any{"provider": "openai", "endpoint": home, "apiKey": "sk-example"})
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/ai", form)
	s.exec(t, "update firms set ai_key_encrypted = 'not sealed by us' where id = $1", s.FirmID)
	form["apiKey"] = ""
	for _, path := range []string{checkPath, modelsPath} {
		s.want(t, 500, `"internal"`, testkit.AdminEmail, "POST", path, form)
	}
	if n := len(fake.Requests()); n != 0 {
		t.Errorf("the provider was asked %d times", n)
	}
}

func TestWhatAProvidersFailureIsAnsweredWith(t *testing.T) {
	var answer *apiError
	if err := aiProblem(fmt.Errorf("asking: %w", ai.ErrTimeout)); !errors.As(err, &answer) || answer.status != 503 || answer.code != "provider_unavailable" || !strings.Contains(answer.message, "in time") {
		t.Errorf("a timeout: %v", err)
	}
	// What nobody foresaw is not explained away: it becomes a 500 and is logged.
	unforeseen := pgx.ErrTxClosed
	if err := aiProblem(unforeseen); err != unforeseen {
		t.Errorf("an unforeseen error: %v", err)
	}
}

func TestAStubWithoutItsFile(t *testing.T) {
	recorder := httptest.NewRecorder()
	(&Server{}).stub(recorder, route{pattern: "GET /v1/new", stub: "no-such-file.json"})
	if body := recorder.Body.String(); recorder.Code != 500 || !strings.Contains(body, `"internal"`) || strings.Contains(body, "no-such-file") {
		t.Errorf("%d %s", recorder.Code, body)
	}
}
