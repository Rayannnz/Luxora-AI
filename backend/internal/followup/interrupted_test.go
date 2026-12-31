package followup_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/followup"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/testkit"
)

// plan says what happens at the coming calls of a connector, by the name of the call: "Gmail" and
// "Clio" for opening one. Each entry is used once, in order; nil lets the call through. An entry
// that returns an error takes the place of the call.
type plan struct {
	mu    sync.Mutex
	calls map[string][]func() error
}

func (p *plan) on(call string, steps ...func() error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls[call] = append(p.calls[call], steps...)
}

func (p *plan) next(call string) error {
	p.mu.Lock()
	var step func() error
	if left := p.calls[call]; len(left) > 0 {
		step, p.calls[call] = left[0], left[1:]
	}
	p.mu.Unlock()
	if step == nil {
		return nil
	}
	return step()
}

// used checks that every planned step was reached.
func (p *plan) used(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for call, left := range p.calls {
		if len(left) > 0 {
			t.Errorf("%d planned steps of %s were not reached", len(left), call)
		}
	}
}

func gives(err error) func() error { return func() error { return err } }

// errNothing makes a planned call answer with nothing, and no error.
var errNothing = errors.New("nothing")

type plannedClio struct {
	clio.Client
	p *plan
}

func (c plannedClio) Matters(ctx context.Context, ids []string) ([]core.Matter, error) {
	if err := c.p.next("Matters"); errors.Is(err, errNothing) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return c.Client.Matters(ctx, ids)
}

func (c plannedClio) Task(ctx context.Context, id string) (core.Task, error) {
	if err := c.p.next("Task"); err != nil {
		return core.Task{}, err
	}
	return c.Client.Task(ctx, id)
}

func (c plannedClio) RelatedContacts(ctx context.Context, id string) ([]core.Contact, error) {
	if err := c.p.next("RelatedContacts"); err != nil {
		return nil, err
	}
	return c.Client.RelatedContacts(ctx, id)
}

func (c plannedClio) OpenTasksNamed(ctx context.Context, id, name string) ([]core.Task, error) {
	if err := c.p.next("OpenTasksNamed"); err != nil {
		return nil, err
	}
	return c.Client.OpenTasksNamed(ctx, id, name)
}

type plannedGmail struct {
	gmail.Client
	p *plan
}

func (g plannedGmail) SearchThreads(ctx context.Context, query string, limit int) ([]string, error) {
	if err := g.p.next("SearchThreads"); err != nil {
		return nil, err
	}
	return g.Client.SearchThreads(ctx, query, limit)
}

// newPlanned is a scene whose Clio and Gmail follow a plan.
func newPlanned(t *testing.T) (*scene, *plan) {
	p := &plan{calls: map[string][]func() error{}}
	s := newScene(t, now, func(w *testkit.World) {
		openClio, openGmail := w.Connectors.Clio, w.Connectors.Gmail
		w.Connectors.Clio = func(ctx context.Context, firmID string) (clio.Client, error) {
			if err := p.next("Clio"); err != nil {
				return nil, err
			}
			client, err := openClio(ctx, firmID)
			return plannedClio{client, p}, err
		}
		w.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
			if err := p.next("Gmail"); err != nil {
				return nil, err
			}
			client, err := openGmail(ctx, firmID, id)
			return plannedGmail{client, p}, err
		}
	})
	return s, p
}

// approves tells the monitor that something about its one follow-up was carried out: it wants
// another look at once.
func (s *scene) approves() error {
	taskID := s.taskID()
	s.InFirm(s.t, func(tx pgx.Tx) error { return s.deps.OnTaskCreated(s.ctx, tx, s.FirmID, taskID) })
	return nil
}

// thinking puts an AI in front of the firm during whose first answer something happens.
func (s *scene) thinking(happens func(), answers ...aifake.Answer) {
	var once sync.Once
	_, url := serveAI(s.t, func() { once.Do(happens) }, answers...)
	s.exec("update firms set ai_endpoint = $1", url)
}

