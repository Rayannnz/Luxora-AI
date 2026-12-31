package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"luxora/backend/contract"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/testkit"
)

func day(s string) *core.Date { d := core.MustDate(s); return &d }

func TestTheMattersList(t *testing.T) {
	s := newSite(t)
	open := s.Clio.AddMatter(core.Matter{DisplayNumber: "1", Description: "Harlow  purchase"})
	s.Clio.SetClient(open, core.Contact{Name: "Morgan Harlow"})
	s.Clio.SetMatterDetails(open, cliofake.MatterDetails{ResponsibleAttorney: "Alex", PracticeArea: "Real Estate", Opened: day("2026-12-01")})
	closed := s.Clio.AddMatter(core.Matter{DisplayNumber: "2", Status: "Closed"})
	s.Clio.SetMatterDetails(closed, cliofake.MatterDetails{ResponsibleAttorney: "Zoe", PracticeArea: "Estates", Opened: day("2026-12-02"), Closed: day("2026-12-20")})
	s.Clio.SetClient(closed, core.Contact{Name: "Avery Abbott"})
	odd := s.Clio.AddMatter(core.Matter{DisplayNumber: "3", Status: "Something New"})
	s.Clio.SetMatterDetails(odd, cliofake.MatterDetails{ResponsibleAttorney: "Abe", PracticeArea: "Litigation"})
	s.Clio.SetClient(odd, core.Contact{Name: "Quinn Ortiz"})

	for query, want := range map[string]string{
		"": "2 1 3", "?status=open": "1", "?status=closed": "2", "?status=pending": "", "?q=harlow": "1",
		"?sort=number": "1 2 3", "?sort=-number": "3 2 1", "?page=2": "",
		"?sort=client": "2 1 3", "?sort=-client": "3 1 2", "?sort=attorney": "3 1 2", "?sort=-attorney": "2 1 3",
		"?sort=practiceArea": "2 3 1", "?sort=-practiceArea": "1 3 2", "?sort=opened": "1 2 3", "?sort=-opened": "2 1 3",
	} {
		got := read[mattersAnswer](t, s, testkit.StaffEmail, "/v1/matters"+query)
		var numbers []string
		for _, m := range got.Matters {
			numbers = append(numbers, m.Number)
		}
		if strings.Join(numbers, " ") != want || got.HasMore {
			t.Errorf("%q: %v, want %s", query, numbers, want)
		}
	}
	list := read[mattersAnswer](t, s, testkit.StaffEmail, "/v1/matters").Matters
	if m := list[1]; m.ID != open || m.Name != "Harlow purchase" || m.Client != "Morgan Harlow" || m.ResponsibleAttorney != "Alex" || m.PracticeArea != "Real Estate" || !strings.Contains(m.ClioURL, open) {
		t.Errorf("a matter: %+v", m)
	}
	if list[2].Status != "Something New" { // whatever Clio says
		t.Errorf("status: %q", list[2].Status)
	}
	for _, query := range []string{"?status=dead", "?sort=password", "?page=0", "?page=x", "?page=201", "?q=" + strings.Repeat("a", 101), "?q=%FF"} {
		s.want(t, 400, `"bad_request"`, testkit.StaffEmail, "GET", "/v1/matters"+query, nil)
	}
	for range 50 {
		s.Clio.AddMatter(core.Matter{DisplayNumber: "9"})
	}
	if got := read[mattersAnswer](t, s, testkit.StaffEmail, "/v1/matters"); len(got.Matters) != 50 || !got.HasMore {
		t.Errorf("%d matters, more %v", len(got.Matters), got.HasMore)
	}
}

