package e2e

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/alerts"
)

// Clio holds an old address for the attorney. Staff correct it during the day: the next check
// writes the reminder, and the attorney's answer from the new address is recognised.
func TestAnAddressIsCorrectedInClio(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	// The stand-in cannot change a contact, so Clio's answers hold the old address until it does.
	o.clioDoor.set(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		answer := httptest.NewRecorder()
		next.ServeHTTP(answer, r)
		for name, values := range answer.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(answer.Code)
		_, _ = w.Write([]byte(strings.ReplaceAll(answer.Body.String(), dana.Email, "dana@old-office.example")))
	})
	s.begin(wednesday + " 09:00")
	if r := o.report(); len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "no_thread" || len(r.Reminders) != 0 || len(o.drafts()) != 0 {
		t.Fatalf("with the old address: %+v", r)
	}
	if i := o.onlyItem("manual"); i.ID != o.report().Exceptions[0].ReviewID {
		t.Errorf("the item for a person: %+v", i)
	}

	o.clioDoor.set(nil)
	s.pass(15 * time.Minute)
	o.draftIn(f.thread, taskLabel)
	if r := o.report(); len(r.Exceptions) != 0 || len(r.Reminders) != 1 {
		t.Errorf("after the correction: %+v", r)
	}
	o.receives(f.thread, dana, "The signed contract is attached.")
	s.pass(3 * time.Minute)
	if r := o.report(); len(r.Responses) != 1 || !strings.HasPrefix(r.Responses[0].Person, "Dana Pike") || strings.Contains(r.Responses[0].Person, "not a known address") {
		t.Errorf("the answer from the new address: %+v", r.Responses)
	}
	if d := o.draftIn(f.thread, mailLabel); !strings.HasPrefix(d.Body, "Dear Counsel,") {
		t.Errorf("the answer to it:\n%s", d.Body)
	}
}

// The call task is in Clio, and the database fails just as the approval is closed. The next
// attempt finishes it: one task, one record, and the report says that it was created.
func TestAnApprovalWhoseLastWriteFails(t *testing.T) {
	s, o := newSystem(t)
	o.followUp(wednesday, "2026-0101", omar, "payoff letter", 8, 7, 2, 1)
	s.begin(wednesday + " 09:00")
	proposal := o.onlyItem("clio_change").ID
	s.exec(`create function no_space_left() returns trigger language plpgsql as $$ begin raise exception 'no space left'; end $$`)
	s.exec(`create trigger no_space_left before update of completed_at on approvals for each row execute function no_space_left()`)
	o.decide(proposal, map[string]string{"action": "approve"})
	s.eventually("an attempt that failed after the task was created", func() bool {
		return len(o.clio.CreatedTasks()) == 1 && s.number("select count(*) from river.river_job where kind = 'carry_out_approval' and cardinality(errors) > 0") == 1
	})
	s.exec("drop trigger no_space_left on approvals")
	s.settle()

	if calls := o.report().CallTasks; len(calls) != 1 || calls[0].State != "created" {
		t.Errorf("the report: %+v", calls)
	}
	s.pass(15 * time.Minute)
	records := 0
	for _, e := range o.story() {
		if e.Event == "clio.create_task" {
			records++
		}
	}
	if n := len(o.clio.CreatedTasks()); n != 1 || records != 1 || len(o.items()) != 0 || len(o.failedJobs()) != 0 {
		t.Errorf("%d tasks in Clio, %d records, items %+v, failed jobs %+v", n, records, o.items(), o.failedJobs())
	}
}

// A staff member approves a call after closing and is removed the same evening. In the morning
// the administrator, whose session ended after twelve idle hours, signs in again and decides.
func TestTheApproverLeavesOvernight(t *testing.T) {
	s, o := newSystem(t)
	p := s.withSignIn(o)
	o.followUp(wednesday, "2026-0101", omar, "payoff letter", 8, 7, 2, 1)
	s.at(wednesday + " 08:59")
	p.signIn(o.admin)
	p.signIn(o.staff)
	s.begin(wednesday + " 09:00")
	proposal := o.onlyItem("clio_change").ID
	needsSession := func(e endpoint) bool { return !e.public }

	s.at(wednesday + " 19:30")
	approve := map[string]string{"action": "approve"}
	o.decide(proposal, approve)
	s.insertTick()
	s.rest()
	leaver := o.staff
	s.want(204, "", o.admin, "DELETE", "/v1/users/"+s.world.StaffID, nil)
	s.everywhere(401, "not_signed_in", leaver, needsSession)
	s.want(403, "not_allowed", "", "POST", "/v1/sign-in/finish", p.googleSays(leaver))
	o.staff = o.admin

	s.at("2026-12-24 09:00")
	s.everywhere(401, "not_signed_in", o.admin, needsSession)
	p.signIn(o.admin)
	s.pass(0)
	if n := len(o.clio.CreatedTasks()); n != 0 {
		t.Fatalf("%d tasks in Clio on the word of someone who has left", n)
	}
	item := o.onlyItem("clio_change")
	if item.ID != proposal || !strings.Contains(item.Reason, "may no longer approve") {
		t.Errorf("the item is not back for another decision: %+v", item)
	}
	o.decide(item.ID, approve)
	s.settle()
	if n := len(o.clio.CreatedTasks()); n != 1 {
		t.Errorf("%d tasks in Clio after the administrator approved", n)
	}
	if calls := o.report().CallTasks; len(calls) != 1 || calls[0].State != "created" {
		t.Errorf("the report: %+v", calls)
	}
	o.wantStory("approval.approved", "user.removed", "approval.returned", "approval.approved", "clio.create_task")
	for _, e := range o.story() {
		if e.Event == "clio.create_task" && e.Actor != o.admin {
			t.Errorf("the task is recorded under %q", e.Actor)
		}
	}
}