// PRD FR-12: access that is missing is reported, wherever the monitor meets it, and the next
// check works by itself once it is back.
func TestAMissingConnectionIsReportedWhereverItIsMet(t *testing.T) {
	for name, tc := range map[string]struct {
		call   string
		steps  []func() error
		says   string
		listed bool // the follow-up was found, and is reported as not processed
	}{
		"Clio, when the tasks are listed":   {"Clio", []func() error{gives(connect.ErrNotConnected)}, "Clio is not connected", false},
		"Clio, when a follow-up is handled": {"Clio", []func() error{nil, gives(connect.ErrNotConnected)}, "Clio is not connected", true},
		"Gmail":                             {"Gmail", []func() error{gives(connect.ErrNotConnected)}, "Closings mailbox: Gmail is not connected", true},
	} {
		t.Run(name, func(t *testing.T) {
			s, p := newPlanned(t)
			s.asked("2026-12-18", "2026-12-21")
			p.on(tc.call, tc.steps...)
			r := s.run(today)
			p.used(t)
			s.noDrafts()
			if len(r.Errors) != 1 || !strings.HasPrefix(r.Errors[0].Message, tc.says) || len(r.Reminders) != 0 || (r.Counts.FollowUpsNotProcessed == 1) != tc.listed {
				t.Errorf("report: %+v", r)
			}
			s.oneReminder(s.later(today))
		})
	}
}

// Clio or Gmail fails once at one request. The next attempt ends as if nothing had happened.
func TestOneFailedRequestOnlyCostsAnAttempt(t *testing.T) {
	broken := gives(errors.New("no answer"))
	reminder := func(s *scene) { s.asked("2026-12-18", "2026-12-21") }
	for name, tc := range map[string]struct {
		before func(s *scene)
		call   string
		steps  []func() error
	}{
		"the matters of the tasks due": {reminder, "Matters", []func() error{broken}},
		"the contacts of a matter":     {reminder, "RelatedContacts", []func() error{broken}},
		"the matter of a follow-up":    {reminder, "Matters", []func() error{nil, broken}},
		"the task of a follow-up":      {reminder, "Task", []func() error{broken}},
		"the search":                   {reminder, "SearchThreads", []func() error{broken}},
		"the narrower search of many":  {func(s *scene) { reminder(s); s.otherMail(30) }, "SearchThreads", []func() error{nil, broken}},
		"the conversation, before a draft": {func(s *scene) {
			reminder(s)
			s.thinking(func() { s.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.get", Status: 500}) })
		}, "", nil},
		"the label": {func(s *scene) {
			reminder(s)
			s.Mailbox.FailNext(1, gmailfake.Failure{Method: "labels.list", Status: 500})
		}, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, p := newPlanned(t)
			tc.before(s)
			if tc.call != "" {
				p.on(tc.call, tc.steps...)
			}
			r := s.run(today)
			p.used(t)
			if n := s.jobErrors(); n != 1 {
				t.Errorf("%d attempts ended in an error, want 1", n)
			}
			s.oneReminder(r)
		})
	}
	t.Run("the open call tasks", func(t *testing.T) {
		s, p := newPlanned(t)
		s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
		p.on("OpenTasksNamed", broken)
		r := s.run(today)
		p.used(t)
		if n := s.count("select count(*) from review_items where kind = 'clio_change'"); n != 1 || len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || s.jobErrors() != 1 {
			t.Errorf("%d proposals, report %+v", n, r)
		}
	})
	// The contacts were read earlier today and leave the person unclear, so Clio is asked again.
	t.Run("the contacts, asked for again", func(t *testing.T) {
		s, p := newPlanned(t)
		s.task(s.matter("2026-0412"), unclearTask)
		s.run(today)
		p.on("RelatedContacts", broken)
		r := s.later(today)
		p.used(t)
		if n := s.count("select count(*) from review_items"); n != 1 || len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "person_unclear" || len(r.Errors) != 0 || s.jobErrors() != 1 {
			t.Errorf("%d items, report %+v", n, r)
		}
	})
}

// otherMail adds conversations with Dana about other business.
func (s *scene) otherMail(n int) {
	for i := range n {
		s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: fmt.Sprintf("Other business %d", i),
			Text: "Hello.", Labels: []string{"SENT"}, SentAt: at("2026-12-22")})
	}
}