func TestOneMatterOfClio(t *testing.T) {
	s := newSite(t)
	id := s.Clio.AddMatter(core.Matter{DisplayNumber: "1", Description: "Harlow purchase", CustomFields: []core.CustomField{{Name: "DEAD", Value: "No"}}}, "DEAD")
	s.Clio.SetClient(id, core.Contact{Name: "Morgan Harlow", Email: "morgan@harlow.example"})
	s.Clio.AddRelatedContact(id, core.Contact{Name: "Dana Pike", Role: "Seller Attorney", Email: dana.Email})
	s.Clio.AddTask(core.Task{Name: "Later", MatterProviderID: id, DueDate: day("2026-12-30")})
	s.Clio.AddTask(core.Task{Name: "Late", MatterProviderID: id, DueDate: day("2026-12-22"), ProviderStatus: "in_review"})
	s.Clio.AddTask(core.Task{Name: "Another matter's"})

	path := "/v1/matters/" + id
	body := s.want(t, 200, "", testkit.StaffEmail, "GET", path, nil)
	if err := contract.SameShape([]byte(body), "matter.json"); err != nil {
		t.Error(err)
	}
	got := read[matterDetailAnswer](t, s, testkit.StaffEmail, path)
	if got.Number != "1" || len(got.CustomFields) != 1 || got.CustomFields[0] != (customFieldAnswer{"DEAD", "No"}) || len(got.Contacts) != 2 ||
		got.Contacts[0].Role != "Seller Attorney" || !got.Contacts[1].IsClient || got.MoreTasks {
		t.Errorf("the matter: %+v", got)
	}
	if len(got.Tasks) != 2 || got.Tasks[0].Name != "Late" || !got.Tasks[0].Overdue || got.Tasks[0].Status != "in_review" || got.Tasks[1].Overdue {
		t.Errorf("its tasks: %+v", got.Tasks)
	}
	// The page lists the first fifty tasks, and says that Clio has more.
	for range 49 {
		s.Clio.AddTask(core.Task{Name: "One more", MatterProviderID: id, DueDate: day("2026-12-31")})
	}
	if got = read[matterDetailAnswer](t, s, testkit.StaffEmail, path); len(got.Tasks) != 50 || !got.MoreTasks {
		t.Errorf("%d tasks, more %v", len(got.Tasks), got.MoreTasks)
	}
	for _, unknown := range []string{"999999", "x", "0", "-1", "7.5", strings.Repeat("9", 30)} {
		s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", "/v1/matters/"+unknown, nil)
	}
}

func taskNamesOf(tasks []taskAnswer) string {
	var out []string
	for _, t := range tasks {
		out = append(out, t.Name)
	}
	return strings.Join(out, " ")
}

func TestTheViewsOfTheTasks(t *testing.T) {
	s := newSite(t)
	matter := s.Clio.AddMatter(core.Matter{DisplayNumber: "1", Description: "Harlow purchase"})
	for _, task := range []core.Task{
		{Name: "late", DueDate: day("2026-12-22"), MatterProviderID: matter, AssigneeID: "5", AssigneeName: "Jordan"},
		{Name: "working", DueDate: day("2026-12-21"), ProviderStatus: "in_progress"},
		{Name: "today", DueDate: day("2026-12-23")},
		{Name: "done", DueDate: day("2026-12-01"), Complete: true},
		{Name: "review", ProviderStatus: "in_review"},
	} {
		s.Clio.AddTask(task)
	}
	for query, want := range map[string]string{
		"": "review done today working late", "?view=all": "review done today working late", "?view=pending": "late today",
		"?view=in_progress": "working", "?view=completed": "done", "?view=overdue": "working late", "?view=overdue&q=lat": "late",
	} {
		if got := read[tasksAnswer](t, s, testkit.StaffEmail, "/v1/tasks"+query); taskNamesOf(got.Tasks) != want {
			t.Errorf("%q: %s, want %s", query, taskNamesOf(got.Tasks), want)
		}
	}
	all := read[tasksAnswer](t, s, testkit.StaffEmail, "/v1/tasks").Tasks
	if all[1].Overdue || all[1].Status != "complete" || !all[3].Overdue || all[0].Overdue || all[0].ClioURL != nil {
		t.Errorf("the tasks: %+v", all)
	}
	if late := all[4]; late.MatterID != matter || late.MatterNumber != "1" || late.MatterName != "Harlow purchase" || late.Assignee != "Jordan" || late.CreatedAt == nil || late.ClioURL == nil || late.Lexora != nil {
		t.Errorf("a task: %+v", late)
	}
	body := s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/tasks", nil)
	if err := contract.SameShape([]byte(body), "tasks.json"); err != nil {
		t.Error(err)
	}
	for _, query := range []string{"?view=skipped", "?page=0"} {
		s.want(t, 400, `"bad_request"`, testkit.StaffEmail, "GET", "/v1/tasks"+query, nil)
	}
	for range 50 {
		s.Clio.AddTask(core.Task{Name: "more"})
	}
	if got := read[tasksAnswer](t, s, testkit.StaffEmail, "/v1/tasks"); len(got.Tasks) != 50 || !got.HasMore || got.Page != 1 {
		t.Errorf("the first page: %d tasks, more %v", len(got.Tasks), got.HasMore)
	}
	if got := read[tasksAnswer](t, s, testkit.StaffEmail, "/v1/tasks?page=2"); taskNamesOf(got.Tasks) != "review done today working late" || got.HasMore || got.Page != 2 {
		t.Errorf("the second page: %s, more %v", taskNamesOf(got.Tasks), got.HasMore)
	}
	s.Clio.FailNext(1, 422, 0) // an account without advanced tasks
	s.want(t, 409, `"view_not_available"`, testkit.StaffEmail, "GET", "/v1/tasks?view=in_progress", nil)
	s.Clio.FailNext(1, 422, 0)
	s.want(t, 503, `"clio_unavailable"`, testkit.StaffEmail, "GET", "/v1/tasks", nil)
}

