package e2e

import (
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
)

func TestGmailAccessIsRevoked(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.begin("2026-12-22 18:00")
	o.mailbox.SetRevoked(true)
	s.at(wednesday + " 09:00")
	s.pass(0)

	for _, c := range o.connections() {
		if want := map[string]string{"Gmail": "needs_reconnecting", "Clio": "connected"}[c.Provider]; c.Status != want {
			t.Errorf("%s is shown as %s, want %s", c.Provider, c.Status, want)
		}
		if c.Provider == "Gmail" && (c.Note == nil || !strings.Contains(*c.Note, "Reconnect")) {
			t.Errorf("the note does not say what to do: %v", c.Note)
		}
	}
	r := o.report()
	if len(r.Errors) != 1 || r.Errors[0].Source != "Gmail" || !strings.Contains(r.Errors[0].Message, "connect it again") ||
		r.Counts.FollowUpsNotProcessed != 1 || len(r.Reminders) != 0 {
		t.Errorf("the report: %+v", r)
	}
	if jobs := o.failedJobs(); len(jobs) != 0 {
		t.Errorf("failed jobs: %+v", jobs)
	}
	o.wantStory("gmail.needs_reconnecting")
	o.mailbox.SetRevoked(false)
	if n := len(o.drafts()); n != 0 {
		t.Errorf("%d drafts without access, in %s", n, f.thread)
	}
}

func TestClioIsDownAndComesBack(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.at(wednesday + " 09:00")
	s.stop = s.start()
	o.clio.FailNext(1_000_000, 503, 0)
	s.insertTick()
	s.settle()

	r := o.report()
	if len(r.Errors) != 1 || r.Errors[0].Source != "Clio" || len(r.Reminders) != 0 {
		t.Errorf("the report while Clio is down: %+v", r)
	}
	_, body := s.call(o.staff, "GET", "/v1/daily-report", nil)
	if strings.Contains(strings.ToLower(string(body)), "no reminders needed") {
		t.Error("an outage is reported as a quiet day")
	}
	// Still down a minute later, when our copy of Clio is due, and at the next look: still an
	// error, and nothing piles up in the failed jobs. (The copy tries for about two hours before
	// its job is listed as failed, by design: see internal/sync. rest lets a few tries pass.)
	s.world.Clock.Advance(time.Minute)
	s.insertTick()
	s.rest()
	s.world.Clock.Advance(14 * time.Minute)
	s.insertTick()
	s.rest()
	if r := o.report(); len(r.Errors) != 1 || r.Errors[0].Source != "Clio" {
		t.Errorf("the second look: %+v", r)
	}
	if jobs := o.failedJobs(); len(jobs) != 0 {
		t.Errorf("failed jobs: %+v", jobs)
	}

	// Clio answers again. Nobody does anything, and the next look is complete.
	o.clio.FailNext(0, 0, 0)
	s.pass(15 * time.Minute)
	if r := o.report(); len(r.Errors) != 0 || len(r.Reminders) != 1 || r.Counts.TasksRetrieved != 1 {
		t.Errorf("after Clio came back: %+v", r)
	}
	o.draftIn(f.thread, taskLabel)
}

// A job that fails for a reason of its own: the label it needs is missing. The administrator
// finds it among the failed jobs, creates the label and replays it.
func TestAFailedJobIsReplayed(t *testing.T) {
	s, o := newSystem(t)
	o.openMatter("2026-0101", marcus)
	o.mailbox.DeleteLabel(mailLabel)
	s.begin(wednesday + " 10:00")
	email := o.mailbox.AddThread()
	o.receives(email, marcus, "When do we close?")
	s.pass(time.Minute)

	jobs := o.failedJobs()
	if len(jobs) != 1 || jobs[0].Kind != "Email reply" || len(o.drafts()) != 0 {
		t.Fatalf("failed jobs %+v, with %d drafts", jobs, len(o.drafts()))
	}
	if i := o.onlyItem("manual"); !strings.Contains(i.Reason, `"Email Replies" does not exist`) {
		t.Errorf("the item for a person: %+v", i)
	}
	s.want(403, "administrators_only", o.staff, "POST", "/v1/failed-jobs/"+jobs[0].ID+"/replay", nil)
	s.want(204, "", o.admin, "POST", "/v1/gmail-labels", map[string]string{"mailbox": o.address.Email, "label": string(core.LabelEmailReplies)})
	s.want(204, "", o.admin, "POST", "/v1/failed-jobs/"+jobs[0].ID+"/replay", nil)
	s.settle()

	o.draftIn(email, mailLabel)
	if jobs := o.failedJobs(); len(jobs) != 0 {
		t.Errorf("still among the failed jobs: %+v", jobs)
	}
	if items := o.items(); len(items) != 0 {
		t.Errorf("a person is still asked to answer by hand: %+v", items)
	}
	s.want(409, "not_failed", o.admin, "POST", "/v1/failed-jobs/"+jobs[0].ID+"/replay", nil)
	if n := len(o.drafts()); n != 1 {
		t.Errorf("%d drafts", n)
	}
	o.wantStory("email.failed", "gmail.create_label", "job.replayed", "email.processed")
}