// A task that is gone from Clio, and from our copy, has nobody to be reminded.
func TestATaskThatIsGoneEndsItsFollowUp(t *testing.T) {
	s, p := newPlanned(t)
	s.asked("2026-12-21")
	p.on("Task", func() error {
		s.exec("delete from clio_tasks")
		return clio.ErrNotFound
	})
	r := s.run(today)
	p.used(t)
	s.noDrafts()
	if len(r.StaffEngaged) != 1 || r.Counts.FollowUpsSkipped != 1 || r.Counts.FollowUpsKept != 0 || len(r.Errors)+len(r.Exceptions) != 0 {
		t.Errorf("report: %+v", r)
	}
	if n := s.count("select count(*) from review_items") + s.count("select count(*) from reminder_events"); n != 0 {
		t.Errorf("%d items and events about a task that is gone", n)
	}
}

// Between the list of the tasks and the look at a follow-up something changes that leaves the
// look without what it needs. A person or an administrator hears of it, and nothing is drafted.
func TestAFollowUpThatLosesItsGroundWhileItWaits(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(s *scene, matterID string)
		check  func(r core.DailyReport) bool
	}{
		"Clio no longer returns the matter": {func(*scene, string) {}, func(r core.DailyReport) bool {
			return len(r.Errors) == 0 && len(r.Exceptions) == 1 && r.Exceptions[0].Kind == "missing_clio_data" && r.Exceptions[0].ReviewID != "" &&
				strings.Contains(r.Exceptions[0].Detail, "did not return its matter") && r.Exceptions[0].Matter == "2026-0412 · Harlow purchase"
		}},
		"a second mailbox claims the matter": {func(s *scene, matterID string) {
			for _, name := range []string{"Refinance", "Rush"} {
				s.AddMailbox(s.t, name+" mailbox", strings.ToLower(name)+"@firm.example", strings.ToUpper(name))
			}
			s.Clio.AddMatter(core.Matter{ProviderID: matterID, DisplayNumber: "2026-0412", Description: "Harlow purchase",
				CustomFields: []core.CustomField{{Name: "REFINANCE", Value: "Yes"}, {Name: "RUSH", Value: "Yes"}}})
		}, func(r core.DailyReport) bool {
			return len(r.Errors) == 0 && len(r.Exceptions) == 1 && r.Exceptions[0].Kind == "missing_clio_data" && r.Exceptions[0].ReviewID != "" &&
				strings.Contains(r.Exceptions[0].Detail, "Refinance mailbox and Rush mailbox")
		}},
		"the firm's rule for the names is cleared": {func(s *scene, _ string) { s.exec("update firms set follow_up_task_rule = ''") },
			func(r core.DailyReport) bool {
				return len(r.Errors) == 1 && strings.Contains(r.Errors[0].Message, "Set the follow-up task rule in Settings") && r.Counts.FollowUpsNotProcessed == 1
			}},
	} {
		t.Run(name, func(t *testing.T) {
			s, p := newPlanned(t)
			_, matterID := s.asked("2026-12-21")
			// No AI slot is free, so the follow-up waits.
			s.exec("insert into ai_leases (firm_id, slot, holder, expires_at) values ($1, 1, 'busy', now() + interval '1 hour')", s.FirmID)
			s.start(today)
			s.WaitForJobs(t)
			tc.change(s, matterID)
			if strings.HasPrefix(name, "Clio") {
				p.on("Matters", gives(errNothing))
			}
			s.exec("delete from ai_leases")
			s.settle(today)
			s.noDrafts()
			if r := s.report(today); !tc.check(r) || len(r.Reminders) != 0 {
				t.Errorf("report: %+v", r)
			}
		})
	}
}

// Something asks for another look while one is ending without a result of its own. The follow-up is
// looked at again at once, and what the ending look found does not count.
func TestALookThatIsOvertakenStartsOver(t *testing.T) {
	t.Run("while it fails", func(t *testing.T) {
		s, p := newPlanned(t)
		s.asked("2026-12-18", "2026-12-21")
		p.on("Gmail", func() error { return errors.Join(s.approves(), connect.ErrNotConnected) })
		r := s.run(today)
		p.used(t)
		s.oneReminder(r) // with no error in the report
	})
	t.Run("while it finds nothing new", func(t *testing.T) {
		s, p := newPlanned(t)
		thread, matterID := s.asked("2026-12-21")
		s.run(today)
		s.renames(s.taskID(), matterID, clearTask, today.AddDays(1))
		// An approval is carried out while the look reads the matter. The second look is the nil.
		p.on("Matters", s.approves, nil)
		r := s.arrives(thread, "a-new-message")
		p.used(t)
		if s.count("select count(*) from follow_up_groups where status = 'done'") != 1 {
			t.Error("the follow-up did not come to an end")
		}
		s.oneReminder(r)
	})
}

