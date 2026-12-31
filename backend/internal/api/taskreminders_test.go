package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
	"luxora/backend/internal/testkit"
)

// The custom reminder of a follow-up task (DECISIONS.md 2.17), as the Tasks screen sets it.

const reminderTask = "Follow up with seller attorney re: survey"

// copied puts a task and its matter in Clio and in our copy of it, as the worker's check does.
func (s *site) copied(t *testing.T, matter core.Matter, task core.Task) (matterID, taskID string) {
	t.Helper()
	if matter.ProviderID = s.Clio.AddMatter(matter); task.Name == "" {
		task.Name = reminderTask
	}
	task.MatterProviderID = matter.ProviderID
	task.ProviderID = s.Clio.AddTask(task)
	s.InFirm(t, func(tx pgx.Tx) error {
		if _, err := store.SaveMatter(context.Background(), tx, matter); err != nil {
			return err
		}
		_, err := store.SaveTask(context.Background(), tx, task, rules.Classify(task, core.MustDate("2026-12-23")))
		return err
	})
	return matter.ProviderID, task.ProviderID
}

func reminderPath(taskID string) string { return "/v1/tasks/" + taskID + "/reminder" }

func remindOn(date string) map[string]string { return map[string]string{"on": date} }

// listed is what the Tasks screen shows of one task's reminder, as "2026-12-28 by Jordan, can set".
func (s *site) listed(t *testing.T, email, taskID string) string {
	t.Helper()
	for _, task := range read[tasksAnswer](t, s, email, "/v1/tasks").Tasks {
		if task.ID != taskID {
			continue
		}
		out := "none"
		if task.Reminder != nil {
			out = task.Reminder.On.String() + " by " + task.Reminder.SetBy
		}
		return fmt.Sprintf("%s, can set %t", out, task.CanSetReminder)
	}
	t.Fatalf("task %s is not listed", taskID)
	return ""
}

