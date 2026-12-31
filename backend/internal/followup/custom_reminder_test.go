package followup_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/testkit"
)

// DECISIONS.md 2.17: a staff member sets a custom reminder for one task. Until its day the task gets
// no everyday reminder and no call task, on it the reminder is written, and then the everyday rule
// goes on.

var monday = core.MustDate("2026-12-28") // the working day after Friday the 25th

// reminds sets the task's custom reminder, as PUT /v1/tasks/{id}/reminder does.
func (s *scene) reminds(taskID string, on core.Date) {
	s.t.Helper()
	s.exec("update users set name = 'Jordan Lee' where id = $1", s.StaffID)
	s.exec(`insert into task_reminders (firm_id, provider_task_id, remind_on, set_by) values ($1, $2, $3, $4)
		on conflict (firm_id, provider_task_id) do update set remind_on = excluded.remind_on, written_on = null`, s.FirmID, taskID, on, s.StaffID)
	s.looksSoon(taskID)
}

// forgets removes it, as DELETE does.
func (s *scene) forgets(taskID string) {
	s.t.Helper()
	s.exec("delete from task_reminders where provider_task_id = $1", taskID)
	s.looksSoon(taskID)
}

func (s *scene) looksSoon(taskID string) {
	s.t.Helper()
	s.exec("update daily_runs set checked_at = null")
	s.exec("update follow_up_groups set fingerprint = null where $1 = any(provider_task_ids)", taskID)
}

// on lets time pass until 10 AM of a later day and has the monitor look.
func (s *scene) on(date core.Date) core.DailyReport {
	s.t.Helper()
	s.Clock.Advance(date.At(10, 0, newYork).Sub(s.Clock.Now()))
	return s.run(date)
}

// open is how many custom reminders are not written yet.
func (s *scene) open() int {
	s.t.Helper()
	return s.count("select count(*) from task_reminders where written_on is null")
}

// waits checks that the day says of its one task that it waits, and that nothing was done for it.
func (s *scene) waits(r core.DailyReport, detail string) {
	s.t.Helper()
	if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "custom_reminder" || r.Exceptions[0].Detail != detail ||
		r.Exceptions[0].Matter != "2026-0412 · Harlow purchase" || r.Exceptions[0].ReviewID != "" || r.Exceptions[0].MailboxID != s.MailboxID {
		s.t.Errorf("%s: the report's lines: %+v", r.Date, r.Exceptions)
	}
	if len(r.Reminders)+len(r.CallTasks)+len(r.Errors)+len(r.StaffEngaged) != 0 {
		s.t.Errorf("%s: something was done: %+v", r.Date, r)
	}
	if n := s.count("select count(*) from review_items where status = 'pending'"); n != 0 {
		s.t.Errorf("%s: %d items wait for a person", r.Date, n)
	}
	s.noDrafts()
}

const waitsForMonday = "Waits for the custom reminder of Dec 28, set by Jordan Lee."

func TestNothingIsDoneBeforeTheCustomDay(t *testing.T) {
	for name, dates := range map[string][]string{
		"a reminder would be due":  {"2026-12-18", "2026-12-21"},
		"a call task would be due": {"2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			_, _, task := s.askedFor(today, dates...)
			s.reminds(task, monday)
			for _, day := range []core.Date{today, today.AddDays(1), today.AddDays(2)} {
				r := s.on(day)
				s.waits(r, waitsForMonday)
				if r.Counts != (core.ReportCounts{TasksRetrieved: 1, FollowUpsSkipped: 1}) {
					t.Errorf("counts: %+v", r.Counts)
				}
			}
			if n := len(s.AI.Requests()); n != 0 {
				t.Errorf("the AI was asked %d times", n)
			}
			if s.open() != 1 {
				t.Error("the custom reminder is used up before its day")
			}
		})
	}
}

