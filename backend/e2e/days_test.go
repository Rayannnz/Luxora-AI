package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
)

// PRD section 6A, steps 7 to 9, lived through and not seeded: staff send each reminder and move
// the task on, one draft stays unsent for a day, and then a call takes the reminders' place.
func TestFromTheFirstReminderToTheCall(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp("2026-12-18", "2026-0101", omar, "payoff letter", 1) // asked for on Thursday the 17th
	s.at("2026-12-18 08:00")
	s.stop = s.start()
	remindedOn := func(day string, number int) gmailfake.Draft {
		t.Helper()
		s.at(day + " 09:00")
		s.pass(0)
		if r := o.reportOf(day); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != number || len(r.CallTasks) != 0 {
			t.Fatalf("%s: %+v; want reminder day %d", day, r, number)
		}
		if n := len(o.drafts()); n != 1 {
			t.Fatalf("%s: %d drafts, want 1", day, n)
		}
		return o.draftIn(f.thread, taskLabel)
	}
	moveTo := func(day string) { o.task(f.task, f.matter, f.name, core.MustDate(day)) }
	send := func(d gmailfake.Draft) {
		s.world.Clock.Advance(2 * time.Hour)
		o.sends(f.thread, omar, d.Body, d.ID)
	}
	send(remindedOn("2026-12-18", 1)) // Friday
	moveTo("2026-12-21")
	send(remindedOn("2026-12-21", 2))
	moveTo("2026-12-22")
	remindedOn("2026-12-22", 3) // nobody sends it, so Tuesday is no reminder day
	moveTo(wednesday)
	send(remindedOn(wednesday, 3)) // the draft of Tuesday, and no second one
	moveTo("2026-12-24")

	s.at("2026-12-24 09:00")
	s.pass(0)
	r := o.report()
	if len(r.Reminders) != 0 || len(o.drafts()) != 0 || len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" {
		t.Fatalf("after three reminder days: %d drafts, %+v", len(o.drafts()), r)
	}
	o.decide(r.CallTasks[0].ReviewID, map[string]string{"action": "approve"})
	s.settle()
	created := o.clio.CreatedTasks()
	if len(created) != 1 || created[0].DueDate == nil || created[0].DueDate.String() != "2026-12-25" {
		t.Fatalf("tasks in Clio: %+v", created)
	}
	for _, want := range []string{"Dec 18, 2026", "Dec 21, 2026", "Dec 23, 2026"} {
		if !strings.Contains(created[0].Description, want) {
			t.Errorf("the call task does not name the reminder of %s: %s", want, created[0].Description)
		}
	}
	if strings.Contains(created[0].Description, "Dec 22") {
		t.Errorf("the call task counts a draft nobody sent: %s", created[0].Description)
	}

	// The next working day: no fourth reminder, and no second call task while one is open.
	moveTo("2026-12-28")
	s.at("2026-12-28 09:00")
	s.pass(0)
	if r := o.report(); len(r.Reminders) != 0 || len(o.drafts()) != 0 || len(o.items()) != 0 || len(r.CallTasks) != 1 || r.CallTasks[0].State == "proposed" {
		t.Errorf("the day after: %d drafts, items %+v, report %+v", len(o.drafts()), o.items(), r)
	}
	// Omar answers at last. That is a response, and the count of reminders is over.
	s.at("2026-12-28 11:00")
	o.receives(f.thread, omar, "The payoff letter is attached.")
	s.pass(time.Minute)
	if r := o.report(); len(r.Responses) != 1 || len(r.Reminders) != 0 || len(o.clio.CreatedTasks()) != 1 {
		t.Errorf("after the answer: %d tasks in Clio, report %+v", len(o.clio.CreatedTasks()), r)
	}
	o.draftIn(f.thread, mailLabel)
}

func workingDays(timezone, closes string, days ...string) map[string]any {
	return map[string]any{"timezone": timezone, "opensAt": "09:00", "closesAt": closes, "days": days}
}