func TestACustomReminderIsSetMovedAndRemoved(t *testing.T) {
	s := newSite(t)
	matter, task := s.copied(t, core.Matter{DisplayNumber: "1"}, core.Task{DueDate: day("2026-12-22")})
	s.exec(t, "insert into daily_runs (firm_id, run_date, checked_at) values ($1, '2026-12-22', now()), ($1, '2026-12-23', now())", s.FirmID)
	s.exec(t, `insert into follow_up_groups (firm_id, daily_run_id, position, provider_matter_id, person_key, person, provider_task_ids, status, fingerprint)
		select $1, id, 0, $2, 'a', '{}', $3, 'done', 'as before' from daily_runs`, s.FirmID, matter, []string{task})
	// looks is whether the monitor compares the tasks at its next tick and looks at the follow-up
	// again: of today only.
	looks := func() string {
		return s.one(t, `select string_agg(concat_ws(' ', to_char(run_date, 'DD'), r.checked_at is null, g.fingerprint is null), ', ' order by run_date)
			from daily_runs r join follow_up_groups g on g.daily_run_id = r.id`)
	}
	again := func(step string) {
		t.Helper()
		if got := looks(); got != "22 f f, 23 t t" {
			t.Errorf("%s: looks again: %s", step, got)
		}
		s.exec(t, "update daily_runs set checked_at = now()")
		s.exec(t, "update follow_up_groups set fingerprint = 'as before'")
	}
	const staff = testkit.StaffEmail // the test world names a person by their address

	if got := s.listed(t, staff, task); got != "none, can set true" {
		t.Errorf("before: %s", got)
	}
	s.want(t, 204, "", staff, "PUT", reminderPath(task), remindOn("2026-12-28"))
	again("set")
	if got := s.listed(t, testkit.AdminEmail, task); got != "2026-12-28 by "+staff+", can set true" {
		t.Errorf("set: %s", got)
	}
	// The same day once more changes nothing and leaves no line.
	s.want(t, 204, "", testkit.AdminEmail, "PUT", reminderPath(task), remindOn("2026-12-28"))
	if got := looks(); got != "22 f f, 23 f f" {
		t.Errorf("the same day again: %s", got)
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", reminderPath(task), remindOn("2027-01-05"))
	again("moved")
	for _, answer := range []string{
		s.want(t, 200, "", staff, "GET", "/v1/tasks", nil), s.want(t, 200, "", staff, "GET", "/v1/matters/"+matter, nil),
	} {
		if !strings.Contains(answer, `"reminder":{"on":"2027-01-05","setBy":"`+testkit.AdminEmail+`"},"canSetReminder":true`) || !strings.Contains(answer, `"today":"2026-12-23"`) {
			t.Errorf("moved: %s", answer)
		}
	}
	s.want(t, 204, "", staff, "DELETE", reminderPath(task), nil)
	again("removed")
	s.want(t, 404, "has no custom reminder any more", staff, "DELETE", reminderPath(task), nil)
	if got := s.listed(t, staff, task); got != "none, can set true" {
		t.Errorf("removed: %s", got)
	}

	// One that was written is used up. It is not shown, cannot be removed, and another can be set.
	s.want(t, 204, "", staff, "PUT", reminderPath(task), remindOn("2026-12-23"))
	s.exec(t, "update task_reminders set written_on = '2026-12-23'")
	if got := s.listed(t, staff, task); got != "none, can set true" {
		t.Errorf("written: %s", got)
	}
	s.want(t, 404, `"not_found"`, staff, "DELETE", reminderPath(task), nil)
	s.want(t, 204, "", staff, "PUT", reminderPath(task), remindOn("2027-12-23")) // the last day it can be
	if got := s.listed(t, staff, task); got != "2027-12-23 by "+staff+", can set true" {
		t.Errorf("set again: %s", got)
	}

	got := s.one(t, `select string_agg(concat_ws(' | ', event_type, actor_name, resource_type, resource_id = $1, summary), E'\n' order by created_at, id)
		from audit_events where event_type like 'task_reminder.%'`, task)
	want := strings.Join([]string{
		"task_reminder.set | " + staff + " | clio_task | t | Set the custom reminder of the task “" + reminderTask + "” for Dec 28, 2026.",
		"task_reminder.changed | " + testkit.AdminEmail + " | clio_task | t | Moved the custom reminder of the task “" + reminderTask + "” from Dec 28, 2026 to Jan 5, 2027.",
		"task_reminder.removed | " + staff + " | clio_task | t | Removed the custom reminder of the task “" + reminderTask + "” for Jan 5, 2027.",
		"task_reminder.set | " + staff + " | clio_task | t | Set the custom reminder of the task “" + reminderTask + "” for Dec 23, 2026.",
		"task_reminder.set | " + staff + " | clio_task | t | Set the custom reminder of the task “" + reminderTask + "” for Dec 23, 2027.",
	}, "\n")
	if got != want {
		t.Errorf("the audit log:\n%s\nwant\n%s", got, want)
	}
	if n := len(s.Clio.CreatedTasks()); n != 0 {
		t.Errorf("%d tasks were created in Clio", n)
	}
}

func TestADayThatCannotBeACustomReminder(t *testing.T) {
	s := newSite(t)
	_, task := s.copied(t, core.Matter{DisplayNumber: "1"}, core.Task{DueDate: day("2026-12-22")})
	for on, says := range map[string]string{
		"": "Enter a date", "tomorrow": "Enter a date", "2026-02-30": "Enter a date", "2026-12-28T00:00:00Z": "Enter a date",
		"2026-12-22": "Choose today or a later day.", "0026-12-28": "Choose today or a later day.",
		"2027-12-24": "within a year",
	} {
		s.want(t, 422, `"on":"`, testkit.StaffEmail, "PUT", reminderPath(task), remindOn(on))
		s.want(t, 422, says, testkit.StaffEmail, "PUT", reminderPath(task), remindOn(on))
	}
	// Today is the firm's day, not the server's: at 11 PM in New York it is tomorrow in UTC.
	s.Clock.Advance(13 * time.Hour)
	s.want(t, 204, "", testkit.StaffEmail, "PUT", reminderPath(task), remindOn("2026-12-23"))
	s.Clock.Advance(time.Hour)
	s.want(t, 422, "Choose today", testkit.StaffEmail, "PUT", reminderPath(task), remindOn("2026-12-23"))
	if n := s.one(t, "select count(*)::text from audit_events where event_type like 'task_reminder.%'"); n != "1" {
		t.Errorf("%s audit lines, want the one of the accepted day", n)
	}
}

// Only a task that the monitor follows can have one, and the answer says why another cannot.
func TestATaskThatLexoraDoesNotFollow(t *testing.T) {
	s := newSite(t)
	due := core.Task{DueDate: day("2026-12-22")}
	with := func(fields ...string) core.Matter {
		m := core.Matter{DisplayNumber: "1"}
		for i := 0; i < len(fields); i += 2 {
			m.CustomFields = append(m.CustomFields, core.CustomField{Name: fields[i], Value: fields[i+1]})
		}
		return m
	}
	for name, c := range map[string]struct {
		matter core.Matter
		task   core.Task
		says   string
	}{
		"no follow-up by its name":        {with(), core.Task{Name: "Order the title report", DueDate: due.DueDate}, "its name does not say that it is a follow-up task"},
		"not due yet":                     {with(), core.Task{DueDate: day("2026-12-24")}, "This task is not due yet."},
		"without a due date":              {with(), core.Task{}, "its due date is missing"},
		"completed":                       {with(), core.Task{DueDate: due.DueDate, Complete: true}, "not open in Clio any more"},
		"of a closed matter":              {core.Matter{DisplayNumber: "1", Status: "Closed"}, due, "its matter is left out"},
		"of a dead matter":                {with("DEAD", "Yes"), due, "its matter is left out"},
		"of a bank closing":               {with("BANK CLOSING", "Yes"), due, "its matter is left out"},
		"of a matter that cannot be read": {with("DEAD", "perhaps"), due, "its matter is left out"},
	} {
		t.Run(name, func(t *testing.T) {
			_, task := s.copied(t, c.matter, c.task)
			answer := s.want(t, 409, `"not_followed"`, testkit.StaffEmail, "PUT", reminderPath(task), remindOn("2026-12-28"))
			if !strings.Contains(answer, c.says) {
				t.Errorf("the answer: %s", answer)
			}
			if got := s.listed(t, testkit.StaffEmail, task); got != "none, can set false" {
				t.Errorf("the list: %s", got)
			}
		})
	}

	// A task that our copy does not have, or that Clio no longer has.
	alone := s.Clio.AddTask(core.Task{Name: reminderTask, DueDate: due.DueDate})
	s.want(t, 404, "Lexora does not follow this task", testkit.StaffEmail, "PUT", reminderPath(alone), remindOn("2026-12-28"))
	_, gone := s.copied(t, with(), due)
	s.exec(t, "update clio_tasks set due_status = 'inactive' where provider_task_id = $1", gone)
	s.want(t, 409, "not open in Clio any more", testkit.StaffEmail, "PUT", reminderPath(gone), remindOn("2026-12-28"))

	// A reminder that is set stays in sight, and can be removed, when staff move the task to a
	// later day in Clio. It cannot be changed until the task is due.
	matter, moved := s.copied(t, with(), due)
	s.want(t, 204, "", testkit.StaffEmail, "PUT", reminderPath(moved), remindOn("2026-12-28"))
	s.Clio.AddTask(core.Task{ProviderID: moved, Name: reminderTask, MatterProviderID: matter, DueDate: day("2026-12-30")})
	if got := s.listed(t, testkit.StaffEmail, moved); got != "2026-12-28 by "+testkit.StaffEmail+", can set false" {
		t.Errorf("moved in Clio: %s", got)
	}
	// Completed in Clio: there is nothing left to remind about.
	s.Clio.AddTask(core.Task{ProviderID: moved, Name: reminderTask, MatterProviderID: matter, DueDate: day("2026-12-30"), Complete: true})
	if got := s.listed(t, testkit.StaffEmail, moved); got != "none, can set false" {
		t.Errorf("completed in Clio: %s", got)
	}
	s.exec(t, "update clio_tasks set complete = true where provider_task_id = $1", moved)
	s.want(t, 204, "", testkit.StaffEmail, "DELETE", reminderPath(moved), nil)

	// Settings that leave the monitor without a rule or a mailbox.
	_, task := s.copied(t, with(), due)
	s.exec(t, "update integrations set is_default = false")
	s.want(t, 409, "unclear which mailbox", testkit.StaffEmail, "PUT", reminderPath(task), remindOn("2026-12-28"))
	s.exec(t, "update integrations set is_default = true where id = $1", s.MailboxID)
	s.exec(t, "update firms set follow_up_task_rule = ''")
	s.want(t, 409, "An administrator sets that in Settings.", testkit.StaffEmail, "PUT", reminderPath(task), remindOn("2026-12-28"))
	if n := s.one(t, "select count(*)::text from task_reminders"); n != "0" {
		t.Errorf("%s reminders are left", n)
	}
}

func TestWhoMaySetACustomReminder(t *testing.T) {
	s := newSite(t)
	_, task := s.copied(t, core.Matter{DisplayNumber: "1"}, core.Task{DueDate: day("2026-12-22")})
	before := s.fingerprint(t)
	for _, method := range []string{"PUT", "DELETE"} {
		s.want(t, 401, `"not_signed_in"`, "", method, reminderPath(task), remindOn("2026-12-28"))
		s.want(t, 404, `"not_found"`, otherAdmin, method, reminderPath(task), remindOn("2026-12-28"))
	}
	if after := s.fingerprint(t); after != before {
		t.Error("something changed")
	}
}

// Two people set a day for the same task at once. They take turns: the second one moves the day of
// the first, and the audit log says so.
func TestTwoPeopleSetACustomReminderAtOnce(t *testing.T) {
	s := newSite(t)
	_, task := s.copied(t, core.Matter{DisplayNumber: "1"}, core.Task{DueDate: day("2026-12-22")})
	days := []string{"2026-12-28", "2026-12-29", "2026-12-30", "2026-12-31"}
	var requests []func()
	for _, on := range days {
		requests = append(requests, func() { s.want(t, 204, "", testkit.StaffEmail, "PUT", reminderPath(task), remindOn(on)) })
	}
	s.meanwhile(t, "lock table task_reminders in access exclusive mode", "select", requests...)
	if got := s.one(t, `select concat_ws(' ', (select count(*) from task_reminders), count(*) filter (where event_type = 'task_reminder.set'),
		count(*) filter (where event_type = 'task_reminder.changed')) from audit_events`); got != "1 1 3" {
		t.Errorf("reminders, set, changed: %s; want 1 1 3", got)
	}
}

func TestACustomReminderIsSavedWholeOrNotAtAll(t *testing.T) {
	s := newSite(t)
	matter, task := s.copied(t, core.Matter{DisplayNumber: "1"}, core.Task{DueDate: day("2026-12-22")})
	s.exec(t, "insert into daily_runs (firm_id, run_date, checked_at) values ($1, '2026-12-23', now())", s.FirmID)
	reminders, copyOf := denied("select", "task_reminders", "remind_on"), denied("select", "clio_tasks", "due_date")
	noLook := denied("update", "follow_up_groups", "fingerprint")
	record := denied("insert", "audit_events", "")
	path := reminderPath(task)
	s.failsClosed(t, 204, testkit.StaffEmail, "PUT", path, remindOn("2026-12-28"),
		noSettings, noLimits, reminders, copyOf, denied("select", "integrations", "handles_fields"), missing("integrations", "handles_fields"),
		missing("clio_tasks", "due_date"), denied("update", "clio_tasks", ""),
		denied("insert", "task_reminders", ""), noLookSoon, noLook, record)
	// "From today on" is the firm's day. Without one no day can be taken.
	noDay := fault{name: "no timezone", logged: "Mars/Olympus", cause: "update firms set timezone = 'Mars/Olympus' where id = '" + s.FirmID + "'",
		repair: "update firms set timezone = 'America/New_York' where id = '" + s.FirmID + "'"}
	s.failsClosed(t, 204, testkit.StaffEmail, "PUT", path, remindOn("2026-12-29"), noDay)
	// A list that hid the reminder would say that the everyday rule is on.
	for _, screen := range []string{"/v1/tasks", "/v1/matters/" + matter} {
		s.failsClosed(t, 200, testkit.StaffEmail, "GET", screen, nil, reminders, copyOf, denied("select", "integrations", "handles_fields"))
	}
	s.failsClosed(t, 204, testkit.StaffEmail, "DELETE", path, nil,
		noSettings, noLimits, reminders, denied("delete", "task_reminders", ""), noLookSoon, noLook, record)
	if got := s.one(t, "select string_agg(event_type, ' ' order by created_at, id) from audit_events where event_type like 'task_reminder.%'"); got != "task_reminder.set task_reminder.changed task_reminder.removed" {
		t.Errorf("the audit log has: %s", got)
	}
}
