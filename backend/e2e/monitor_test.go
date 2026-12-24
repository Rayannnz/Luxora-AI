package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
)

// A whole working day of the follow-up monitor: it starts by itself at nine, the report shows
// every kind of result, and an approved call task ends up in Clio once.
func TestADayWithTheMonitor(t *testing.T) {
	s, o := newSystem(t)
	reminded := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2, 1)
	replied := o.followUp(wednesday, "2026-0102", priya, "title report", 5)
	o.mailbox.AddMessage(replied.thread, letterFrom(o, priya, "The title report is attached.", "2026-12-22 15:00"))
	engaged := o.followUp(wednesday, "2026-0103", tomas, "survey", 2)
	o.clio.AddNote(engaged.matter, core.Note{Subject: "Called Tomas", Date: core.MustDate(wednesday)})
	dead := o.followUp(wednesday, "2026-0104", helen, "deed", 2)
	o.clio.AddMatter(core.Matter{ProviderID: dead.matter, DisplayNumber: "2026-0104", CustomFields: []core.CustomField{{Name: "DEAD", Value: "Yes"}}})
	silent := o.followUp(wednesday, "2026-0105", omar, "payoff letter", 8, 7, 2, 1)

	// Before nine there is a tick every minute, and nothing to report.
	s.at(wednesday + " 08:59")
	s.stop = s.start()
	s.insertTick()
	s.settle()
	s.want(404, "no_report", o.staff, "GET", "/v1/daily-report", nil)
	if n := len(o.drafts()); n != 0 {
		t.Errorf("%d drafts before the firm opened", n)
	}

	// At nine the same tick starts the first look. While the AI thinks, the report says how much
	// is still being looked at.
	arrived, release := o.aiDoor.hold()
	s.at(wednesday + " 09:00")
	s.insertTick()
	s.waitFor("a question to the AI", arrived)
	s.eventually("a report that is still being worked on", func() bool {
		status, _ := s.call(o.staff, "GET", "/v1/daily-report", nil)
		return status == 200 && o.report().Checking > 0
	})
	release()
	s.settle()

	r := o.report()
	if r.Checking != 0 || r.Date.String() != wednesday || r.CheckedAt.Before(moment(t, wednesday+" 09:00")) || len(r.Errors) != 0 {
		t.Errorf("the finished report: %+v", r)
	}
	if len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 || r.Reminders[0].Label != core.LabelTaskDraft || !strings.HasPrefix(r.Reminders[0].Person, "Dana Pike") {
		t.Errorf("reminders: %+v", r.Reminders)
	}
	o.draftIn(reminded.thread, taskLabel)
	if len(r.Responses) != 1 || !strings.HasPrefix(r.Responses[0].Person, "Priya Nair") {
		t.Errorf("responses: %+v", r.Responses)
	}
	if len(r.StaffEngaged) != 1 || !strings.HasPrefix(r.StaffEngaged[0].Person, "Tomas Varga") {
		t.Errorf("staff engaged: %+v", r.StaffEngaged)
	}
	if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "excluded_matter" || !strings.HasPrefix(r.Exceptions[0].Matter, "2026-0104") {
		t.Errorf("exceptions: %+v", r.Exceptions)
	}
	if len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || r.CallTasks[0].Title != "Call Omar Reyes - payoff letter" {
		t.Fatalf("call tasks: %+v", r.CallTasks)
	}
	if n := len(o.drafts()); n != 1 {
		t.Errorf("%d drafts, want the one reminder", n)
	}

	// A staff member approves the call task. A second click is refused.
	proposal := r.CallTasks[0].ReviewID
	if i := o.item(proposal); i.Kind != "clio_change" || i.ProposedChange == nil || len(o.clio.CreatedTasks()) != 0 {
		t.Errorf("the proposal: %+v, with %d tasks created before anybody approved", i, len(o.clio.CreatedTasks()))
	}
	o.decide(proposal, map[string]string{"action": "approve"})
	s.want(409, "already_decided", o.staff, "POST", "/v1/review-items/"+proposal+"/decision", map[string]string{"action": "approve"})
	s.settle()
	s.pass(15 * time.Minute)
	created := o.clio.CreatedTasks()
	if len(created) != 1 {
		t.Fatalf("%d tasks in Clio, want 1", len(created))
	}
	if c := created[0]; c.Name != "Call Omar Reyes - payoff letter" || c.Priority != "High" || c.MatterProviderID != silent.matter ||
		c.DueDate == nil || c.DueDate.String() != "2026-12-24" || c.AssigneeID != "5" {
		t.Errorf("the call task: %+v", c)
	}

	// The audit log tells it in order, and says who approved.
	o.wantStory("gmail.create_draft", "followup.first_check", "approval.approved", "clio.create_task")
	for _, e := range o.story() {
		if (e.Event == "approval.approved" || e.Event == "clio.create_task") && e.Actor != o.staff {
			t.Errorf("%s names %q, want the person who approved", e.Event, e.Actor)
		}
		if e.Event == "gmail.create_draft" && !strings.Contains(e.Details, "Instructions version 1, model stand-in") {
			t.Errorf("the reminder's record does not say what wrote it: %+v", e)
		}
	}
	if jobs := o.failedJobs(); len(jobs) != 0 {
		t.Errorf("failed jobs: %+v", jobs)
	}
}