// An administrator closes the firm on Thursdays. The rest of the product keeps to it: a call is
// due on Friday, and what came on Wednesday evening waits through the whole of Thursday.
func TestADayOnWhichTheFirmIsClosed(t *testing.T) {
	s, o := newSystem(t)
	o.followUp(wednesday, "2026-0101", tomas, "survey", 8, 7, 2, 1)
	o.openMatter("2026-0102", marcus)
	s.want(204, "", o.admin, "PUT", "/v1/settings/business-hours", workingDays("America/New_York", "19:00", "mon", "tue", "wed", "fri"))
	s.begin(wednesday + " 09:00")
	proposal := o.onlyItem("clio_change").ID

	s.at(wednesday + " 20:00")
	o.decide(proposal, map[string]string{"action": "approve"})
	email := o.mailbox.AddThread()
	o.receives(email, marcus, "When do we close?")
	for _, closed := range []string{wednesday + " 20:01", "2026-12-24 14:00", "2026-12-25 08:59"} {
		s.at(closed)
		s.insertTick()
		s.rest()
		if d, n := len(o.drafts()), len(o.clio.CreatedTasks()); d != 0 || n != 0 {
			t.Fatalf("at %s the firm is closed: %d drafts, %d tasks in Clio", closed, d, n)
		}
	}
	s.want(404, "no_report", o.staff, "GET", "/v1/daily-report?date=2026-12-24", nil)

	s.at("2026-12-25 09:00")
	s.pass(0)
	o.draftIn(email, mailLabel)
	if created := o.clio.CreatedTasks(); len(created) != 1 || created[0].DueDate.String() != "2026-12-25" {
		t.Errorf("tasks in Clio: %+v; want one, due on the next day the firm works", created)
	}
}

// The two Sundays on which New York changes its clocks, for a firm that works on Sundays. It
// opens and closes by the clock on its wall.
func TestTheDaysOnWhichTheClocksChange(t *testing.T) {
	for name, c := range map[string]struct {
		friday, saturday, sunday, monday string
		opensUTC, closesUTC              string
	}{
		"forward": {"2026-03-06", "2026-03-07", "2026-03-08", "2026-03-09", "2026-03-08T13:00:00Z", "2026-03-08T23:00:00Z"},
		"back":    {"2026-10-30", "2026-10-31", "2026-11-01", "2026-11-02", "2026-11-01T14:00:00Z", "2026-11-02T00:00:00Z"},
	} {
		t.Run(name, func(t *testing.T) {
			s, o := newSystem(t)
			s.world.Clock.Advance(moment(t, c.friday+" 08:00").Sub(s.world.Clock.Now())) // also back to March
			s.want(204, "", o.admin, "PUT", "/v1/settings/business-hours", workingDays("America/New_York", "19:00", "mon", "tue", "wed", "thu", "fri", "sun"))
			f := o.followUp(c.sunday, "2026-0101", dana, "signed contract", 3)
			o.openMatter("2026-0102", marcus)
			s.begin(c.friday + " 18:00")
			// Late on Saturday staff write by hand. In UTC that is already Sunday.
			s.at(c.saturday + " 23:30")
			o.mailbox.AddMessage(f.thread, gmailfake.Message{From: o.address, To: []core.Address{address(dana)}, Subject: "2026-0101 closing",
				Text: "Any news of the signed contract?", Labels: []string{"SENT"}})
			night := o.mailbox.AddThread()
			o.receives(night, marcus, "When do we close?")
			until := func(utc string) time.Duration {
				at, err := time.Parse(time.RFC3339, utc)
				if err != nil {
					t.Fatal(err)
				}
				return at.Sub(s.world.Clock.Now())
			}

			s.world.Clock.Advance(until(c.opensUTC) - time.Minute)
			s.insertTick()
			s.rest()
			if n := len(o.drafts()); n != 0 {
				t.Fatalf("%d drafts a minute before nine", n)
			}
			s.pass(time.Minute)
			o.draftIn(night, mailLabel)
			o.draftIn(f.thread, taskLabel)
			if r := o.reportOf(c.sunday); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 {
				t.Errorf("Sunday's report: %+v; want Saturday counted as the first reminder day", r)
			}

			s.world.Clock.Advance(until(c.closesUTC) - time.Minute)
			last := o.mailbox.AddThread()
			o.receives(last, marcus, "And at what time?")
			s.pass(0)
			o.draftIn(last, mailLabel)
			s.world.Clock.Advance(time.Minute)
			late := o.mailbox.AddThread()
			o.receives(late, marcus, "And where?")
			s.insertTick()
			s.rest()
			if n := len(o.drafts()); n != 3 {
				t.Errorf("%d drafts at seven, want the 3 from before", n)
			}
			s.at(c.monday + " 09:00")
			s.pass(0)
			o.draftIn(late, mailLabel)
		})
	}
}