// A task is overdue from the first moment of the day after its due date, in New York and not in UTC.
func TestOverdueFollowsTheFirmsDay(t *testing.T) {
	s := newSite(t)
	s.Clio.AddTask(core.Task{Name: "due", DueDate: day("2026-12-23")})
	for _, c := range []struct {
		at   time.Time
		want bool
	}{
		{time.Date(2026, 12, 24, 4, 59, 59, 0, time.UTC), false}, // 11:59:59 PM on the 23rd in New York
		{time.Date(2026, 12, 24, 5, 0, 0, 0, time.UTC), true},
	} {
		s.Clock.Advance(c.at.Sub(s.Clock.Now()))
		if got := read[tasksAnswer](t, s, testkit.StaffEmail, "/v1/tasks").Tasks[0].Overdue; got != c.want {
			t.Errorf("at %s: %v", c.at, got)
		}
		if got := len(read[tasksAnswer](t, s, testkit.StaffEmail, "/v1/tasks?view=overdue").Tasks) == 1; got != c.want {
			t.Errorf("the overdue view at %s: %v", c.at, got)
		}
	}
}

func TestTheClioScreensAreOneFirms(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	for _, path := range []string{"/v1/matters", "/v1/matters/" + s.matter, "/v1/tasks", "/v1/tasks?view=overdue"} {
		if status, _ := s.call(t, testkit.StaffEmail, "GET", path, nil); status != 200 {
			t.Errorf("%s as staff: %d", path, status)
		}
		if answer := s.want(t, 503, `"clio_unavailable"`, otherAdmin, "GET", path, nil); !strings.Contains(answer, "Connections page") || strings.Contains(answer, "2026-0377") {
			t.Errorf("%s for the other firm: %s", path, answer)
		}
	}
	s.want(t, 401, `"not_signed_in"`, "", "GET", "/v1/matters", nil)
}

func TestWhenClioCannotBeRead(t *testing.T) {
	s := newSite(t)
	id := s.Clio.AddMatter(core.Matter{DisplayNumber: "Private number", Description: "Private words"})
	for _, path := range []string{"/v1/matters", "/v1/matters/" + id, "/v1/tasks"} {
		s.Clio.SetRevoked(true)
		s.want(t, 503, "An administrator can connect it on the Connections page.", testkit.StaffEmail, "GET", path, nil)
		s.Clio.SetRevoked(false)
		s.Clio.FailNext(1, 429, 30*time.Second)
		s.want(t, 503, "Try again in a minute.", testkit.StaffEmail, "GET", path, nil)
		s.Clio.FailNext(1, 500, 0)
		s.want(t, 503, "Clio could not be reached. Try again in a moment.", testkit.StaffEmail, "GET", path, nil)
		s.Clio.Forbid("matters", "tasks")
		s.want(t, 503, "lacks a permission", testkit.StaffEmail, "GET", path, nil)
		s.Clio.Forbid()
	}
	if strings.Contains(s.log.String(), "Private") {
		t.Error("text from Clio is in the log")
	}
}