// Two firms with the same people and the same ids in Gmail and Clio, in every flow that removes
// or changes something outside: what one firm causes never reaches the other.
func TestWhatOneFirmChangesLeavesTheOtherAlone(t *testing.T) {
	s, alpha := newSystem(t)
	bravo := s.secondOffice()
	both := []*office{alpha, bravo}
	reminded, emails, checks, calls := map[*office]followUp{}, map[*office]string{}, map[*office]string{}, map[*office]string{}
	for _, o := range both {
		reminded[o] = o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
		o.followUp(wednesday, "2026-0102", tomas, "survey", 8, 7, 2, 1)
		o.openMatter("2026-0103", marcus)
	}
	s.begin(wednesday + " 09:00")
	for _, o := range both {
		emails[o] = o.mailbox.AddThread()
		o.says(unsure(o.receives(emails[o], marcus, "When do we close?")))
	}
	s.pass(time.Minute)
	for _, o := range both {
		checks[o], calls[o] = o.onlyItem("draft_check").ID, o.onlyItem("clio_change").ID
	}
	reminder, answer := bravo.draftIn(reminded[bravo].thread, taskLabel), bravo.draftIn(emails[bravo], mailLabel)
	if reminder.ID != alpha.draftIn(reminded[alpha].thread, taskLabel).ID || answer.ID != alpha.draftIn(emails[alpha], mailLabel).ID {
		t.Fatal("the drafts' ids differ, so this test does not prove what it says")
	}

	// Alpha edits its answer, and its reminder is taken back.
	edited := alpha.letter("Dear Marcus Harlow,", "We close on Friday.")
	alpha.decide(checks[alpha], map[string]string{"action": "approve", "draft": edited})
	alpha.receives(reminded[alpha].thread, dana, "The signed contract is attached.")
	s.pass(3 * time.Minute)
	if d := alpha.draftIn(emails[alpha], mailLabel); strings.TrimSpace(d.Body) != edited {
		t.Errorf("the edited draft: %s", d.Body)
	}
	alpha.draftIn(reminded[alpha].thread, mailLabel)
	untouched := func() {
		t.Helper()
		if d := bravo.draftIn(reminded[bravo].thread, taskLabel); d.ID != reminder.ID || d.Body != reminder.Body {
			t.Errorf("the other firm's reminder: %+v", d)
		}
		if d := bravo.draftIn(emails[bravo], mailLabel); d.ID != answer.ID || d.Body != answer.Body {
			t.Errorf("the other firm's answer: %+v", d)
		}
		if r := bravo.report(); len(r.Reminders) != 1 || len(r.Responses)+len(r.Errors) != 0 || bravo.onlyItem("draft_check").ID != checks[bravo] {
			t.Errorf("the other firm's report: %+v", r)
		}
	}
	untouched()

	// Both approve the same call on what looks like the same matter. Each gets its own task.
	for _, o := range both {
		o.decide(calls[o], map[string]string{"action": "approve"})
	}
	s.settle()
	for _, o := range both {
		if n := len(o.clio.CreatedTasks()); n != 1 || o.report().CallTasks[0].State != "created" {
			t.Errorf("%s: %d tasks in Clio, report %+v", o.address.Name, n, o.report().CallTasks)
		}
	}

	// Alpha loses its mailbox. Bravo goes on, and hears nothing of it.
	alpha.mailbox.SetRevoked(true)
	next := bravo.mailbox.AddThread()
	bravo.receives(next, marcus, "And at what time?")
	s.pass(time.Minute)
	s.lookForTrouble()
	if told := alpha.alerts(); len(told) != 1 || told[0].Event != alerts.NeedsReconnecting {
		t.Errorf("alerts of the firm without a mailbox: %+v", told)
	}
	for _, c := range bravo.connections() {
		if c.Status != "connected" {
			t.Errorf("the other firm's %s is %s", c.Provider, c.Status)
		}
	}
	bravo.draftIn(next, mailLabel)
	untouched()

	// The other firm's audit log holds what it did itself, and nothing more.
	for _, e := range bravo.story() {
		if slices.Contains([]string{"gmail.delete_draft", "gmail.update_draft", "gmail.needs_reconnecting", "review.superseded"}, e.Event) ||
			strings.HasPrefix(e.Event, "alert.") || e.Actor == alpha.staff || e.Actor == alpha.admin {
			t.Errorf("in the other firm's audit log: %+v", e)
		}
	}
	if !slices.ContainsFunc(bravo.story(), func(e auditEvent) bool { return e.Event == "clio.create_task" && e.Actor == bravo.staff }) {
		t.Error("the other firm's own approval is not in its audit log")
	}
}