// On the day a reminder is written also where the count would lead to a call. The day after, the
// everyday rule is back.
func TestTheCustomDay(t *testing.T) {
	asked := []string{"2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22"}
	check := func(t *testing.T, s *scene, r core.DailyReport, sent bool) {
		t.Helper()
		if len(r.Reminders) != 1 || r.Reminders[0].Sent != sent || r.Reminders[0].ReminderDay != 4 || r.Reminders[0].Of != 4 ||
			!strings.Contains(r.Reminders[0].Reason, "Custom reminder of Dec 28, set by Jordan Lee") || len(r.CallTasks)+len(r.Exceptions)+len(r.Errors) != 0 {
			t.Fatalf("the custom day: %+v", r)
		}
		if n := s.count("select count(*) from task_reminders where written_on = '2026-12-28'"); n != 1 || s.open() != 0 {
			t.Errorf("%d reminders are recorded as written that day", n)
		}
	}
	t.Run("a draft", func(t *testing.T) {
		s := newScene(t, now)
		thread, matter, task := s.askedFor(today, asked...)
		s.reminds(task, monday)
		s.on(today)
		check(t, s, s.on(monday), false)
		if d := s.Mailbox.Drafts(); len(d) != 1 || d[0].ThreadID != thread {
			t.Fatalf("drafts: %+v", d)
		}
		// Another look of the same day must not propose the call that the reminder came before.
		s.renames(task, matter, clearTask, today.AddDays(-1))
		check(t, s, s.later(monday), false)
		if n := s.count("select count(*) from review_items"); n != 0 {
			t.Errorf("%d items on the custom day", n)
		}
		if r := s.on(monday.AddDays(1)); len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || len(r.Reminders) != 0 {
			t.Errorf("the day after: %+v", r)
		}
	})
	t.Run("sent", func(t *testing.T) {
		s, _ := newSender(t, now)
		_, _, task := s.askedFor(today, asked...)
		s.reminds(task, monday)
		s.on(today)
		s.sentBySystem(0, 0)
		r := s.on(monday)
		check(t, s, r, true)
		s.sentBySystem(1, 0)
		s.onRecord(r)
		if r := s.on(monday.AddDays(1)); len(r.CallTasks) != 1 {
			t.Errorf("the day after: %+v", r)
		}
		s.sentBySystem(1, 0)
	})
	t.Run("the everyday reminders go on", func(t *testing.T) {
		s, _ := newSender(t, now)
		_, _, task := s.askedFor(today, "2026-12-18")
		s.reminds(task, monday)
		if r := s.on(monday); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 1 || r.Reminders[0].Of != 3 {
			t.Fatalf("the custom day: %+v", r)
		}
		if r := s.on(monday.AddDays(1)); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 || strings.Contains(r.Reminders[0].Reason, "Custom") {
			t.Errorf("the day after: %+v", r)
		}
		s.sentBySystem(2, 0)
	})
	t.Run("a day on which the firm is closed", func(t *testing.T) {
		s := newScene(t, now)
		_, _, task := s.askedFor(today, asked...)
		s.reminds(task, core.MustDate("2026-12-26")) // a Saturday
		s.waits(s.on(today.AddDays(2)), "Waits for the custom reminder of Dec 26, set by Jordan Lee.")
		if r := s.on(monday); len(r.Reminders) != 1 || len(r.CallTasks) != 0 || len(s.Mailbox.Drafts()) != 1 || s.open() != 0 {
			t.Errorf("the next working day: %+v", r)
		}
	})
}

type brokenNotes struct {
	clio.Client
	broken *bool
}

func (b brokenNotes) MatterNotes(ctx context.Context, id string, day core.Date) ([]core.Note, error) {
	if *b.broken {
		return nil, errors.New("clio: HTTP status 503")
	}
	return b.Client.MatterNotes(ctx, id, day)
}

