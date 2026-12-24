package e2e

import (
	"strings"
	"sync"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
)

// The program is stopped while the monitor looks at a follow-up, while it answers an email, and
// while it creates an approved task: once before the outside service did anything, and once after
// it did and before we heard of it. Another email arrives while the program is down.
func TestStoppedInTheMiddle(t *testing.T) {
	type world struct {
		*office
		thread   string // where a draft is expected
		label    string
		callTask string // the proposal
	}
	aFollowUp := func(w *world) { // the look at nine is what gets interrupted
		w.thread, w.label = w.followUp(wednesday, "2026-0101", dana, "signed contract", 2).thread, taskLabel
	}
	anEmail := func(w *world) {
		w.openMatter("2026-0101", dana)
		w.thread, w.label = w.mailbox.AddThread(), mailLabel
	}
	aCallTask := func(w *world) { w.followUp(wednesday, "2026-0101", dana, "signed contract", 8, 7, 2, 1) }
	thinking := func(o *office) <-chan struct{} { arrived, _ := o.aiDoor.hold(); return arrived }
	draftMade := func(o *office) <-chan struct{} { return o.gmailDoor.loseAnswer("POST", "/drafts") }
	taskMade := func(o *office) <-chan struct{} { return o.clioDoor.loseAnswer("POST", "/tasks") }

	for name, c := range map[string]struct {
		prepare func(w *world)
		stopAt  func(o *office) <-chan struct{}
		tasks   int
	}{
		"a look, while the AI writes":           {prepare: aFollowUp, stopAt: thinking},
		"a look, after Gmail made the draft":    {prepare: aFollowUp, stopAt: draftMade},
		"a reply, while the AI writes":          {prepare: anEmail, stopAt: thinking},
		"a reply, after Gmail made the draft":   {prepare: anEmail, stopAt: draftMade},
		"an approval, after Clio made the task": {prepare: aCallTask, stopAt: taskMade, tasks: 1},
	} {
		t.Run(name, func(t *testing.T) {
			s, o := newSystem(t)
			w := &world{office: o}
			o.openMatter("2026-0109", marcus)
			s.begin("2026-12-22 18:00") // the day before: the firm's mail and matters are known
			c.prepare(w)
			s.at(wednesday + " 08:00")
			s.pass(0)
			s.at(wednesday + " 09:00")
			if w.label != taskLabel {
				s.pass(0)
				s.pass(time.Minute)
			}

			arrived := c.stopAt(o)
			switch {
			case w.label == mailLabel:
				o.receives(w.thread, dana, "When do we close?")
				s.world.Clock.Advance(time.Minute)
				s.insertTick()
			case w.label == taskLabel:
				s.insertTick()
			default:
				o.decide(o.onlyItem("clio_change").ID, map[string]string{"action": "approve"})
			}
			s.waitFor("the moment to stop at", arrived)
			s.stop()
			o.aiDoor.set(nil)
			o.gmailDoor.set(nil)
			o.clioDoor.set(nil)

			whileDown := o.mailbox.AddThread()
			o.receives(whileDown, marcus, "Is there any news?")
			s.world.Clock.Advance(5 * time.Minute)
			s.stop = s.start()
			s.pass(0)
			s.pass(15 * time.Minute)

			o.draftIn(whileDown, mailLabel) // no message was lost
			want := 1
			if w.thread != "" {
				o.draftIn(w.thread, w.label)
				want = 2
			}
			if n := len(o.drafts()); n != want {
				t.Errorf("%d drafts, want %d", n, want)
			}
			if n := len(o.clio.CreatedTasks()); n != c.tasks {
				t.Errorf("%d tasks in Clio, want %d", n, c.tasks)
			}
			r := o.report()
			if r.Checking != 0 || len(r.Errors) != 0 || r.Counts.FollowUpsNotProcessed != 0 || (w.label == taskLabel) != (len(r.Reminders) == 1) {
				t.Errorf("the report is not complete: %+v", r)
			}
			if jobs := o.failedJobs(); len(jobs) != 0 {
				t.Errorf("failed jobs: %+v", jobs)
			}
		})
	}
}

// Two worker processes, and the scheduler ticks in both at the same moment.
func TestTwoWorkersAndTwoTicksAtOnce(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	o.followUp(wednesday, "2026-0102", tomas, "survey", 8, 7, 2, 1)
	o.openMatter("2026-0103", marcus)
	s.begin("2026-12-22 18:00")
	t.Cleanup(s.start())
	email := o.mailbox.AddThread()
	s.at(wednesday + " 09:00")
	o.receives(email, marcus, "When do we close?")
	for range 3 {
		var ticks sync.WaitGroup
		for range 4 {
			ticks.Go(s.insertTick)
		}
		ticks.Wait()
		s.settle()
		s.world.Clock.Advance(15 * time.Minute)
	}
	o.draftIn(f.thread, taskLabel)
	o.draftIn(email, mailLabel)
	if r := o.report(); len(o.drafts()) != 2 || len(r.Reminders) != 1 || len(r.CallTasks) != 1 || r.Checking != 0 {
		t.Errorf("%d drafts, report %+v", len(o.drafts()), r)
	}
	id := o.onlyItem("clio_change").ID
	var clicks sync.WaitGroup
	for range 4 {
		clicks.Go(func() {
			s.call(o.staff, "POST", "/v1/review-items/"+id+"/decision", map[string]string{"action": "approve"})
		})
	}
	clicks.Wait()
	s.settle()
	if n := len(o.clio.CreatedTasks()); n != 1 {
		t.Errorf("%d tasks in Clio from four clicks", n)
	}
}