// What Lexora did with a task stands beside Clio's status and never changes it. A staff member
// who is limited to other mailboxes is not told (DECISIONS.md 11.6).
func TestTheLexoraNoteOfATask(t *testing.T) {
	s := newSite(t)
	matter := s.Clio.AddMatter(core.Matter{DisplayNumber: "1", Description: "Harlow purchase"})
	add := func(name, status string) string {
		return s.Clio.AddTask(core.Task{Name: name, ProviderStatus: status, DueDate: day("2026-12-22"), MatterProviderID: matter})
	}
	followed, left, unknown, complete := add("followed", "in_review"), add("left out", "pending"), add("unknown", "pending"), add("done", "complete")
	s.exec(t, "insert into daily_runs (firm_id, run_date) values ($1, '2026-12-21')", s.FirmID)
	check, err := json.Marshal(core.DailyReport{Date: core.MustDate("2026-12-23"), Exceptions: []core.ReportException{
		{Kind: "excluded_matter", Matter: "1 · Harlow purchase", Task: "left out", Detail: "Skipped: the matter is closed.", MailboxID: s.MailboxID},
		{Kind: "excluded_matter", Matter: "2 · Another", Task: "unknown", Detail: "Skipped: the matter is closed.", MailboxID: s.MailboxID},
		{Kind: "excluded_matter", Matter: "1 · Harlow purchase", Task: "done", Detail: "Skipped: the matter is closed.", MailboxID: s.MailboxID}}})
	if err != nil {
		t.Fatal(err)
	}
	s.exec(t, "insert into daily_runs (firm_id, run_date, collected) values ($1, '2026-12-23', $2)", s.FirmID, check)
	group := func(runDate, status, person string, outcome *core.DailyReport, mailbox any, tasks ...string) {
		var body []byte
		if outcome != nil {
			outcome.Date = core.MustDate(runDate)
			if body, err = json.Marshal(outcome); err != nil {
				t.Fatal(err)
			}
		}
		s.exec(t, `insert into follow_up_groups (firm_id, daily_run_id, position, provider_matter_id, person_key, person, provider_task_ids, status, outcome, integration_id)
			select firm_id, id, (select count(*) from follow_up_groups), $3, $4, '{}', $5, $6, $7, $8 from daily_runs where firm_id = $1 and run_date = $2`,
			s.FirmID, runDate, matter, person, tasks, status, body, mailbox)
	}
	group("2026-12-21", "done", "a", &core.DailyReport{Reminders: []core.ReportReminder{{ReminderDay: 1, Of: 3}}}, s.MailboxID, followed)
	group("2026-12-23", "done", "a", &core.DailyReport{Counts: core.ReportCounts{FollowUpsKept: 1}, Reminders: []core.ReportReminder{{ReminderDay: 2, Of: 3}}}, s.MailboxID, followed)

	notes := func(email string) map[string]*lexoraNote {
		t.Helper()
		out := map[string]*lexoraNote{}
		for _, task := range read[tasksAnswer](t, s, email, "/v1/tasks").Tasks {
			out[task.ID] = task.Lexora
			if want := map[string]string{followed: "in_review", left: "pending", unknown: "pending", complete: "complete"}[task.ID]; task.Status != want {
				t.Errorf("%s: status %q, want Clio's %q", task.Name, task.Status, want)
			}
		}
		return out
	}
	got := notes(testkit.StaffEmail)
	if n := got[followed]; n == nil || n.Text != "Reminder 2 of 3 drafted in Gmail." || n.On != core.MustDate("2026-12-23") {
		t.Errorf("followed: %+v", n)
	}
	if n := got[left]; n == nil || n.Text != "Skipped: the matter is closed." {
		t.Errorf("left out: %+v", n)
	}
	if got[unknown] != nil || got[complete] != nil {
		t.Errorf("a note without a record: %+v %+v", got[unknown], got[complete])
	}
	// Skipped by Lexora is not completed.
	if done := read[tasksAnswer](t, s, testkit.StaffEmail, "/v1/tasks?view=completed").Tasks; taskNamesOf(done) != "done" {
		t.Errorf("completed: %s", taskNamesOf(done))
	}

	s.exec(t, "update users set all_mailboxes = false where id = $1", s.StaffID)
	for id, n := range notes(testkit.StaffEmail) {
		if n != nil {
			t.Errorf("a limited person is told about %s: %+v", id, n)
		}
	}
	if notes(testkit.AdminEmail)[followed] == nil {
		t.Error("an administrator is not told")
	}
}