// Whatever stops a reminder on another day stops it on the custom day. The custom reminder then
// stays open and is tried again on the next working day.
func TestTheCustomDayPassesOverNoCheck(t *testing.T) {
	for name, c := range map[string]struct {
		stop func(s *scene, thread, matter string, broken *bool)
		lift func(s *scene, thread string, broken *bool)
		says func(r core.DailyReport) bool
	}{
		"the person has replied": {
			func(s *scene, thread, _ string, _ *bool) {
				id := s.received(thread, "2026-12-22", "Attached is the contract.", dana, true)
				s.script(answer("replied", id, "Sent the contract.", ""))
			},
			func(s *scene, thread string, _ *bool) {
				s.sent(thread, "2026-12-23", "Thank you. One page is missing.")
				s.script() // the stand-in's own answers again
			},
			func(r core.DailyReport) bool { return len(r.Responses) == 1 },
		},
		"staff wrote today": {
			func(s *scene, _, matter string, _ *bool) {
				s.Clio.AddNote(matter, core.Note{Subject: "Called Dana", Date: today})
			},
			func(*scene, string, *bool) {},
			func(r core.DailyReport) bool { return len(r.StaffEngaged) == 1 },
		},
		"a newer message cannot be relied on": {
			func(s *scene, thread, _ string, _ *bool) {
				s.received(thread, "2026-12-22", "Attached is the contract.", dana, false)
			},
			func(s *scene, thread string, _ *bool) { s.sent(thread, "2026-12-23", "We still need the contract.") },
			func(r core.DailyReport) bool { return len(r.Responses) == 1 && r.Responses[0].NeedsStaffAction },
		},
		"a check could not be made": {
			func(_ *scene, _, _ string, broken *bool) { *broken = true },
			func(_ *scene, _ string, broken *bool) { *broken = false },
			func(r core.DailyReport) bool { return len(r.Errors) == 1 && r.Errors[0].Source == "Clio" },
		},
	} {
		t.Run(name, func(t *testing.T) {
			var broken bool
			s := newScene(t, now, func(w *testkit.World) {
				open := w.Connectors.Clio
				w.Connectors.Clio = func(ctx context.Context, firmID string) (clio.Client, error) {
					client, err := open(ctx, firmID)
					return brokenNotes{client, &broken}, err
				}
			})
			thread, matter, task := s.askedFor(today, "2026-12-16", "2026-12-17", "2026-12-18", "2026-12-21")
			s.reminds(task, today)
			c.stop(s, thread, matter, &broken)
			r := s.on(today)
			s.noDrafts()
			if len(r.Reminders)+len(r.CallTasks) != 0 || !c.says(r) {
				t.Fatalf("the custom day: %+v", r)
			}
			if s.open() != 1 {
				t.Fatal("the custom reminder is used up although nothing was written")
			}
			c.lift(s, thread, &broken)
			r = s.on(today.AddDays(1))
			if len(r.Reminders) != 1 || !strings.Contains(r.Reminders[0].Reason, "Custom reminder of Dec 23") || len(r.CallTasks) != 0 || len(s.Mailbox.Drafts()) != 1 || s.open() != 0 {
				t.Errorf("the next working day: %+v", r)
			}
		})
	}
}