// A firm in Honolulu beside one in New York, five hours apart, with the same mail at the same
// moments. Each keeps its own hours and counts its own days.
func TestAFirmInAnotherTimezone(t *testing.T) {
	s, york := newSystem(t)
	hawaii := s.secondOffice()
	s.want(204, "", hawaii.admin, "PUT", "/v1/settings/business-hours", workingDays("Pacific/Honolulu", "19:00", "mon", "tue", "wed", "thu", "fri"))
	both := []*office{york, hawaii}
	followUps, morning, evening := map[*office]followUp{}, map[*office]string{}, map[*office]string{}
	for _, o := range both {
		f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2) // 10:00 on Monday in New York
		// 2:00 on Tuesday in New York is 21:00 on Monday in Honolulu: a second day here, the same one there.
		o.mailbox.AddMessage(f.thread, gmailfake.Message{From: o.address, To: []core.Address{address(dana)}, Subject: "2026-0101 closing",
			Text: "Any news of the signed contract?", Labels: []string{"SENT"}, SentAt: moment(t, "2026-12-22 02:00")})
		followUps[o] = f
		o.openMatter("2026-0102", marcus)
	}
	emails := func(into map[*office]string) {
		for _, o := range both {
			into[o] = o.mailbox.AddThread()
			o.receives(into[o], marcus, "When do we close?")
		}
	}
	tick := func(at string) { s.at(at); s.insertTick(); s.rest() }
	has := func(o *office, thread string) bool {
		return slices.ContainsFunc(o.drafts(), func(d gmailfake.Draft) bool { return d.ThreadID == thread })
	}
	s.begin("2026-12-22 14:00") // nine in Honolulu: both are open and learn the firm's matters

	tick(wednesday + " 09:00")
	if r := york.reportOf(wednesday); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 {
		t.Errorf("New York at nine: %+v", r)
	}
	s.at(wednesday + " 10:00")
	emails(morning)
	tick(wednesday + " 13:59")
	if !has(york, morning[york]) || len(hawaii.drafts()) != 0 {
		t.Errorf("before nine in Honolulu: answered in New York %t, %d drafts in Honolulu", has(york, morning[york]), len(hawaii.drafts()))
	}
	s.want(404, "no_report", hawaii.staff, "GET", "/v1/daily-report?date="+wednesday, nil)

	tick(wednesday + " 14:00")
	if r := hawaii.reportOf(wednesday); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 1 || !has(hawaii, morning[hawaii]) {
		t.Errorf("Honolulu at nine: %+v", r)
	}

	// Eight in the evening in New York. Dana answers both firms, and Marcus writes again.
	s.at(wednesday + " 20:00")
	emails(evening)
	for _, o := range both {
		o.receives(followUps[o].thread, dana, "The signed contract is attached.")
	}
	tick(wednesday + " 20:01")
	hawaii.draftIn(followUps[hawaii].thread, mailLabel)
	if r := hawaii.reportOf(wednesday); len(r.Responses) != 1 || len(r.Reminders) != 0 || !has(hawaii, evening[hawaii]) {
		t.Errorf("Honolulu in the afternoon: %+v", r)
	}
	if r := york.reportOf(wednesday); len(r.Responses) != 0 || len(r.Reminders) != 1 || has(york, evening[york]) || len(york.drafts()) != 2 {
		t.Errorf("New York after closing: %d drafts, %+v", len(york.drafts()), r)
	}
	// New York has gone home, and the monitor in Honolulu still looks at Clio every quarter of an hour.
	added := hawaii.followUp(wednesday, "2026-0103", priya, "title report", 2)
	tick(wednesday + " 20:16")
	hawaii.draftIn(added.thread, taskLabel)

	tick("2026-12-24 09:00")
	york.draftIn(followUps[york].thread, mailLabel)
	if r := york.reportOf("2026-12-24"); len(r.Responses) != 1 || len(r.Reminders) != 0 || !has(york, evening[york]) {
		t.Errorf("New York the next morning: %+v", r)
	}
	s.want(404, "no_report", hawaii.staff, "GET", "/v1/daily-report?date=2026-12-24", nil)
}