// The program is stopped while it compares the tasks. The job goes back to the queue without
// losing an attempt, and the program that starts next does the work. No log is configured: the
// monitor then writes to the default one.
func TestAStoppedProgramGivesItsWorkBack(t *testing.T) {
	t.Parallel()
	w := testkit.New(t, now)
	w.Mailbox.AddLabel(string(core.LabelTaskDraft))
	open, began := w.Connectors.Clio, make(chan struct{})
	connectors := w.Connectors
	connectors.Clio = func(ctx context.Context, _ string) (clio.Client, error) {
		close(began)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	workers := river.NewWorkers()
	followup.Register(workers, followup.Deps{Pool: w.DB.App, Connectors: connectors, Clock: w.Clock})
	first, err := queue.New(w.DB.App, queue.Options{Workers: workers, PollInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	connectors.Clio = open
	deps := followup.Deps{Pool: w.DB.App, Connectors: connectors, Clock: w.Clock}
	s := &scene{World: w, t: t, ctx: queue.WithClient(context.Background(), first), deps: deps}
	s.asked("2026-12-18", "2026-12-21")
	s.start(today)
	select {
	case <-began:
	case <-time.After(20 * time.Second):
		t.Fatal("the comparison did not start")
	}
	stop, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := first.StopAndCancel(stop); err != nil {
		t.Fatal(err)
	}
	if n := s.count("select count(*) from river.river_job where kind = 'followup_collect' and state in ('available', 'scheduled') and max_attempts - attempt = 5"); n != 1 {
		t.Errorf("%d jobs wait with all their attempts", n)
	}

	workers = river.NewWorkers()
	followup.Register(workers, deps)
	s.ctx = w.StartWorkers(t, workers)
	s.settle(today)
	s.oneReminder(s.report(today))
	if n := s.jobErrors(); n != 0 {
		t.Errorf("%d attempts count as failed", n)
	}
}

// The AI takes until the next day. What it was asked yesterday decides nothing any more: no
// draft is written or removed for a day that has passed.
func TestAnAnswerThatComesTheNextDayChangesNothing(t *testing.T) {
	overnight := func(s *scene) func() { return func() { s.Clock.Advance(24 * time.Hour) } }
	t.Run("a reminder", func(t *testing.T) {
		s := newScene(t, now)
		s.asked("2026-12-18", "2026-12-21")
		s.thinking(overnight(s))
		s.start(today)
		s.settle(today)
		s.noDrafts()
		if r := s.report(today); len(r.Reminders) != 0 || r.Counts.FollowUpsNotProcessed != 1 || len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "The day ended") {
			t.Errorf("report: %+v", r)
		}
		tomorrow := today.AddDays(1)
		if r := s.run(tomorrow); len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 {
			t.Errorf("the next day: %+v", r)
		}
	})
	t.Run("a reply to a reminder", func(t *testing.T) {
		s := newScene(t, now)
		thread, _ := s.asked("2026-12-21")
		s.run(today)
		reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
		s.thinking(overnight(s))
		s.Clock.Advance(3 * time.Minute)
		s.record(thread, reply)
		s.settle(today)
		if r := s.report(today); len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 || s.count("select count(*) from action_executions where action_type = 'gmail.delete_draft'") != 0 {
			t.Errorf("%d drafts, report %+v", len(s.Mailbox.Drafts()), r)
		}
		// The new day sees the reply and takes the reminder back.
		if r := s.run(today.AddDays(1)); len(r.Responses) != 1 || len(r.Reminders) != 0 || len(s.Mailbox.Drafts()) != 0 {
			t.Errorf("the next day: %d drafts, report %+v", len(s.Mailbox.Drafts()), r)
		}
	})
}

// The person has replied, and the reminder that still waits is about to be taken back.
func TestTakingAReminderBack(t *testing.T) {
	arrange := func(t *testing.T) (s *scene, thread, reply string) {
		s = newScene(t, now)
		thread, _ = s.asked("2026-12-21")
		s.run(today)
		return s, thread, s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	}
	removed := "select count(*) from action_executions where action_type = 'gmail.delete_draft'"
	t.Run("Gmail fails once", func(t *testing.T) {
		s, thread, reply := arrange(t)
		s.thinking(func() { s.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.get", Status: 500}) })
		r := s.arrives(thread, reply)
		s.noDrafts()
		if len(r.Responses) != 1 || len(r.Reminders)+len(r.Errors) != 0 || s.count(removed) != 1 || s.jobErrors() != 1 {
			t.Errorf("report: %+v", r)
		}
	})
	t.Run("staff delete it first", func(t *testing.T) {
		s, thread, reply := arrange(t)
		s.thinking(func() { s.Mailbox.PersonDiscards(s.Mailbox.Drafts()[0].ID) })
		r := s.arrives(thread, reply)
		if len(r.Responses) != 1 || len(r.Errors)+len(r.Exceptions) != 0 || s.count(removed) != 0 {
			t.Errorf("report: %+v", r)
		}
		if n := s.count("select count(*) from review_items where reason like '%left in place%'"); n != 0 {
			t.Errorf("%d items about a draft that is gone", n)
		}
	})
	// The reply itself asks nothing of staff. The draft that a person changed does.
	t.Run("staff changed it, and the reply needs nobody", func(t *testing.T) {
		s, thread, reply := arrange(t)
		s.Mailbox.ChangeDraft(s.Mailbox.Drafts()[0].ID, map[string]string{"Cc": "<kim@elsewhere.example>"})
		s.script(answer("replied", reply, "The contract is attached.", ""))
		r := s.arrives(thread, reply)
		if len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction || len(s.Mailbox.Drafts()) != 1 || s.count(removed) != 0 {
			t.Errorf("%d drafts, report %+v", len(s.Mailbox.Drafts()), r)
		}
		if n := s.count("select count(*) from review_items where status = 'pending' and title = 'An unsent follow-up draft waits although Dana Pike has replied'"); n != 1 {
			t.Errorf("%d items tell staff about the draft", n)
		}
	})
}

// Between the draft and its sending something fails or time runs out. Nothing goes out twice, and
// nothing goes out on a day that has passed.
func TestASendingThatIsInterrupted(t *testing.T) {
	for name, interrupt := range map[string]func(s *scene, m *moments){
		"Clio fails": func(s *scene, m *moments) {
			m.drafted = func(gmail.Client, gmail.Draft, core.Message) { s.Clio.FailNext(1, 500, 0) }
		},
		"Gmail fails": func(s *scene, m *moments) {
			m.drafted = func(gmail.Client, gmail.Draft, core.Message) {
				s.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.get", Status: 500})
			}
		},
		// Gmail sent it, its answer was lost, and then Gmail cannot be asked about it either.
		"Gmail fails after it sent the reminder": func(s *scene, m *moments) {
			m.sending = func(mailbox gmail.Client, id string) (string, error) {
				if _, err := mailbox.SendDraft(context.Background(), id); err != nil {
					return "", err
				}
				s.Mailbox.FailNext(1, gmailfake.Failure{Method: "labels.list", Status: 500})
				return "", errors.New("the answer was lost")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, m := newSender(t, now)
			s.asked("2026-12-18", "2026-12-21")
			interrupt(s, m)
			r := s.run(today)
			if s.jobErrors() == 0 {
				t.Error("no attempt was interrupted")
			}
			s.sentBySystem(1, 0)
			s.onRecord(r)
		})
	}
	t.Run("the day ends", func(t *testing.T) {
		s, m := newSender(t, now)
		s.asked("2026-12-18", "2026-12-21")
		m.drafted = func(gmail.Client, gmail.Draft, core.Message) { s.Clock.Advance(24 * time.Hour) }
		s.start(today)
		s.settle(today)
		s.sentBySystem(0, 1)
		if r := s.report(today); len(r.Reminders) != 0 || r.Counts.FollowUpsNotProcessed != 1 {
			t.Errorf("report: %+v", r)
		}
		// The new day sends the draft that waits, and writes no second one.
		r := s.run(today.AddDays(1))
		s.sentBySystem(1, 0)
		s.onRecord(r)
	})
}

// A call task was proposed this morning, and staff write to the person after all. The report of
// the day goes on naming the proposal: it still waits for a decision.
func TestAProposedCallTaskStaysInTheReportWhenStaffWrite(t *testing.T) {
	s := newScene(t, now)
	thread, matterID := s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
	morning := s.run(today)
	s.sent(thread, "2026-12-23", "One more try before we call.")
	s.edits(matterID, "wrote again")
	r := s.later(today)
	if len(r.CallTasks) != 1 || r.CallTasks[0].ReviewID == "" || r.CallTasks[0].ReviewID != morning.CallTasks[0].ReviewID || len(r.StaffEngaged) != 0 {
		t.Errorf("report: %+v", r)
	}
	if n := s.count("select count(*) from review_items where kind = 'clio_change' and status = 'pending'"); n != 1 {
		t.Errorf("%d proposals wait", n)
	}
}

// The firm's only message in the conversation is an answer that this system sent. It asked for
// nothing, so there is nothing to remind the person of.
func TestTheSystemsOwnAnswerIsNoRequest(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked()
	s.received(thread, "2026-12-18", "When is the closing of 2026-0412?", dana, true)
	thanks := s.sent(thread, "2026-12-21", "Thank you for your email.")
	s.exec(`insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key, execution_status, provider_response_reference, executed_at)
		values ($1, 'gmail.send_answer', 'gmail', $2, 'an-answer', 'succeeded', $3, now())`, s.FirmID, thread, thanks)
	r := s.run(today)
	s.noDrafts()
	if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "no_thread" || r.Exceptions[0].ReviewID == "" ||
		!strings.Contains(r.Exceptions[0].Detail, "The firm has not sent a message") || len(s.AI.Requests()) != 0 {
		t.Errorf("report: %+v", r)
	}
}

// A reply from an address of any length is shown to staff in one line of the report.
func TestAVeryLongSenderIsCutShort(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	long := core.Address{Email: strings.Repeat("a", 200) + "@pike-law-assistants.example"}
	s.received(thread, "2026-12-22", "Attached is the contract.", long, true)
	r := s.run(today)
	s.noDrafts()
	if len(r.Responses) != 1 || r.Responses[0].Person != strings.Repeat("a", 120)+" (not a known address of Dana Pike)" || !r.Responses[0].NeedsStaffAction {
		t.Errorf("report: %+v", r)
	}
}

// Clio's name of the client is no name an email can greet. The reminder is left to a person.
func TestAPersonWhoCannotBeGreetedGetsNoReminder(t *testing.T) {
	s := newScene(t, now)
	matterID := s.matter("2026-0412")
	s.Clio.AddRelatedContact(matterID, core.Contact{ProviderID: "78", Name: ",", Email: marcus.Email, IsClient: true})
	s.task(matterID, "Follow up with client re: signed contract")
	s.sent(s.Mailbox.AddThread(), "2026-12-21", "Please send the signed contract.", marcus)
	r := s.run(today)
	s.noDrafts()
	if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "integration_error" || r.Exceptions[0].ReviewID == "" || !strings.Contains(r.Exceptions[0].Detail, "email format") || len(r.Reminders) != 0 {
		t.Errorf("report: %+v", r)
	}
	if n := s.count("select count(*) from review_items where model_identifier = 'stand-in' and instruction_version = 1"); n != 1 {
		t.Error("the item does not say which model and instructions were used")
	}
}

// More conversations with one person than the monitor reads. It looks for those that name the
// matter or its client; when these are too many as well, a person chooses.
func TestVeryManyConversationsWithOnePerson(t *testing.T) {
	t.Run("one names the client", func(t *testing.T) {
		s := newScene(t, now)
		matterID := s.matter("2026-0412")
		s.Clio.AddRelatedContact(matterID, core.Contact{ProviderID: "78", Name: marcus.Name, Email: marcus.Email, IsClient: true})
		s.task(matterID, clearTask)
		want := s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Marcus Harlow", Text: "Please send it.",
			Labels: []string{"SENT"}, SentAt: at("2026-12-21")})
		s.otherMail(30)
		r := s.run(today)
		if d := s.Mailbox.Drafts(); len(d) != 1 || d[0].ThreadID != want || len(r.Reminders) != 1 {
			t.Errorf("drafts %+v, report %+v", d, r)
		}
	})
	t.Run("all name the matter", func(t *testing.T) {
		s := newScene(t, now)
		s.task(s.matter("2026-0412"), clearTask)
		for range 30 {
			s.sent(s.Mailbox.AddThread(), "2026-12-21", "Please send the signed contract.")
		}
		r := s.run(today)
		s.noDrafts()
		if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "no_thread" || r.Exceptions[0].ReviewID == "" || !strings.HasPrefix(r.Exceptions[0].Detail, "Too many email conversations") {
			t.Errorf("report: %+v", r)
		}
	})
}

// A contact without a role in Clio is followed up by name, and the report shows the name alone.
func TestAContactWithoutARoleIsFollowedUpByName(t *testing.T) {
	s := newScene(t, now)
	matterID := s.matter("2026-0412")
	s.Clio.AddRelatedContact(matterID, core.Contact{ProviderID: "79", Name: "Kim Osei", Email: "kim@elsewhere.example"})
	s.task(matterID, "Follow up with Kim Osei re: signed contract")
	thread := s.Mailbox.AddThread()
	s.sent(thread, "2026-12-21", "Please send the signed contract.", core.Address{Email: "kim@elsewhere.example"})
	r := s.run(today)
	if d := s.Mailbox.Drafts(); len(d) != 1 || d[0].ThreadID != thread || !strings.HasPrefix(d[0].Body, "Dear Kim Osei,") {
		t.Errorf("drafts: %+v", d)
	}
	if len(r.Reminders) != 1 || r.Reminders[0].Person != "Kim Osei" {
		t.Errorf("report: %+v", r)
	}
}

// goneID is the id of a row that a reset of the firm's data has removed.
const goneID = "5f0c1a52-7c1d-4b1e-9a55-3f2f0f6f9d11"

// leavesNothing runs a job whose row is gone: it ends at its first attempt, asks nobody anything
// and leaves nothing behind.
func (s *scene) leavesNothing(args river.JobArgs) {
	s.t.Helper()
	thread, _ := s.asked()
	message := s.sent(thread, "2026-12-21", "Please send the signed contract.")
	s.InFirm(s.t, func(tx pgx.Tx) error {
		_, err := queue.Insert(s.ctx, tx, args, nil)
		return err
	})
	s.WaitForJobs(s.t)
	if n := s.count("select count(*) from river.river_job where kind = $1 and state = 'completed' and attempt = 1 and coalesce(cardinality(errors), 0) = 0", args.Kind()); n != 1 {
		s.logJobErrors()
		s.t.Errorf("%d jobs completed at the first attempt, want 1", n)
	}
	if n := s.count("select count(*) from river.river_job"); n != 1 {
		s.t.Errorf("%d jobs in the queue's table, want only the one", n)
	}
	s.noDrafts()
	if labels := s.Mailbox.MessageLabels(message); len(labels) != 1 || labels[0] != "SENT" {
		s.t.Errorf("labels: %v", labels)
	}
	if n := s.Clio.Requests(); n != 0 || len(s.AI.Requests()) != 0 {
		s.t.Errorf("%d requests to Clio, %d to the AI", n, len(s.AI.Requests()))
	}
	for _, table := range []string{"daily_runs", "follow_up_groups", "review_items", "action_executions"} {
		if n := s.count("select count(*) from " + table); n != 0 {
			s.t.Errorf("%d rows in %s", n, table)
		}
	}
}

func TestAComparisonForADayThatIsGoneEndsQuietly(t *testing.T) {
	s := newScene(t, now)
	s.leavesNothing(followup.CollectArgs{FirmID: s.FirmID, RunID: goneID})
}

func TestALookAtAFollowUpThatIsGoneEndsQuietly(t *testing.T) {
	s := newScene(t, now)
	s.leavesNothing(followup.GroupArgs{FirmID: s.FirmID, GroupID: goneID})
}

// The matter's TITLE COMPANY field holds an address and no name, only a dash where one would be. No
// email can greet that and no call task can name it, so a person looks, from the first reminder on.
func TestAFieldWithoutANameGoesToAPerson(t *testing.T) {
	desk := core.Address{Email: "orders@northgate-title.example"}
	for name, dates := range map[string][]string{
		"a reminder would be due":  {"2026-12-21"},
		"a call task would be due": {"2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			s.task(s.matter("2026-0412", "TITLE COMPANY", "\u2014 "+desk.Email), "Follow up with title company re: title report")
			thread := s.Mailbox.AddThread()
			for _, d := range dates {
				s.sent(thread, d, "Please send the title report.", desk)
			}
			r := s.run(today)
			s.noDrafts()
			if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "person_unclear" || r.Exceptions[0].ReviewID == "" || len(r.Errors)+len(r.Reminders)+len(r.CallTasks) != 0 {
				t.Errorf("report: %+v", r)
			}
		})
	}
}