func TestACustomReminderWhileACallTaskIsProposed(t *testing.T) {
	asked := []string{"2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22"}
	withdrawn := func(s *scene, words string) {
		s.t.Helper()
		if n := s.count("select count(*) from audit_events where event_type = 'review.superseded' and summary like $1", "%"+words+"%"); n != 1 {
			s.t.Errorf("%d audit records of the withdrawn proposal", n)
		}
	}
	t.Run("for a later day, and removed again", func(t *testing.T) {
		s := newScene(t, now)
		_, _, task := s.askedFor(today, asked...)
		if r := s.run(today); len(r.CallTasks) != 1 {
			t.Fatalf("no proposal: %+v", r)
		}
		s.reminds(task, monday)
		// Neither the queue nor the day's report goes on naming the proposal.
		s.waits(s.run(today), waitsForMonday)
		withdrawn(s, "staff set a custom reminder for a later day")

		s.forgets(task)
		r := s.run(today)
		if len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || len(r.Exceptions) != 0 {
			t.Errorf("after the reminder was removed: %+v", r)
		}
		if n := s.count("select count(*) from review_items where status = 'pending' and kind = 'clio_change'"); n != 1 {
			t.Errorf("%d proposals wait", n)
		}
	})
	t.Run("for today", func(t *testing.T) {
		s := newScene(t, now)
		_, _, task := s.askedFor(today, asked...)
		s.run(today)
		s.reminds(task, today)
		if r := s.run(today); len(r.Reminders) != 1 || len(r.CallTasks) != 0 || len(s.Mailbox.Drafts()) != 1 || s.open() != 0 {
			t.Errorf("report: %+v", r)
		}
		withdrawn(s, "a custom reminder is due today")
	})
	t.Run("about two tasks, of which one waits", func(t *testing.T) {
		s := newScene(t, now)
		_, matter, first := s.askedFor(today, asked...)
		second := s.task(matter, "Follow up with seller attorney re: deposit receipt")
		for _, waiting := range []string{first, second} {
			other := map[string]string{first: "deposit receipt", second: "signed contract"}[waiting]
			if r := s.run(today); len(r.CallTasks) != 1 || r.CallTasks[0].Title != "Call Dana Pike - signed contract; deposit receipt" {
				t.Fatalf("no proposal about both: %+v", r)
			}
			s.reminds(waiting, monday)
			if r := s.run(today); len(r.CallTasks) != 1 || r.CallTasks[0].Title != "Call Dana Pike - "+other || len(r.Exceptions) != 1 {
				t.Errorf("only %s is left to call about: %+v", other, r)
			}
			if n := s.count("select count(*) from review_items where status = 'pending' and kind = 'clio_change'"); n != 1 {
				t.Errorf("%d proposals wait", n)
			}
			s.exec("update review_items set status = 'superseded' where status = 'pending'")
			s.forgets(waiting)
		}
	})
}

func TestACustomReminderThatIsRemovedBeforeItsDay(t *testing.T) {
	s := newScene(t, now)
	_, _, task := s.askedFor(today, "2026-12-18", "2026-12-21")
	s.reminds(task, monday)
	s.waits(s.run(today), waitsForMonday)
	s.forgets(task)
	r := s.run(today)
	if len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 || len(r.Exceptions) != 0 || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("the everyday rule is not back at the next check: %+v", r)
	}
}

// Two tasks about one person on one matter are one follow-up. The one that waits is left out of it.
func TestOneOfTwoTasksWaits(t *testing.T) {
	s := newScene(t, now)
	_, matter, first := s.askedFor(today, "2026-12-18", "2026-12-21")
	s.task(matter, "Follow up with seller attorney re: deposit receipt")
	s.reminds(first, monday)
	r := s.run(today)
	if len(r.Reminders) != 1 || !strings.HasPrefix(r.Reminders[0].Reason, "deposit receipt") || strings.Contains(r.Reminders[0].Reason, "signed contract") {
		t.Fatalf("reminders: %+v", r.Reminders)
	}
	if len(r.Exceptions) != 1 || r.Exceptions[0].Task != clearTask || r.Exceptions[0].Detail != waitsForMonday {
		t.Errorf("exceptions: %+v", r.Exceptions)
	}
	if r.Counts != (core.ReportCounts{TasksRetrieved: 2, FollowUpsKept: 1, FollowUpsSkipped: 1}) {
		t.Errorf("counts: %+v", r.Counts)
	}
}