// Work that arrives on Friday evening waits for Monday at nine: over an ordinary weekend, and
// over both weekends on which New York changes its clocks.
func TestAWeekendPasses(t *testing.T) {
	for name, c := range map[string]struct {
		friday, saturday, sunday, monday string
		opensUTC                         int
	}{
		"an ordinary weekend":      {"2026-12-11", "2026-12-12", "2026-12-13", "2026-12-14", 14},
		"the clocks go forward":    {"2026-03-06", "2026-03-07", "2026-03-08", "2026-03-09", 13},
		"the clocks go back again": {"2026-10-30", "2026-10-31", "2026-11-01", "2026-11-02", 14},
	} {
		t.Run(name, func(t *testing.T) {
			s, o := newSystem(t)
			s.world.Clock.Advance(moment(t, c.friday+" 08:00").Sub(s.world.Clock.Now())) // also back to March
			o.followUp(c.friday, "2026-0101", tomas, "survey", 9, 8, 7, 1)
			o.openMatter("2026-0102", marcus)
			s.begin(c.friday + " 18:00")
			proposal := o.onlyItem("clio_change").ID

			// After closing, a person approves and an email arrives. The email is read at once.
			s.at(c.friday + " 19:30")
			o.decide(proposal, map[string]string{"action": "approve"})
			email := o.mailbox.AddThread()
			o.receives(email, marcus, "When do we close?")
			questions := len(o.ai.Requests())
			for _, night := range []string{c.friday + " 19:31", c.saturday + " 12:00", c.sunday + " 12:00", c.monday + " 08:59"} {
				s.at(night)
				s.insertTick()
				s.rest()
				if d, n, q := len(o.drafts()), len(o.clio.CreatedTasks()), len(o.ai.Requests()); d != 0 || n != 0 || q != questions {
					t.Fatalf("at %s the firm is closed: %d drafts, %d tasks, %d new questions to the AI", night, d, n, q-questions)
				}
			}
			if status, _ := s.call(o.staff, "GET", "/v1/daily-report?date="+c.monday, nil); status != 404 {
				t.Error("there is a report for Monday before the firm opens")
			}

			s.at(c.monday + " 09:00")
			if hour := s.world.Clock.Now().UTC().Hour(); hour != c.opensUTC {
				t.Fatalf("nine o'clock is %d:00 UTC, want %d:00", hour, c.opensUTC)
			}
			s.pass(0)
			o.draftIn(email, mailLabel)
			if n := len(o.clio.CreatedTasks()); n != 1 {
				t.Errorf("%d tasks in Clio on Monday, want the approved one", n)
			}
			if r := o.reportOf(c.monday); r.Checking != 0 || len(r.Errors) != 0 {
				t.Errorf("Monday's report: %+v", r)
			}
		})
	}
}

// The firm closes while the AI is still writing. Nothing is written after that, and the next
// day has a look of its own.
func TestALookThatIsUnfinishedAtClosing(t *testing.T) {
	s, o := newSystem(t)
	o.openMatter("2026-0109", marcus)
	s.begin(wednesday + " 15:00")
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.at(wednesday + " 18:57")
	arrived, release := o.aiDoor.hold()
	s.insertTick()
	s.waitFor("a question to the AI", arrived)
	s.at(wednesday + " 19:00")
	release()
	s.rest()
	s.at(wednesday + " 22:00")
	s.insertTick()
	s.rest()
	if n := len(o.drafts()); n != 0 || len(o.labelsOf(o.mailbox, lastSent(o, f))) != 0 {
		t.Errorf("after closing: %d drafts, or a label on the conversation", n)
	}

	const thursday = "2026-12-24"
	s.at(thursday + " 09:00")
	s.pass(0)
	o.draftIn(f.thread, taskLabel)
	if r := o.reportOf(thursday); len(o.drafts()) != 1 || len(r.Reminders) != 1 || r.Checking != 0 {
		t.Errorf("the next day: %d drafts, report %+v", len(o.drafts()), r)
	}
	if r := o.reportOf(wednesday); len(r.Reminders) != 0 || r.Counts.FollowUpsNotProcessed != 1 || r.Checking != 0 {
		t.Errorf("the day that ended: %+v", r)
	}
}

// lastSent stands for a draft that would answer the firm's last message in a conversation.
func lastSent(o *office, f followUp) gmailfake.Draft {
	mailbox, err := o.conns.Gmail(o.jobs, o.id, o.mailboxID)
	if err != nil {
		o.t.Fatal(err)
	}
	thread, err := mailbox.Thread(o.jobs, f.thread)
	if err != nil {
		o.t.Fatal(err)
	}
	last := core.Message{}
	for _, m := range thread.Messages {
		if !m.IsDraft && strings.EqualFold(m.From.Email, o.address.Email) {
			last = m
		}
	}
	return gmailfake.Draft{InReplyTo: last.MessageIDHeader}
}
