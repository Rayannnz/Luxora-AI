package e2e

import (
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
)

type listedTask struct {
	ID       string
	Reminder *struct {
		On    core.Date
		SetBy string
	}
	CanSetReminder bool
	Lexora         *struct{ Text string }
}

func (o *office) listed(taskID string) listedTask {
	o.t.Helper()
	var answer struct{ Tasks []listedTask }
	o.read(o.staff, "/v1/tasks", &answer)
	for _, t := range answer.Tasks {
		if t.ID == taskID {
			return t
		}
	}
	o.t.Fatalf("the Tasks screen does not list %s", taskID)
	return listedTask{}
}

// DECISIONS.md 2.17: a call task is proposed, and staff know better. They set a custom reminder on
// the Tasks screen; until its day nobody is reminded or called, on that day the reminder is
// written, and the day after the everyday rule is back.
func TestACustomReminderFromTheTasksScreen(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0105", omar, "payoff letter", 8, 7, 2, 1)
	s.begin(wednesday + " 09:00")
	proposal := o.onlyItem("clio_change")
	if row := o.listed(f.task); !row.CanSetReminder || row.Reminder != nil {
		t.Fatalf("the Tasks screen: %+v", row)
	}
	path := "/v1/tasks/" + f.task + "/reminder"

	// By a day, and then by another. The next minute's check acts on it.
	s.want(204, "", o.staff, "PUT", path, map[string]string{"on": "2027-01-05"})
	s.want(204, "", o.staff, "PUT", path, map[string]string{"on": "2026-12-28"})
	s.pass(time.Minute)
	waits := func(day string) {
		t.Helper()
		r := o.reportOf(day)
		if len(r.Reminders)+len(r.CallTasks)+len(r.Errors) != 0 || len(o.drafts()) != 0 || len(o.items()) != 0 {
			t.Errorf("%s: something was done: %+v, items %+v", day, r, o.items())
		}
		if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "custom_reminder" || r.Exceptions[0].Detail != "Waits for the custom reminder of Dec 28, set by "+o.staff+"." {
			t.Errorf("%s: exceptions %+v", day, r.Exceptions)
		}
		row := o.listed(f.task)
		if row.Reminder == nil || row.Reminder.On.String() != "2026-12-28" || row.Reminder.SetBy != o.staff || !row.CanSetReminder {
			t.Errorf("%s: the Tasks screen: %+v", day, row)
		}
		if row.Lexora != nil && strings.HasPrefix(row.Lexora.Text, "Not processed") {
			t.Errorf("%s: the Tasks screen says: %s", day, row.Lexora.Text)
		}
	}
	waits(wednesday)
	s.want(409, "already_decided", o.staff, "POST", "/v1/review-items/"+proposal.ID+"/decision", map[string]string{"action": "approve"})
	for _, day := range []string{"2026-12-24", "2026-12-25"} {
		s.at(day + " 09:00")
		s.pass(0)
		waits(day)
	}

	// Monday is the day: a fourth reminder, where a call would have been proposed again.
	s.at("2026-12-28 09:00")
	s.pass(0)
	r := o.report()
	if len(r.Reminders) != 1 || !strings.Contains(r.Reminders[0].Reason, "Custom reminder of Dec 28, set by "+o.staff) || len(r.CallTasks)+len(r.Exceptions)+len(r.Errors) != 0 {
		t.Fatalf("the custom day: %+v", r)
	}
	reminder := o.draftIn(f.thread, taskLabel)
	if row := o.listed(f.task); row.Reminder != nil || !row.CanSetReminder || row.Lexora == nil || row.Lexora.Text != "Reminder 4 of 4 drafted in Gmail." {
		t.Errorf("the Tasks screen on the custom day: %+v, %+v", row, row.Lexora)
	}
	s.world.Clock.Advance(time.Hour)
	o.sends(f.thread, omar, reminder.Body, reminder.ID)
	s.pass(15 * time.Minute)
	if r := o.report(); len(r.Reminders) != 1 || len(r.CallTasks) != 0 {
		t.Errorf("after staff sent it: %+v", r)
	}

	s.at("2026-12-29 09:00")
	s.pass(0)
	if r := o.report(); len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || len(r.Reminders) != 0 {
		t.Errorf("the day after: %+v", r)
	}
	o.wantStory("review.queued", "task_reminder.set", "task_reminder.changed", "review.superseded", "gmail.create_draft", "review.queued")
	if jobs := o.failedJobs(); len(jobs) != 0 {
		t.Errorf("failed jobs: %+v", jobs)
	}
}