// PRD section 11: settings change while work waits. An email waits for the morning, and in the
// evening an administrator changes the AI provider, the sign-off line and the instructions.
func TestSettingsChangedWhileAnEmailWaits(t *testing.T) {
	s, o := newSystem(t)
	o.openMatter("2026-0101", marcus)
	s.begin(wednesday + " 18:00")
	s.at(wednesday + " 20:00")
	email := o.mailbox.AddThread()
	o.receives(email, marcus, "When do we close?")
	s.insertTick()
	s.rest()

	cloud := aifake.New()
	_, url := newDoor(t, cloud)
	o.signOff, o.footer = "Example Law Evening Desk", "A new footer."
	changes := []struct {
		method, path string
		body         any
	}{
		{"PUT", "/v1/settings/ai", map[string]any{"provider": "openai", "endpoint": url + "/v1", "model": "cloud-model",
			"apiKey": "sk-invented", "timeoutSeconds": 30, "contextTokens": 16384, "concurrentJobs": 1}},
		{"PUT", "/v1/settings/email-format", map[string]any{"signOffLine": o.signOff, "footer": o.footer, "followUpTaskRule": "follow up", "reminderDays": 3}},
		{"POST", "/v1/instructions", map[string]string{"text": "NEW-INSTRUCTIONS: be brief."}},
		{"POST", "/v1/instructions/v2/activate", nil},
	}
	for _, c := range changes {
		s.want(403, "administrators_only", o.staff, c.method, c.path, c.body)
		s.want(204, "", o.admin, c.method, c.path, c.body)
	}

	s.at("2026-12-24 09:00")
	s.pass(0)
	o.draftIn(email, mailLabel) // o.drafts checks the new sign-off line and footer
	asked := cloud.Requests()
	if len(o.ai.Requests()) != 0 || len(asked) != 1 || asked[0].Model != "cloud-model" || !strings.Contains(asked[0].Body, "NEW-INSTRUCTIONS") {
		t.Errorf("%d questions to the old provider, and to the new one %+v", len(o.ai.Requests()), asked)
	}
}

// PRD FR-10 and Workflow B, step 4: what came out of hours is handled at the next permitted
// window. An administrator moves the closing time, and that window is now.
func TestLongerHoursReleaseWhatWaits(t *testing.T) {
	s, o := newSystem(t)
	o.openMatter("2026-0101", marcus)
	o.openMatter("2026-0102", ines)
	s.begin(wednesday + " 18:00")
	s.at(wednesday + " 19:30")
	email := o.mailbox.AddThread()
	o.receives(email, marcus, "When do we close?")
	s.insertTick()
	s.world.WaitForJobs(t)
	if n := len(o.drafts()); n != 0 {
		t.Fatalf("%d drafts after closing", n)
	}

	s.want(204, "", o.admin, "PUT", "/v1/settings/business-hours", workingDays("America/New_York", "21:00", "mon", "tue", "wed", "thu", "fri"))
	later := o.mailbox.AddThread()
	o.receives(later, ines, "And where?")
	for range 3 { // three minutes, without waking what sleeps until tomorrow
		s.world.Clock.Advance(time.Minute)
		s.insertTick()
		s.world.WaitForJobs(t)
	}
	o.draftIn(later, mailLabel) // the firm is open
	o.draftIn(email, mailLabel)
}