// PRD FR-12: the report always shows the state of the day so far, with the call tasks "created
// or proposed".
//
// This test found a fault on 24 December 2026, which is fixed: the report went on saying
// "proposed" after the task was in Clio, because carrying out an approval (internal/review) did
// not tell the monitor.
func TestTheReportShowsThatTheCallTaskWasCreated(t *testing.T) {
	s, o := newSystem(t)
	o.followUp(wednesday, "2026-0105", omar, "payoff letter", 8, 7, 2, 1)
	s.begin(wednesday + " 09:00")
	calls := o.report().CallTasks
	if len(calls) != 1 || calls[0].State != "proposed" {
		t.Fatalf("call tasks: %+v", calls)
	}
	o.decide(calls[0].ReviewID, map[string]string{"action": "approve"})
	s.settle()
	s.pass(15 * time.Minute)
	if len(o.clio.CreatedTasks()) != 1 {
		t.Fatal("the task was not created")
	}
	if calls = o.report().CallTasks; len(calls) != 1 || calls[0].State == "proposed" {
		t.Errorf("the task is in Clio and the report still says: %+v", calls)
	}
}

// wantStory checks that these events are in the audit log in this order, whatever is between.
func (o *office) wantStory(events ...string) {
	o.t.Helper()
	var all []string
	rest := events
	for _, e := range o.story() {
		all = append(all, e.Event)
		if len(rest) > 0 && e.Event == rest[0] {
			rest = rest[1:]
		}
	}
	if len(rest) > 0 {
		o.t.Errorf("the audit log is %q, want in this order %q", all, events)
	}
}

func TestATaskThatFallsDueLaterIsPickedUpAtTheNextLook(t *testing.T) {
	s, o := newSystem(t)
	s.begin(wednesday + " 10:00")
	if r := o.report(); r.Counts.TasksRetrieved != 0 || len(r.Reminders) != 0 {
		t.Errorf("a day without tasks: %+v", r)
	}
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.pass(5 * time.Minute)
	if n := len(o.drafts()); n != 0 {
		t.Errorf("%d drafts before the next look was due", n)
	}
	s.pass(10 * time.Minute)
	if r := o.report(); len(r.Reminders) != 1 {
		t.Errorf("a quarter of an hour on: %+v", r)
	}
	o.draftIn(f.thread, taskLabel)
}

func TestAFollowUpThatDidNotChangeIsNotAnalysedAgain(t *testing.T) {
	s, o := newSystem(t)
	first := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.begin(wednesday + " 09:00")
	if n := len(o.ai.Requests()); n != 1 {
		t.Fatalf("%d questions to the AI at the first look", n)
	}
	before := o.report()
	for range 3 {
		s.pass(15 * time.Minute)
	}
	if n := len(o.ai.Requests()); n != 1 {
		t.Errorf("%d questions to the AI after three more looks", n)
	}
	if r := o.report(); !r.CheckedAt.After(before.CheckedAt) || len(r.Reminders) != 1 {
		t.Errorf("the report was not brought up to date: %+v", r)
	}
	// Another follow-up is analysed, and that one still is not.
	second := o.followUp(wednesday, "2026-0102", priya, "title report", 1)
	s.pass(15 * time.Minute)
	if n := len(o.ai.Requests()); n != 2 {
		t.Errorf("%d questions to the AI after a second follow-up, want 2", n)
	}
	o.draftIn(first.thread, taskLabel)
	o.draftIn(second.thread, taskLabel)
}

