package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/gmail/gmailfake"
)

// Two firms on one installation, as alike as they can be: the same people outside, the same
// matter numbers, and even the same ids in Gmail and Clio. Each works its day, and neither ever
// sees anything of the other.
func TestTwoFirmsOnOneInstallation(t *testing.T) {
	s, alpha := newSystem(t)
	bravo := s.secondOffice()
	offices := []*office{alpha, bravo}
	marks := map[*office]string{alpha: "ALPHA-ONLY", bravo: "BRAVO-ONLY"}
	followUps, called, emails := map[*office]followUp{}, map[*office]followUp{}, map[*office]string{}
	for _, o := range offices {
		mark := marks[o]
		followUps[o] = o.followUp(wednesday, "2026-0101", dana, mark+" contract", 2)
		called[o] = o.followUp(wednesday, "2026-0102", tomas, mark+" survey", 8, 7, 2, 1)
		o.openMatter("2026-0103", marcus)
	}
	if followUps[alpha].matter != followUps[bravo].matter || followUps[alpha].thread != followUps[bravo].thread {
		t.Fatal("the firms' ids differ, so this test does not prove what it says")
	}

	s.begin(wednesday + " 09:00")
	for _, o := range offices {
		emails[o] = o.mailbox.AddThread()
		o.says(unsure(o.receives(emails[o], marcus, marks[o]+": when do we close?")))
	}
	s.pass(time.Minute)

	// Each has its own day, whole.
	proposals, checks := map[*office]string{}, map[*office]string{}
	for _, o := range offices {
		o.draftIn(followUps[o].thread, taskLabel)
		o.draftIn(emails[o], mailLabel)
		if r := o.report(); len(o.drafts()) != 2 || len(r.Reminders) != 1 || len(r.CallTasks) != 1 || len(r.Errors) != 0 || r.Counts.TasksRetrieved != 2 ||
			!strings.Contains(r.Reminders[0].Reason, marks[o]) || !strings.Contains(r.CallTasks[0].Title, marks[o]) {
			t.Errorf("%s: %d drafts, report %+v", marks[o], len(o.drafts()), r)
		}
		proposals[o], checks[o] = o.onlyItem("clio_change").ID, o.onlyItem("draft_check").ID
	}

	// A job fails at each: the label is gone when the next email comes.
	for _, o := range offices {
		o.mailbox.DeleteLabel(mailLabel)
		o.receives(o.mailbox.AddThread(), marcus, "And at what time?")
	}
	s.pass(time.Minute)
	failed := map[*office]string{}
	for _, o := range offices {
		jobs := o.failedJobs()
		if len(jobs) != 1 {
			t.Fatalf("%s: failed jobs %+v, want one", marks[o], jobs)
		}
		failed[o] = jobs[0].ID
	}

	for i, o := range offices {
		other := offices[1-i]
		// Nothing of the other firm is in any answer.
		foreign := []string{marks[other], other.address.Email, other.admin, other.staff, other.signOff, other.id, other.mailboxID, other.clioID,
			`"` + proposals[other] + `"`, `"` + checks[other] + `"`, " " + proposals[other] + `"`, `"` + failed[other] + `"`}
		for _, path := range []string{"/v1/me", "/v1/daily-report", "/v1/review-items", "/v1/review-items/" + proposals[o], "/v1/review-items/" + checks[o],
			"/v1/connections", "/v1/settings", "/v1/users", "/v1/audit-events", "/v1/failed-jobs"} {
			body := string(s.want(200, "", o.admin, "GET", path, nil))
			for _, text := range foreign {
				if strings.Contains(body, text) {
					t.Errorf("GET %s for %s holds the other firm's %q", path, marks[o], text)
				}
			}
		}
		if o.aiSaw(marks[other]) {
			t.Errorf("the AI of %s was given the other firm's text", marks[o])
		}
		// The other firm's ids name nothing here.
		for _, id := range []string{proposals[other], checks[other]} {
			s.want(404, "not_found", o.admin, "GET", "/v1/review-items/"+id, nil)
			s.want(404, "not_found", o.admin, "POST", "/v1/review-items/"+id+"/decision", map[string]string{"action": "approve"})
			s.want(404, "not_found", o.admin, "POST", "/v1/review-items/"+id+"/decision", map[string]string{"action": "reject"})
		}
		user := s.text("select id::text from users where email = $1", other.staff)
		s.want(404, "not_found", o.admin, "POST", "/v1/failed-jobs/"+failed[other]+"/replay", nil)
		s.want(404, "not_found", o.admin, "DELETE", "/v1/users/"+user, nil)
		s.want(404, "not_found", o.admin, "PUT", "/v1/users/"+user+"/role", map[string]string{"role": "administrator"})
		s.want(404, "not_found", o.admin, "POST", "/v1/connections/"+other.mailboxID+"/disconnect", nil)
		s.want(404, "not_found", o.admin, "POST", "/v1/connections/"+other.mailboxID+"/send-reminders", nil)
		s.want(404, "not_found", o.admin, "PUT", "/v1/connections/"+other.mailboxID+"/name", map[string]string{"name": "Mine"})
		s.want(404, "not_found", o.admin, "POST", "/v1/gmail-labels", map[string]string{"mailbox": other.address.Email, "label": mailLabel})
	}

	// One firm approves its call task and rejects its draft, and one gets an answer. The other
	// firm's proposal, drafts and tasks stay as they are.
	alpha.decide(proposals[alpha], map[string]string{"action": "approve"})
	alpha.decide(checks[alpha], map[string]string{"action": "reject"})
	alpha.receives(called[alpha].thread, tomas, "The survey is attached.")
	// Three minutes: the approval has the follow-up looked at once more, and a look for
	// arriving mail keeps two minutes from the last one.
	s.pass(3 * time.Minute)
	if created := alpha.clio.CreatedTasks(); len(created) != 1 || !strings.Contains(created[0].Name, "ALPHA-ONLY") {
		t.Errorf("tasks of the firm that approved: %+v", created)
	}
	if n := len(bravo.clio.CreatedTasks()); n != 0 {
		t.Errorf("%d tasks at the firm that did not approve", n)
	}
	if n := len(bravo.drafts()); n != 2 {
		t.Errorf("%d drafts at the firm that did nothing", n)
	}
	if r := bravo.report(); len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || len(r.Responses) != 0 || bravo.onlyItem("clio_change").ID != proposals[bravo] {
		t.Errorf("the firm that did nothing: %+v", r)
	}
	if slices.ContainsFunc(alpha.drafts(), func(d gmailfake.Draft) bool { return d.ThreadID == emails[alpha] }) {
		t.Error("the rejected draft is still there")
	}
}