func TestWhatLexoraDid(t *testing.T) {
	exception := func(kind, detail string) *core.DailyReport {
		return &core.DailyReport{Exceptions: []core.ReportException{{Kind: kind, Detail: detail}}}
	}
	reminder := []core.ReportReminder{{ReminderDay: 1, Sent: true}}
	for _, c := range []struct {
		did             *core.DailyReport
		complete, today bool
		want            string
	}{
		{nil, false, true, "Waiting for today's check."},
		{nil, false, false, "Not processed: the day ended before the check."},
		{&core.DailyReport{Reminders: reminder}, false, true, "Reminder 1 of 3 sent."}, // from before the number could be chosen
		{&core.DailyReport{Reminders: reminder, Responses: []core.ReportResponse{{}}}, false, true, "The person has replied."},
		{&core.DailyReport{Responses: []core.ReportResponse{{NeedsStaffAction: true}}}, false, true, "An email came in that staff must look at."},
		{&core.DailyReport{CallTasks: []core.ReportCallTask{{State: "proposed"}}}, false, true, "A call task was proposed in Review."},
		{&core.DailyReport{CallTasks: []core.ReportCallTask{{State: "created"}}}, false, true, "A call task was created in Clio."},
		{&core.DailyReport{CallTasks: []core.ReportCallTask{{State: "already_open"}}}, false, true, "A call task was already open in Clio."},
		{&core.DailyReport{StaffEngaged: []core.ReportEngagement{{}}}, false, true, "No reminder: staff were already in touch."},
		// Of two tasks one was moved on. The reminder is the other one's.
		{&core.DailyReport{Counts: core.ReportCounts{FollowUpsKept: 1, FollowUpsSkipped: 1}, Reminders: reminder}, true, true, "Skipped: the task was completed, moved or changed in Clio."},
		{&core.DailyReport{Counts: core.ReportCounts{FollowUpsKept: 1, FollowUpsSkipped: 1}, Reminders: reminder}, false, true, "Reminder 1 of 3 sent."},
		{&core.DailyReport{Counts: core.ReportCounts{FollowUpsSkipped: 1}, StaffEngaged: []core.ReportEngagement{{}}}, false, true, "Skipped: the task was completed, moved or changed in Clio."},
		{exception("excluded_matter", "Skipped: the matter is closed."), false, true, "Skipped: the matter is closed."},
		{exception("integration_error", "Not processed: Gmail is down."), false, true, "Not processed: Gmail is down."},
		{exception("integration_error", "x"), false, true, "Not processed: the AI could not judge the conversation. A person must look at it."},
		{exception("no_thread", "x"), false, true, "Not processed: no email conversation could be used. A person must look at it."},
		{exception("person_unclear", "x"), false, true, "Not processed: it is unclear who the task is about. A person must look at it."},
		{exception("missing_clio_data", "x"), false, true, "Not processed: something in Clio is missing or unclear. A person must look at it."},
		{&core.DailyReport{}, false, true, ""},
	} {
		if got := whatLexoraDid(c.did, c.complete, c.today); got != c.want {
			t.Errorf("%+v: %q, want %q", c.did, got, c.want)
		}
	}
}