// Staff set the custom reminder after the day's reminder was drafted. The draft is theirs to send
// or to delete, and the day's report keeps its line. One that still waits on the custom day is the
// reminder: no second one is written beside it.
func TestACustomReminderAfterTodaysDraft(t *testing.T) {
	s := newScene(t, now)
	_, _, task := s.askedFor(today, "2026-12-18", "2026-12-21")
	s.run(today)
	s.reminds(task, monday)
	r := s.run(today)
	if len(s.Mailbox.Drafts()) != 1 || len(r.Reminders) != 1 || len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "custom_reminder" {
		t.Errorf("the same day: %d drafts, %+v", len(s.Mailbox.Drafts()), r)
	}
	if r := s.on(today.AddDays(1)); len(r.Reminders) != 0 || len(r.Exceptions) != 1 {
		t.Errorf("the day after: %+v", r)
	}
	r = s.on(monday)
	if len(s.Mailbox.Drafts()) != 1 || len(r.Reminders) != 1 || !strings.Contains(r.Reminders[0].Reason, "is still waiting in Gmail") || s.open() != 0 {
		t.Errorf("the custom day: %d drafts, %+v", len(s.Mailbox.Drafts()), r)
	}
}

// The person at the screen is faster than the monitor: the reminder is being written, or the
// follow-up waits for its first look, when they set the custom reminder.
func TestACustomReminderSetWhileTheMonitorIsAtWork(t *testing.T) {
	for name, sending := range map[string]bool{"as drafts": false, "sending": true} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			if sending {
				s.exec("update integrations set send_reminders = true")
			}
			_, _, task := s.askedFor(today, "2026-12-18", "2026-12-21")
			s.thinking(func() { s.reminds(task, monday) })
			s.run(today)
			s.waits(s.later(today), waitsForMonday)
			if len(s.Mailbox.Sent()) != 0 || s.open() != 1 {
				t.Errorf("%d sent, %d open", len(s.Mailbox.Sent()), s.open())
			}
		})
	}
}

// A reminder that was written to be sent and could not go out keeps the custom reminder open, and
// goes out on the next working day in place of the call task.
func TestACustomReminderThatCouldNotBeSentGoesOutTheNextDay(t *testing.T) {
	s, m := newSender(t, now)
	_, _, task := s.askedFor(today, "2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
	s.reminds(task, today)
	m.drafted = func(gmail.Client, gmail.Draft, core.Message) { s.Clock.Advance(9 * time.Hour) } // 7 PM: closed
	s.start(today)
	for range 3 {
		s.WaitForJobs(t)
		s.RunWaitingJobsNow(t)
	}
	s.WaitForJobs(t)
	s.sentBySystem(0, 1)
	r := s.on(today.AddDays(1))
	s.sentBySystem(1, 0)
	if len(r.Reminders) != 1 || !r.Reminders[0].Sent || len(r.CallTasks) != 0 || s.open() != 0 {
		t.Errorf("the next day: %+v", r)
	}
}

// A failing database must never look like a task without a custom reminder.
func TestACustomReminderThatCannotBeRead(t *testing.T) {
	s, f := newFaulty(t)
	_, _, task := s.askedFor(today, "2026-12-18", "2026-12-21")
	s.reminds(task, monday)
	f.arm(true, 0, 1, "from task_reminders")
	s.waits(s.run(today), waitsForMonday)
	if f.heal() != 1 {
		t.Error("the failure was not met")
	}
}

// Gmail or the AI stands in the way on the custom day. Nothing is written, no call task takes the
// reminder's place, and the custom reminder stays open for the next working day.
func TestTheCustomDayWithoutGmailOrTheAI(t *testing.T) {
	// last is the firm's last message, which the stand-in AI names as its evidence. Each case has its
	// own: the cases run at the same time.
	for name, c := range map[string]struct {
		breaks  func(s *scene, last string)
		repairs func(s *scene)
		source  string // of the report's error; "" when only a person is asked
	}{
		"Gmail is down": {func(s *scene, _ string) { s.Mailbox.SetRevoked(true) }, func(s *scene) { s.Mailbox.SetRevoked(false) }, "Gmail"},
		"the label is gone": {func(s *scene, _ string) { s.Mailbox.DeleteLabel(string(core.LabelTaskDraft)) },
			func(s *scene) { s.Mailbox.AddLabel(string(core.LabelTaskDraft)) }, "Gmail"},
		"the AI is down": {func(s *scene, _ string) { s.exec("update firms set ai_endpoint = 'http://127.0.0.1:1/v1'") }, func(s *scene) { s.script() }, "AI"},
		"the AI answers in a wrong form": {func(s *scene, _ string) { s.script(aifake.Answer{Content: "not json"}, aifake.Answer{Content: "{}"}) },
			func(s *scene) { s.script() }, "AI"},
		"the AI asks for a person": {func(s *scene, last string) {
			s.script(change(answer("no_reply", last, "", "We are following up on the contract."), `"requires_human_review":false`, `"requires_human_review":true`))
		}, func(s *scene) { s.script() }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			thread, _, task := s.askedFor(today, "2026-12-16", "2026-12-17", "2026-12-18", "2026-12-21")
			s.reminds(task, today)
			c.breaks(s, s.firstOf(thread))
			r := s.run(today)
			s.noDrafts()
			if len(r.Reminders)+len(r.CallTasks) != 0 || len(r.Exceptions) != 1 || c.source == "" && len(r.Errors) != 0 ||
				c.source != "" && (len(r.Errors) != 1 || r.Errors[0].Source != c.source) {
				t.Fatalf("the custom day: %+v", r)
			}
			if s.open() != 1 {
				t.Fatal("the custom reminder is used up although nothing was written")
			}
			c.repairs(s)
			r = s.on(today.AddDays(1))
			if len(r.Reminders) != 1 || !strings.Contains(r.Reminders[0].Reason, "Custom reminder of Dec 23") || len(r.CallTasks)+len(r.Errors)+len(r.Exceptions) != 0 ||
				len(s.Mailbox.Drafts()) != 1 || s.open() != 0 {
				t.Errorf("the next working day: %d drafts, %+v", len(s.Mailbox.Drafts()), r)
			}
		})
	}
}