func TestACorrectionInClioIsPickedUpAtTheNextLook(t *testing.T) {
	s, o := newSystem(t)
	// One matter is marked dead by mistake, and one task does not say who must answer.
	dead := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	o.clio.AddMatter(core.Matter{ProviderID: dead.matter, DisplayNumber: "2026-0101", CustomFields: []core.CustomField{{Name: "DEAD", Value: "Yes"}}})
	unnamed := o.followUp(wednesday, "2026-0102", priya, "title report", 2)
	o.task(unnamed.task, unnamed.matter, "Follow up re: title report", core.MustDate(wednesday))

	s.begin(wednesday + " 09:00")
	kinds := func(r core.DailyReport) (out []string) {
		for _, e := range r.Exceptions {
			out = append(out, e.Kind)
		}
		slices.Sort(out)
		return out
	}
	if r := o.report(); !slices.Equal(kinds(r), []string{"excluded_matter", "person_unclear"}) || len(r.Reminders) != 0 || len(o.drafts()) != 0 {
		t.Fatalf("first look: %+v", r)
	}
	if i := o.onlyItem("manual"); *i.Task != "Follow up re: title report" {
		t.Errorf("the item for a person: %+v", i)
	}

	// Staff correct a custom field and a task's name.
	o.clio.AddMatter(core.Matter{ProviderID: dead.matter, DisplayNumber: "2026-0101", CustomFields: []core.CustomField{{Name: "DEAD", Value: "No"}}})
	o.task(unnamed.task, unnamed.matter, unnamed.name, core.MustDate(wednesday))
	s.pass(15 * time.Minute)
	if r := o.report(); len(r.Exceptions) != 0 || len(r.Reminders) != 2 {
		t.Errorf("after the corrections: %+v", r)
	}
	o.draftIn(dead.thread, taskLabel)
	o.draftIn(unnamed.thread, taskLabel)
}

// The person answers during the day, before staff have sent the reminder or approved the call.
func TestAReplyToAFollowUp(t *testing.T) {
	s, o := newSystem(t)
	reminded := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	called := o.followUp(wednesday, "2026-0102", tomas, "survey", 8, 7, 2, 1)
	s.begin(wednesday + " 09:00")
	o.draftIn(reminded.thread, taskLabel)
	proposal := o.onlyItem("clio_change")

	s.at(wednesday + " 10:00")
	fromDana := o.receives(reminded.thread, dana, "The signed contract is attached.")
	fromTomas := o.receives(called.thread, tomas, "The survey is attached.")
	s.pass(time.Minute)

	// The reminder and the proposal are gone, and the report says why.
	r := o.report()
	if len(r.Responses) != 2 || len(r.Reminders) != 0 || len(r.CallTasks) != 0 || len(r.Errors) != 0 {
		t.Errorf("after the replies: %+v", r)
	}
	for _, i := range o.items() {
		if i.Kind == "clio_change" {
			t.Errorf("the call task is still proposed: %+v", i)
		}
	}
	s.want(409, "already_decided", o.staff, "POST", "/v1/review-items/"+proposal.ID+"/decision", map[string]string{"action": "approve"})
	s.settle()
	if n := len(o.clio.CreatedTasks()); n != 0 {
		t.Errorf("%d call tasks for a person who has answered", n)
	}
	// In each conversation, the one draft now answers the reply.
	for thread, message := range map[string]string{reminded.thread: fromDana, called.thread: fromTomas} {
		if d := o.draftIn(thread, mailLabel); !strings.Contains(d.InReplyTo, message) {
			t.Errorf("the draft answers %s, want the reply %s", d.InReplyTo, message)
		}
	}
	o.wantStory("gmail.create_draft", "gmail.delete_draft")
	o.wantStory("review.queued", "review.superseded")
}