// Clio numbers the tasks of each account by itself, so two firms can have a task with one id. The
// custom reminder of one firm holds nothing back at the other, and is not used up there.
func TestACustomReminderOfAnotherFirm(t *testing.T) {
	s := newScene(t, now)
	_, _, task := s.askedFor(today, "2026-12-18", "2026-12-21")
	other := s.DB.Firm(t, "Second Example")
	theirs := s.DB.User(t, other, "kim.park@second.example", "staff")
	const add = "insert into task_reminders (firm_id, provider_task_id, remind_on, set_by) values ($1, $2, $3, $4)"
	s.exec(add, other, task, monday, theirs)
	if r := s.run(today); len(r.Reminders) != 1 || strings.Contains(r.Reminders[0].Reason, "Custom") || len(r.Exceptions) != 0 || len(s.Mailbox.Drafts()) != 1 {
		t.Fatalf("with the other firm's reminder for Monday: %+v", r)
	}
	// Now both have one for the next day. Ours is written, and theirs stays theirs.
	tomorrow := today.AddDays(1)
	s.Mailbox.PersonSends(s.Mailbox.Drafts()[0].ID)
	s.exec("update task_reminders set remind_on = $1", tomorrow)
	s.reminds(task, tomorrow)
	if r := s.on(tomorrow); len(r.Reminders) != 1 || !strings.Contains(r.Reminders[0].Reason, "Custom reminder of Dec 24, set by Jordan Lee") {
		t.Errorf("the custom day: %+v", r)
	}
	if ours, open := s.count("select count(*) from task_reminders where firm_id = $1 and written_on = $2", s.FirmID, tomorrow),
		s.count("select count(*) from task_reminders where firm_id = $1 and written_on is null", other); ours != 1 || open != 1 {
		t.Errorf("written at our firm %d, open at the other %d; want one each", ours, open)
	}
}

// PRD 6A step 1 comes before step 11: a matter that is not followed up is not reminded on the
// custom day either, and the report gives that reason and not the custom reminder.
func TestACustomReminderOnAMatterThatIsNotFollowedUp(t *testing.T) {
	for name, on := range map[string]core.Date{"before its day": monday, "on its day": today} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			_, matter, task := s.askedFor(today, "2026-12-18", "2026-12-21")
			s.Clio.AddMatter(core.Matter{ProviderID: matter, DisplayNumber: "2026-0412", CustomFields: []core.CustomField{{Name: "DEAD", Value: "Yes"}}})
			s.reminds(task, on)
			r := s.run(today)
			s.noDrafts()
			if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "excluded_matter" || !strings.Contains(r.Exceptions[0].Detail, "DEAD") || len(r.Reminders)+len(r.CallTasks) != 0 {
				t.Errorf("report: %+v", r)
			}
			if s.open() != 1 {
				t.Error("the custom reminder is used up although nothing was written")
			}
		})
	}
}

// The draft of an earlier day waits to be sent on the custom day, and at the last look of that day
// it is held once more: the firm closes after the monitor looked at the clock, or staff complete one
// of the two tasks. Nothing went out, so the custom reminder is not used up. The next working day
// the draft goes out, and no call task takes its place (PRD 6A step 11).
func TestACustomReminderIsNotUsedUpByADraftThatIsHeldAgain(t *testing.T) {
	for _, name := range []string{"the firm closes", "a task is completed"} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var hook func() // runs once, while a look reads the matter's notes
			s, m := newSender(t, now, func(w *testkit.World) {
				open := w.Connectors.Clio
				w.Connectors.Clio = func(ctx context.Context, firmID string) (clio.Client, error) {
					client, err := open(ctx, firmID)
					return notesHook{client, func() {
						mu.Lock()
						run := hook
						hook = nil
						mu.Unlock()
						if run != nil {
							run()
						}
					}}, err
				}
			})
			_, matter, task := s.askedFor(today, "2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
			const other = "Follow up with seller attorney re: deposit receipt"
			second := s.task(matter, other)
			s.reminds(task, today)
			s.reminds(second, today)
			m.drafted = func(gmail.Client, gmail.Draft, core.Message) { s.Clock.Advance(9 * time.Hour) } // 7 PM: closed
			s.start(today)
			for range 3 {
				s.WaitForJobs(t)
				s.RunWaitingJobsNow(t)
			}
			s.WaitForJobs(t)
			s.sentBySystem(0, 1)

			// The next day, ten minutes before closing.
			tomorrow := today.AddDays(1)
			var met atomic.Bool
			if name == "the firm closes" {
				m.mu.Lock()
				m.looking = func() { met.Store(true); s.Clock.Advance(10 * time.Minute) }
				m.mu.Unlock()
			} else {
				mu.Lock()
				hook = func() {
					met.Store(true)
					due := today
					s.Clio.AddTask(core.Task{ProviderID: second, MatterProviderID: matter, Name: other, DueDate: &due, Complete: true})
				}
				mu.Unlock()
			}
			s.Clock.Advance(tomorrow.At(18, 50, newYork).Sub(s.Clock.Now()))
			r := s.run(tomorrow)
			if !met.Load() {
				t.Fatal("the moment of this test was not reached")
			}
			s.sentBySystem(0, 1)
			if len(r.Reminders) != 1 || r.Reminders[0].Sent || len(r.CallTasks) != 0 {
				t.Errorf("the custom day: %+v", r)
			}
			if n := s.count("select count(*) from task_reminders where provider_task_id = $1 and written_on is null", task); n != 1 {
				t.Error("the custom reminder is used up although nothing went out")
			}

			r = s.on(tomorrow.AddDays(1))
			s.sentBySystem(1, 0)
			if len(r.Reminders) != 1 || !r.Reminders[0].Sent || len(r.CallTasks) != 0 || s.sendings() != 1 {
				t.Errorf("the next working day: %+v", r)
			}
			if n := s.count("select count(*) from review_items where kind = 'clio_change'"); n != 0 {
				t.Errorf("%d call tasks proposed in place of the reminder", n)
			}
			if n := s.count("select count(*) from task_reminders where provider_task_id = $1 and written_on = $2", task, tomorrow.AddDays(1)); n != 1 {
				t.Error("the custom reminder is not recorded as written on the day it went out")
			}
		})
	}
}