func TestAReplyLeavesADraftThatAPersonChanged(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.begin(wednesday + " 09:00")
	o.personEdits(o.draftIn(f.thread, taskLabel), "In my own words: where is the contract?")

	o.receives(f.thread, dana, "The signed contract is attached.")
	s.pass(5 * time.Minute)
	own := 0
	for _, d := range o.drafts() {
		if strings.Contains(d.Body, "In my own words") {
			own++
		}
	}
	if n := len(o.drafts()); own != 1 || n != 2 {
		t.Errorf("%d drafts, %d of them the person's; want theirs and the answer to the reply", n, own)
	}
	if r := o.report(); len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction {
		t.Errorf("the report: %+v", r)
	}
	if !slices.ContainsFunc(o.items(), func(i reviewItem) bool { return strings.Contains(i.Reason, "left in place") }) {
		t.Errorf("nobody is told about the draft that was left: %+v", o.items())
	}
}

// Staff send the morning's reminder, the person answers, and staff write back. The report is
// about the day, so it goes on listing the reminder and the answer.
func TestTheReportKeepsWhatHappenedEarlierInTheDay(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.begin(wednesday + " 09:00")
	reminder := o.draftIn(f.thread, taskLabel)

	s.at(wednesday + " 10:00")
	o.sends(f.thread, dana, "We are following up on the signed contract.", reminder.ID)
	s.at(wednesday + " 11:00")
	o.receives(f.thread, dana, "The signed contract is attached.")
	s.pass(3 * time.Minute)
	if r := o.report(); len(r.Reminders) != 1 || len(r.Responses) != 1 || len(r.StaffEngaged) != 0 {
		t.Errorf("after the reply: %+v", r)
	}

	// Staff answer in the reply workflow's draft, and note something in Clio. The monitor looks
	// again. It has judged the message once, so it does not ask the AI a second time.
	answer := o.draftIn(f.thread, mailLabel)
	o.sends(f.thread, dana, "Thank you, received.", answer.ID)
	o.clio.AddMatter(core.Matter{ProviderID: f.matter, DisplayNumber: "2026-0101", CustomFields: []core.CustomField{{Name: "SPECIAL INSTRUCTIONS", Value: "Contract is in"}}})
	asked := len(o.ai.Requests())
	s.pass(15 * time.Minute)
	if r := o.report(); len(r.Reminders) != 1 || len(r.Responses) != 1 || len(r.StaffEngaged)+len(r.Exceptions)+len(r.Errors) != 0 {
		t.Errorf("after staff wrote back: %+v", r)
	}
	if n := len(o.ai.Requests()) - asked; n != 0 || len(o.drafts()) != 0 {
		t.Errorf("after staff wrote back: %d more questions to the AI, %d drafts", n, len(o.drafts()))
	}
}

// Staff name another person in the task. The first one is not chased any more.
func TestATaskThatIsRenamedToAnotherPerson(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	o.clio.AddRelatedContact(f.matter, marcus)
	toClient := o.mailbox.AddThread()
	o.note(toClient, o.address, address(marcus))
	o.mailbox.AddMessage(toClient, gmailfake.Message{From: o.address, To: []core.Address{address(marcus)}, Subject: "2026-0101 closing",
		Text: "Please send the signed contract.", Labels: []string{"SENT"}, SentAt: moment(t, "2026-12-21 10:00")})
	// The AI is busy at nine, and staff rename the task before it gets to the follow-up.
	arrived, release := o.aiDoor.hold()
	s.at(wednesday + " 09:00")
	s.stop = s.start()
	s.insertTick()
	s.waitFor("a question to the AI", arrived)
	o.task(f.task, f.matter, "Follow up with client re: signed contract", core.MustDate(wednesday))
	o.receives(f.thread, dana, "One moment.") // so that the look at Dana starts again
	release()
	s.settle()
	s.pass(15 * time.Minute)
	o.draftIn(toClient, taskLabel)
	for _, d := range o.drafts() {
		if d.ThreadID == f.thread && slices.Equal(o.labelsOf(o.mailbox, d), []string{taskLabel}) {
			t.Error("the person who is no longer in the task got a reminder")
		}
	}
	if r := o.report(); len(r.Reminders) != 1 || !strings.HasPrefix(r.Reminders[0].Person, "Marcus Harlow") {
		t.Errorf("the report: %+v", r)
	}
}
