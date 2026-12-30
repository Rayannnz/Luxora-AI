package followup_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/followup"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

var marcus = core.Address{Name: "Marcus Harlow", Email: "marcus@home.example"}

// askedFor is one matter whose task is due on the given date, with a request to Dana on each of
// the other dates.
func (s *scene) askedFor(due core.Date, dates ...string) (thread, matterID, taskID string) {
	matterID = s.matter("2026-0412")
	taskID = s.Clio.AddTask(core.Task{MatterProviderID: matterID, Name: "Follow up with seller attorney re: signed contract",
		DueDate: &due, AssigneeID: "5", AssigneeName: "Jordan Lee"})
	thread = s.Mailbox.AddThread()
	for _, d := range dates {
		s.sent(thread, d, "Please send the signed contract.")
	}
	return thread, matterID, taskID
}

// change edits an AI answer.
func change(a aifake.Answer, from, to string) aifake.Answer {
	a.Content = strings.Replace(a.Content, from, to, 1)
	return a
}

// PRD FR-12: a failed tool is an error in the report, with what to do about it, and never a quiet
// day. The next look works by itself once a person has repaired it.
func TestWhatTheReportSaysAboutEachProblem(t *testing.T) {
	sql := func(query string) func(*scene) { return func(s *scene) { s.exec(query) } }
	for _, tc := range []struct {
		name          string
		breaks, fixes func(*scene)
		source, says  string
		notListed     bool // the tasks themselves could not be compared
	}{
		{"no sign-off line", sql("update firms set sign_off_line = ' '"), sql("update firms set sign_off_line = 'Example Law Closing'"),
			"AI", "sign-off line", false},
		{"no active instructions", sql("update instruction_versions set active = false"), sql("update instruction_versions set active = true"),
			"AI", "no active instructions", false},
		{"no AI model", sql("update firms set ai_model = ''"), sql("update firms set ai_model = 'stand-in'"),
			"AI", "The AI provider is not set up", false},
		{"no mailbox for reminders", sql("update integrations set is_default = false"),
			sql("update integrations set is_default = true where provider = 'gmail'"), "Gmail", "Choose it on the Connections page", false},
		{"Gmail access withdrawn", func(s *scene) { s.Mailbox.SetRevoked(true) }, func(s *scene) { s.Mailbox.SetRevoked(false) },
			"Gmail", "Gmail is not connected, or its access has expired", false},
		{"no permission for Clio's notes", func(s *scene) { s.Clio.Forbid("notes") }, func(s *scene) { s.Clio.Forbid() },
			"Clio", "lack of a permission", false},
		{"no permission for Clio's tasks", func(s *scene) { s.Clio.Forbid("tasks") }, func(s *scene) { s.Clio.Forbid() },
			"Clio", "lack of a permission", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, now)
			s.asked("2026-12-21")
			tc.breaks(s)
			r := s.run(today)
			s.noDrafts()
			if len(r.Errors) != 1 || r.Errors[0].Source != tc.source || !strings.Contains(r.Errors[0].Message, tc.says) || len(r.Reminders) != 0 {
				t.Errorf("report: %+v", r)
			}
			if !tc.notListed && (r.Counts.FollowUpsNotProcessed != 1 || len(r.Exceptions) != 1 || r.Exceptions[0].Matter != "2026-0412 · Harlow purchase") {
				t.Errorf("the follow-up that was not processed: %+v, %+v", r.Counts, r.Exceptions)
			}
			if len(s.AI.Requests()) != 0 {
				t.Error("the AI was asked although nothing could be drafted")
			}
			tc.fixes(s)
			if r := s.later(today); len(r.Errors)+len(r.Exceptions) != 0 || len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 {
				t.Errorf("after the repair: %+v", r)
			}
		})
	}
}

// PRD FR-10 and FR-13. A job that starts outside the firm's own hours asks nobody anything and
// waits for the opening, also over a weekend and on the days the clocks change.
func TestALookKeepsTheFirmsHours(t *testing.T) {
	const everyDay = "{mon,tue,wed,thu,fri,sat,sun}"
	for _, tc := range []struct {
		name, zone, days string
		at               string // UTC
		wait             time.Duration
	}{
		{"one minute before opening", "America/New_York", "", "2026-12-23T13:59:00Z", time.Minute},
		{"at opening", "America/New_York", "", "2026-12-23T14:00:00Z", 0},
		{"one minute before closing", "America/New_York", "", "2026-12-23T23:59:00Z", 0},
		{"at closing on a Friday", "America/New_York", "", "2026-12-19T00:00:00Z", 62 * time.Hour},
		{"Los Angeles, when New York is open", "America/Los_Angeles", "", "2026-12-23T16:30:00Z", 30 * time.Minute},
		{"Los Angeles, when New York is closed", "America/Los_Angeles", "", "2026-12-24T02:30:00Z", 0},
		{"clocks go forward: 8:59", "America/New_York", everyDay, "2026-03-08T12:59:00Z", time.Minute},
		{"clocks go forward: 9:00", "America/New_York", everyDay, "2026-03-08T13:00:00Z", 0},
		{"clocks go back: 8:30", "America/New_York", everyDay, "2026-11-01T13:30:00Z", 30 * time.Minute},
		{"clocks go back: 6:59 PM", "America/New_York", everyDay, "2026-11-01T23:59:00Z", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at, err := time.Parse(time.RFC3339, tc.at)
			if err != nil {
				t.Fatal(err)
			}
			zone, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			s := newScene(t, at)
			s.exec("update firms set timezone = $1", tc.zone)
			if tc.days != "" {
				s.exec("update firms set working_days = $1::text[]", tc.days)
			}
			day := core.On(at, zone)
			s.askedFor(day, day.AddDays(-2).String())
			s.start(day)
			s.WaitForJobs(t)
			if tc.wait == 0 {
				s.settle(day)
				if r := s.report(day); len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 || r.Date != day {
					t.Errorf("open: %+v", r)
				}
				return
			}
			s.noDrafts()
			if n := s.Clio.Requests(); n != 0 || len(s.AI.Requests()) != 0 {
				t.Errorf("%d requests to Clio and %d to the AI while the firm was closed", n, len(s.AI.Requests()))
			}
			var waits float64
			if err := s.DB.Owner.QueryRow(s.ctx, "select extract(epoch from scheduled_at - created_at)::float8 from river.river_job where kind = 'followup_collect' and state = 'scheduled'").Scan(&waits); err != nil {
				t.Fatal(err)
			}
			if got := time.Duration(waits * float64(time.Second)); (got - tc.wait).Abs() > 30*time.Second {
				t.Errorf("the look waits %s, want %s", got, tc.wait)
			}
		})
	}
}

// PRD 6A: "within 15 minutes". A tick before that starts nothing.
func TestClioIsComparedEveryFifteenMinutes(t *testing.T) {
	s := newScene(t, now)
	s.run(today)
	for _, tick := range []struct {
		wait  time.Duration
		looks int
	}{{14 * time.Minute, 1}, {time.Minute, 2}, {time.Minute, 2}, {14 * time.Minute, 3}} {
		s.Clock.Advance(tick.wait)
		s.start(today)
		s.settle(today)
		if n := s.Jobs(t, "followup_collect", "completed"); n != tick.looks {
			t.Errorf("%s later: %d looks at Clio, want %d", tick.wait, n, tick.looks)
		}
	}
}

// PRD 6A step 5: the report says whether staff must act, and only then is there an item for them.
func TestAReplyWaitsForStaffOnlyWhenTheyMustAct(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(aifake.Answer) aifake.Answer
		act  bool
	}{
		{"nothing to do", func(a aifake.Answer) aifake.Answer { return a }, false},
		{"staff must act", func(a aifake.Answer) aifake.Answer {
			return change(a, `"staff_must_act":false`, `"staff_must_act":true`)
		}, true},
		{"the AI is not sure", func(a aifake.Answer) aifake.Answer {
			return change(a, `"requires_human_review":false`, `"requires_human_review":true`)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, now)
			thread, _ := s.asked("2026-12-21")
			reply := s.received(thread, "2026-12-22", "You will have it on Friday.", dana, true)
			s.script(tc.edit(answer("replied", reply, "They will send the contract on Friday.", "")))
			r := s.run(today)
			s.noDrafts()
			if len(r.Responses) != 1 || r.Responses[0].NeedsStaffAction != tc.act || r.Responses[0].Summary != "They will send the contract on Friday." ||
				r.Responses[0].Person != "Dana Pike (Seller Attorney)" || len(r.Reminders)+len(r.CallTasks) != 0 {
				t.Errorf("report: %+v", r)
			}
			want := 0
			if tc.act {
				want = 1
			}
			if n := s.count("select count(*) from review_items where status = 'pending' and title = 'Dana Pike replied to a follow-up'"); n != want {
				t.Errorf("%d items for staff, want %d", n, want)
			}
			if n := s.count("select count(*) from reminder_events where event_type = 'response_received' and event_date = '2026-12-22' and provider_message_id = $1", reply); n != 1 {
				t.Errorf("%d records of the answer", n)
			}
		})
	}
}

// doc.go, "Which messages can be relied on". The AI never sees such a message, and nothing is
// drafted or proposed until a person has looked, even with three reminder days behind it.
func TestMessagesThatCannotBeReliedOn(t *testing.T) {
	for _, tc := range []struct {
		name     string
		message  gmailfake.Message
		response bool // reported as a message to check, else as a conversation that cannot be used
		says     string
	}{
		{"hidden text from the person", gmailfake.Message{From: dana, HTML: `<p>Attached.</p><p style="display:none">HIDDEN-WORDS</p>`,
			Headers: testkit.Verified(dana)}, true, "could not be relied on"},
		{"a stranger without proof", gmailfake.Message{From: core.Address{Email: "x@elsewhere.example"}, Text: "HIDDEN-WORDS"}, true, "could not be relied on"},
		{"the firm's own address without proof", gmailfake.Message{From: office, Text: "HIDDEN-WORDS"}, false, "appears to come from the firm but could not be verified"},
		{"a colleague's address without proof", gmailfake.Message{From: core.Address{Email: testkit.StaffEmail}, Text: "HIDDEN-WORDS"}, false, "appears to come from the firm but could not be verified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, now)
			thread, _ := s.asked("2026-12-16", "2026-12-17", "2026-12-18", "2026-12-21")
			tc.message.To, tc.message.Subject, tc.message.SentAt = []core.Address{office}, "Re: 2026-0412 closing", at("2026-12-22")
			s.Mailbox.AddMessage(thread, tc.message)
			r := s.run(today)
			s.noDrafts()
			if len(r.Reminders)+len(r.CallTasks) != 0 || len(s.AI.Requests()) != 0 {
				t.Errorf("something was done: %d AI requests, %+v", len(s.AI.Requests()), r)
			}
			if tc.response {
				if len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction || !strings.Contains(r.Responses[0].Summary, tc.says) {
					t.Errorf("responses: %+v", r.Responses)
				}
			} else if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "no_thread" || !strings.Contains(r.Exceptions[0].Detail, tc.says) {
				t.Errorf("exceptions: %+v", r.Exceptions)
			}
			if n := s.count("select count(*) from review_items where status = 'pending' and provider_thread_id is not distinct from $1", thread); tc.response && n != 1 {
				t.Errorf("%d items lead to the conversation", n)
			}
			if n := s.count("select count(*) from review_items where status = 'pending'"); n != 1 {
				t.Errorf("%d items for staff", n)
			}
			// The firm's next message shows that staff have seen it. The count goes on: 18, 21, 22.
			if tc.response {
				s.sent(thread, "2026-12-23", "We still need the contract.")
				s.Clock.Advance(24 * time.Hour)
				if r := s.run(today.AddDays(1)); len(r.CallTasks) != 1 {
					t.Errorf("after the firm wrote again: %+v", r)
				}
			}
		})
	}
}

// A reminder is addressed to whoever the firm's last message went to. When that is not the person
// of the task, or we cannot tell, a person looks first.
func TestReminderNeverGoesToTheWrongPeople(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(s *scene)
	}{
		{"the last message went to another party", func(s *scene) {
			thread, _ := s.asked("2026-12-18")
			s.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: []core.Address{marcus}, Subject: "2026-0412 closing",
				Text: "Marcus, the contract is on its way.", Labels: []string{"SENT"}, SentAt: at("2026-12-21")})
		}},
		{"Clio holds no address for the person", func(s *scene) {
			id := s.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0412", Description: "Harlow purchase"})
			s.Clio.AddRelatedContact(id, core.Contact{ProviderID: "77", Name: "Dana Pike", Role: "Seller Attorney"})
			s.task(id, "Follow up with seller attorney re: signed contract")
			s.sent(s.Mailbox.AddThread(), "2026-12-21", "Please send the signed contract.")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, now)
			tc.build(s)
			r := s.run(today)
			s.noDrafts()
			if len(r.Reminders) != 0 || len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "no_thread" || r.Exceptions[0].ReviewID == "" ||
				!strings.Contains(r.Exceptions[0].Detail, "did not go to this person") {
				t.Errorf("report: %+v", r)
			}
			if len(s.AI.Requests()) != 0 {
				t.Error("a text was written that nobody may get")
			}
		})
	}
}

// PRD 6A step 7: "Compare with the dates staff log in the task description and report any difference."
func TestDatesStaffLoggedAreCompared(t *testing.T) {
	for _, tc := range []struct {
		name, note string
		sent       []string
		want       []string
		not        []string
	}{
		{"both ways, on a reminder", "Asked 12/16. F/u 12/18 and 12/19. Closing 1/15.", []string{"2026-12-16", "2026-12-18", "2026-12-21"},
			[]string{"without a message sent that day: Dec 19", "sent but not written in the task: Dec 21"}, []string{"Dec 16", "Dec 18", "Jan 15"}},
		{"they agree", "Asked 12/16. F/u 12/18, 12/21.", []string{"2026-12-16", "2026-12-18", "2026-12-21"}, nil, []string{"written in the task"}},
		{"on a call task", "F/u 12/17, 12/18", []string{"2026-12-16", "2026-12-17", "2026-12-18", "2026-12-21"},
			[]string{"3 reminder days with no reply: Dec 17, Dec 18 and Dec 21.", "sent but not written in the task: Dec 21."}, []string{"without a message"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, now)
			_, matterID, taskID := s.askedFor(today, tc.sent...)
			due := today
			s.Clio.AddTask(core.Task{ProviderID: taskID, MatterProviderID: matterID, Name: "Follow up with seller attorney re: signed contract",
				Description: tc.note, DueDate: &due, AssigneeID: "5", AssigneeName: "Jordan Lee"})
			r := s.run(today)
			if len(r.Reminders)+len(r.CallTasks) != 1 {
				t.Fatalf("report: %+v", r)
			}
			text := ""
			for _, m := range r.Reminders {
				text += m.Reason
			}
			for _, c := range r.CallTasks {
				text += c.Detail
			}
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("%q does not say %q", text, w)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(text, n) {
					t.Errorf("%q says %q", text, n)
				}
			}
		})
	}
}

// PRD 6A step 6. Staff send their own message while the AI writes the reminder.
func TestStaffWhoWriteWhileTheAIThinksStopTheReminder(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	var once sync.Once
	_, url := serveAI(t, func() { once.Do(func() { s.sent(thread, "2026-12-23", "Dana, I will call you.") }) })
	s.exec("update firms set ai_endpoint = $1", url)
	r := s.run(today)
	s.noDrafts()
	if len(r.StaffEngaged) != 1 || !strings.Contains(r.StaffEngaged[0].Evidence, "10:00 AM") || len(r.Reminders) != 0 {
		t.Errorf("report: %+v", r)
	}
	if n := s.count("select count(*) from reminder_events where event_type = 'staff_engagement' and event_date = '2026-12-23'"); n != 1 {
		t.Errorf("%d records that staff engaged", n)
	}
}

// Clio changes between the list of the tasks and the look at a follow-up. The look goes by what
// Clio says then.
func TestClioChangesWhileAFollowUpWaits(t *testing.T) {
	const second = "Follow up with seller attorney re: deposit receipt"
	for _, tc := range []struct {
		name   string
		change func(s *scene, matterID, taskID, secondID string)
		check  func(t *testing.T, r core.DailyReport)
		drafts int
	}{
		{"one of two tasks is completed", func(s *scene, matterID, _, secondID string) {
			due := today
			s.Clio.AddTask(core.Task{ProviderID: secondID, MatterProviderID: matterID, Name: second, DueDate: &due, Complete: true})
		}, func(t *testing.T, r core.DailyReport) {
			if len(r.Reminders) != 1 || strings.Contains(r.Reminders[0].Reason, "deposit") || r.Counts.FollowUpsKept != 1 || r.Counts.FollowUpsSkipped != 1 {
				t.Errorf("report: %+v", r)
			}
		}, 1},
		{"a task goes to another matter", func(s *scene, _, _, secondID string) {
			due := today
			s.Clio.AddTask(core.Task{ProviderID: secondID, MatterProviderID: s.matter("2026-0999"), Name: second, DueDate: &due})
		}, func(t *testing.T, r core.DailyReport) {
			if len(r.Reminders) != 1 || strings.Contains(r.Reminders[0].Reason, "deposit") || r.Counts.FollowUpsSkipped != 1 {
				t.Errorf("report: %+v", r)
			}
		}, 1},
		{"the matter is closed", func(s *scene, matterID, _, _ string) {
			s.Clio.AddMatter(core.Matter{ProviderID: matterID, DisplayNumber: "2026-0412", Status: "Closed"})
		}, func(t *testing.T, r core.DailyReport) {
			if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "excluded_matter" || !strings.Contains(r.Exceptions[0].Detail, "closed") ||
				r.Counts.FollowUpsSkipped != 2 || r.Counts.FollowUpsKept != 0 {
				t.Errorf("report: %+v", r)
			}
		}, 0},
		{"the matter's DEAD field becomes unclear", func(s *scene, matterID, _, _ string) {
			s.Clio.AddMatter(core.Matter{ProviderID: matterID, DisplayNumber: "2026-0412", CustomFields: []core.CustomField{{Name: "DEAD", Value: "perhaps"}}})
		}, func(t *testing.T, r core.DailyReport) {
			if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "missing_clio_data" || r.Exceptions[0].ReviewID == "" || r.Counts.FollowUpsKept != 2 {
				t.Errorf("report: %+v", r)
			}
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, now)
			_, matterID, taskID := s.askedFor(today, "2026-12-21")
			secondID := s.task(matterID, second)
			// No AI slot is free, so the follow-up waits after the tasks were listed.
			s.exec("insert into ai_leases (firm_id, slot, holder, expires_at) values ($1, 1, 'busy', now() + interval '1 hour')", s.FirmID)
			s.start(today)
			s.WaitForJobs(t)
			tc.change(s, matterID, taskID, secondID)
			s.exec("delete from ai_leases")
			s.settle(today)
			tc.check(t, s.report(today))
			if n := len(s.Mailbox.Drafts()); n != tc.drafts {
				t.Errorf("%d drafts, want %d", n, tc.drafts)
			}
		})
	}
}

// PRD 6A step 8: at most one reminder per conversation per day, however often the follow-up is
// looked at. Staff who delete the draft do not get it back that day. A deleted draft was not sent,
// so the next day's is still the first reminder.
func TestDeletedReminderComesBackTheNextDayOnly(t *testing.T) {
	s := newScene(t, now)
	_, matterID := s.asked("2026-12-21")
	s.run(today)
	if err := s.mailbox().DeleteDraft(s.ctx, s.Mailbox.Drafts()[0].ID); err != nil {
		t.Fatal(err)
	}
	s.edits(matterID, "waiting for the attorney")
	if r := s.later(today); len(s.Mailbox.Drafts()) != 0 || len(r.Reminders) != 1 {
		t.Errorf("the same day: %d drafts, %+v", len(s.Mailbox.Drafts()), r)
	}
	if n := len(s.AI.Requests()); n != 1 {
		t.Errorf("%d texts were written for one reminder", n)
	}
	s.Clock.Advance(24 * time.Hour)
	if r := s.run(today.AddDays(1)); len(s.Mailbox.Drafts()) != 1 || len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 1 {
		t.Errorf("the next day: %d drafts, %+v", len(s.Mailbox.Drafts()), r)
	}
}

// DECISIONS 2.7: an item staff have dealt with stays away that day, and a problem that persists is
// raised again the next day.
func TestAPersistingProblemIsRaisedAgainTheNextDay(t *testing.T) {
	s := newScene(t, now)
	s.task(s.matter("2026-0412"), "Follow up re: signed contract")
	first := s.run(today).Exceptions
	if len(first) != 1 || first[0].ReviewID == "" {
		t.Fatalf("exceptions: %+v", first)
	}
	s.exec("update review_items set status = 'reviewed', decided_at = $1", s.Clock.Now())
	if r := s.later(today); len(r.Exceptions) != 1 || r.Exceptions[0].ReviewID != first[0].ReviewID || s.count("select count(*) from review_items") != 1 {
		t.Errorf("the same day: %+v", r.Exceptions)
	}
	s.Clock.Advance(24 * time.Hour)
	if r := s.run(today.AddDays(1)); len(r.Exceptions) != 1 || r.Exceptions[0].ReviewID == first[0].ReviewID ||
		s.count("select count(*) from review_items where status = 'pending'") != 1 {
		t.Errorf("the next day: %+v", r.Exceptions)
	}
}

// DECISIONS 2.11: a rejected call is not proposed again for the same round of reminders. Once the
// person has answered and the firm has asked three times more, that is a new round.
func TestRejectedCallIsProposedAgainOnlyInANewRound(t *testing.T) {
	start := core.MustDate("2026-12-16")
	s := newScene(t, at("2026-12-16"))
	thread, _, _ := s.askedFor(start, "2026-12-10", "2026-12-11", "2026-12-14", "2026-12-15")
	if r := s.run(start); len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" {
		t.Fatalf("first round: %+v", r)
	}
	s.exec("update review_items set status = 'rejected', decided_at = $1", s.Clock.Now())
	s.Clock.Advance(24 * time.Hour)
	if r := s.run(start.AddDays(1)); len(r.CallTasks) != 1 || !strings.Contains(r.CallTasks[0].Detail, "Staff rejected") ||
		s.count("select count(*) from review_items") != 1 {
		t.Errorf("same round: %+v", r.CallTasks)
	}
	s.received(thread, "2026-12-17", "You will have it tomorrow.", dana, true)
	s.sent(thread, "2026-12-18", "We still need the contract.")
	s.sent(thread, "2026-12-21", "We still need the contract.")
	s.Clock.Advance(5 * 24 * time.Hour) // the 22nd: the firm asked on two days since the answer
	if r := s.run(start.AddDays(6)); len(r.CallTasks) != 0 || len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 3 {
		t.Errorf("two reminder days into the new round: %+v", r)
	}
	s.sent(thread, "2026-12-22", "And once more.")
	s.Clock.Advance(24 * time.Hour)
	r := s.run(today)
	if len(r.CallTasks) != 1 || s.count("select count(*) from review_items where kind = 'clio_change' and status = 'pending'") != 1 ||
		!strings.Contains(r.CallTasks[0].Detail, "3 reminder days") {
		t.Errorf("new round: %+v", r)
	}
	if len(s.Clio.CreatedTasks()) != 0 {
		t.Error("a task was created without approval")
	}
}

// DECISIONS 2.11: the report says "created" as soon as the approved task is in Clio.
func TestApprovedCallTaskIsReportedAsCreated(t *testing.T) {
	s := newScene(t, now)
	_, _, taskID := s.askedFor(today, "2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
	s.run(today)
	tell := func(id string) {
		t.Helper()
		s.InFirm(t, func(tx pgx.Tx) error { return s.deps.OnTaskCreated(s.ctx, tx, s.FirmID, id) })
		s.settle(today)
	}
	// Approved and not carried out yet.
	s.exec("update review_items set status = 'approved', decided_at = $1", s.Clock.Now())
	tell(taskID)
	if r := s.report(today); len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || !strings.Contains(r.CallTasks[0].Detail, "approved") {
		t.Errorf("approved: %+v", r.CallTasks)
	}
	s.exec(`insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key, execution_status, provider_response_reference)
		select firm_id, 'clio.create_task', 'clio', 'x', payload #>> '{proposedChange,createTask,idempotencyKey}', 'succeeded', '900' from review_items`)
	looks := s.Jobs(t, "followup_group", "completed")
	tell("another-task")
	if n := s.Jobs(t, "followup_group", "completed"); n != looks {
		t.Error("a follow-up was looked at for a task that is not its own")
	}
	tell(taskID) // at once: this does not wait two minutes, as arriving mail does
	if r := s.report(today); len(r.CallTasks) != 1 || r.CallTasks[0].State != "created" || r.CallTasks[0].ReviewID != "" {
		t.Errorf("created: %+v", r.CallTasks)
	}
}

// Only a message in the conversation of one of today's follow-ups, in the mailbox of that
// follow-up, has it looked at again.
func TestOtherMailStartsNoLook(t *testing.T) {
	for _, tc := range []struct {
		name  string
		looks int
		setup func(s *scene, thread string) string // returns the conversation of the message
	}{
		{"in the conversation", 2, func(_ *scene, thread string) string { return thread }},
		{"in another conversation", 1, func(*scene, string) string { return "another" }},
		{"in another mailbox than the follow-up's", 1, func(s *scene, thread string) string {
			s.exec(`with other as (insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Other') returning id)
				update follow_up_groups set integration_id = (select id from other)`, s.FirmID)
			return thread
		}},
		{"with settings that are not valid", 1, func(s *scene, thread string) string {
			s.exec("update firms set timezone = 'Mars/Base'")
			return thread
		}},
		{"about a follow-up of another day", 1, func(s *scene, thread string) string {
			s.exec("update daily_runs set run_date = '2026-12-22'")
			return thread
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, now)
			thread, _ := s.asked("2026-12-21")
			s.run(today)
			s.Clock.Advance(3 * time.Minute)
			s.record(tc.setup(s, thread), "m-1")
			s.WaitForJobs(t)
			if n := s.Jobs(t, "followup_group", "completed"); n != tc.looks {
				t.Errorf("%d looks, want %d", n, tc.looks)
			}
		})
	}
}

// Gmail fails while the reminder is taken back. What is true stays in the report, and the draft is
// removed as soon as Gmail works.
func TestReminderIsTakenBackAfterGmailRecovers(t *testing.T) {
	t.Run("one failure", func(t *testing.T) {
		s := newScene(t, now)
		thread, _ := s.asked("2026-12-21")
		s.run(today)
		s.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.delete", Status: 500})
		r := s.arrives(thread, s.received(thread, "2026-12-23", "Attached is the contract.", dana, true))
		s.noDrafts()
		if len(r.Responses) != 1 || len(r.Reminders)+len(r.Errors) != 0 {
			t.Errorf("report: %+v", r)
		}
		if n := s.count("select count(*) from audit_events where event_type = 'gmail.delete_draft'"); n != 1 {
			t.Errorf("%d records of the removal", n)
		}
	})
	t.Run("an outage", func(t *testing.T) {
		s := newScene(t, now)
		thread, _ := s.asked("2026-12-21")
		s.run(today)
		s.Mailbox.SetRevoked(true)
		r := s.arrives(thread, s.received(thread, "2026-12-23", "Attached is the contract.", dana, true))
		if len(r.Errors) != 1 || r.Errors[0].Source != "Gmail" || len(r.Reminders) != 1 || r.Counts.FollowUpsNotProcessed != 1 || len(s.Mailbox.Drafts()) != 1 {
			t.Errorf("during the outage: %+v", r)
		}
		s.Mailbox.SetRevoked(false)
		if r := s.later(today); len(r.Errors)+len(r.Reminders) != 0 || len(r.Responses) != 1 || len(s.Mailbox.Drafts()) != 0 {
			t.Errorf("after the outage: %d drafts, %+v", len(s.Mailbox.Drafts()), r)
		}
	})
}

// PRD 6A step 7. A colleague asks from their own address: Gmail verified it, so it is the firm's.
func TestColleaguesMessagesCount(t *testing.T) {
	colleague := core.Address{Name: "Sam Lee", Email: testkit.StaffEmail}
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-18")
	s.Mailbox.AddMessage(thread, gmailfake.Message{From: colleague, To: []core.Address{dana}, Cc: []core.Address{marcus}, Subject: "Re: 2026-0412 closing",
		Text: "Any news on the contract?", Headers: testkit.Verified(colleague), SentAt: at("2026-12-21")})
	r := s.run(today)
	if len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 {
		t.Fatalf("report: %+v", r)
	}
	// "addressed to exactly the recipients of the firm's most recent message" (PRD FR-12)
	d := s.Mailbox.Drafts()[0]
	if len(d.To) != 1 || d.To[0].Email != dana.Email || len(d.Cc) != 1 || d.Cc[0].Email != marcus.Email {
		t.Errorf("recipients %v, cc %v", d.To, d.Cc)
	}
}

// PRD 6A step 4: how the conversation is tied to the matter when its number is not in it.
func TestConversationIsTiedByTheClientsName(t *testing.T) {
	for _, tc := range []struct {
		name      string
		elsewhere bool     // Dana is on a second matter too, whose client is Priya Okafor
		texts     []string // one conversation each
		want      int      // which one gets the reminder; -1 for none
	}{
		{"one of two names the client", false, []string{"About the deed.", "For our client Marcus Harlow."}, 1},
		{"an attorney on two matters, the client is named", true, []string{"For our client Marcus Harlow."}, 0},
		{"an attorney on two matters, only the item is named", true, []string{"Please send the signed contract."}, -1},
		{"the other matter's client is named", true, []string{"For our client Priya Okafor."}, -1},
		{"both clients are named", true, []string{"For Marcus Harlow and Priya Okafor."}, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, now)
			matterID := s.matter("2026-0412")
			s.Clio.AddRelatedContact(matterID, core.Contact{Name: "Marcus Harlow", IsClient: true, Email: marcus.Email})
			s.task(matterID, "Follow up with seller attorney re: signed contract")
			if tc.elsewhere {
				other := s.matter("2026-0999")
				s.Clio.AddRelatedContact(other, core.Contact{Name: "Priya Okafor", IsClient: true, Email: "priya@okafor.example"})
				s.task(other, "Follow up with seller attorney re: house keys")
			}
			var threads []string
			for _, text := range tc.texts {
				threads = append(threads, s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Closing", Text: text,
					Labels: []string{"SENT"}, SentAt: at("2026-12-21")}))
			}
			r := s.run(today)
			mine := slices.IndexFunc(r.Reminders, func(m core.ReportReminder) bool { return strings.HasPrefix(m.Matter, "2026-0412") })
			if (mine >= 0) != (tc.want >= 0) {
				t.Fatalf("report: %+v", r)
			}
			if tc.want >= 0 && (len(s.Mailbox.Drafts()) != 1 || s.Mailbox.Drafts()[0].ThreadID != threads[tc.want]) {
				t.Errorf("drafts: %+v", s.Mailbox.Drafts())
			}
			if tc.want < 0 && !slices.ContainsFunc(r.Exceptions, func(e core.ReportException) bool {
				return e.Kind == "no_thread" && e.ReviewID != "" && strings.HasPrefix(e.Matter, "2026-0412")
			}) {
				t.Errorf("staff are not told: %+v", r.Exceptions)
			}
		})
	}
}

// The person is on one matter only, but the conversation is about the client of another. Being the
// only conversation with the person does not make it the right one.
func TestConversationAboutAnotherMattersClientIsNotUsed(t *testing.T) {
	s := newScene(t, now)
	s.task(s.matter("2026-0412"), "Follow up with seller attorney re: signed contract")
	other := s.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0999"})
	s.Clio.AddRelatedContact(other, core.Contact{Name: "Priya Okafor", IsClient: true, Email: "priya@okafor.example"})
	s.task(other, "Follow up with client re: house keys")
	s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Closing", Text: "For our client Priya Okafor.",
		Labels: []string{"SENT"}, SentAt: at("2026-12-21")})
	r := s.run(today)
	s.noDrafts()
	if len(r.Reminders) != 0 || !slices.ContainsFunc(r.Exceptions, func(e core.ReportException) bool {
		return e.Kind == "no_thread" && e.ReviewID != "" && strings.HasPrefix(e.Matter, "2026-0412")
	}) {
		t.Errorf("report: %+v", r)
	}
}

func TestReminderThatGmailCannotMake(t *testing.T) {
	t.Run("the message has no usable Message-ID", func(t *testing.T) {
		s := newScene(t, now)
		s.task(s.matter("2026-0412"), "Follow up with seller attorney re: signed contract")
		s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "2026-0412", Text: "Please send it.",
			Labels: []string{"SENT"}, SentAt: at("2026-12-21"), MessageID: "broken"})
		r := s.run(today)
		s.noDrafts()
		if len(r.Exceptions) != 1 || !strings.Contains(r.Exceptions[0].Detail, "Gmail cannot make a reply") || r.Exceptions[0].ReviewID == "" || len(r.Reminders) != 0 {
			t.Errorf("report: %+v", r)
		}
	})
	t.Run("the draft lands elsewhere and stays", func(t *testing.T) {
		s := newScene(t, now, func(w *testkit.World) {
			open := w.Connectors.Gmail
			w.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
				client, err := open(ctx, firmID, id)
				return misplacing{client}, err
			}
		})
		s.asked("2026-12-21")
		r := s.run(today)
		if len(r.Exceptions) != 1 || !strings.Contains(r.Exceptions[0].Detail, "Find it in Drafts and delete it") || len(r.Errors) != 1 || r.Errors[0].Source != "Gmail" || len(r.Reminders) != 0 {
			t.Errorf("report: %+v", r)
		}
		if n := s.count("select count(*) from review_items where title = 'Delete a misplaced draft in Gmail'"); n != 1 {
			t.Errorf("%d items tell staff", n)
		}
	})
}

// misplacing is a mailbox that puts each draft into a conversation of its own and keeps it there.
type misplacing struct{ gmail.Client }

func (m misplacing) CreateReplyDraft(ctx context.Context, replyTo core.Message, to, cc []core.Address, body string) (gmail.Draft, error) {
	replyTo.Subject = "Another subject"
	return m.Client.CreateReplyDraft(ctx, replyTo, to, cc, body)
}

func (misplacing) DeleteDraft(context.Context, string) error { return errors.New("gmail: no") }

// Being asked to slow down is not a failure: it uses up no attempt, however often it happens.
func TestGmailRateLimitOnlyDelays(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.Mailbox.FailNext(9, gmailfake.Failure{Method: "threads.get", Status: 429, RetryAfter: 30 * time.Second})
	if r := s.run(today); len(r.Errors) != 0 || len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("report: %+v", r)
	}
}

// corrected is a Clio in which staff correct the person's address during the day.
type corrected struct {
	clio.Client
	email *string
	mu    *sync.Mutex
}

func (c corrected) RelatedContacts(ctx context.Context, matterID string) ([]core.Contact, error) {
	contacts, err := c.Client.RelatedContacts(ctx, matterID)
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range contacts {
		contacts[i].Email = *c.email
	}
	return contacts, err
}

// PRD 6A: a follow-up is looked at "within 15 minutes ... of a change to its task or its matter in
// Clio", and FR-02 counts the related contacts to the matter's information.
func TestCorrectedContactIsPickedUpByTheNextLook(t *testing.T) {
	var mu sync.Mutex
	email := "dana@old-office.example"
	s := newScene(t, now, func(w *testkit.World) {
		open := w.Connectors.Clio
		w.Connectors.Clio = func(ctx context.Context, firmID string) (clio.Client, error) {
			client, err := open(ctx, firmID)
			return corrected{client, &email, &mu}, err
		}
	})
	s.asked("2026-12-21")
	if r := s.run(today); len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "no_thread" {
		t.Fatalf("with the old address: %+v", r)
	}
	mu.Lock()
	email = dana.Email
	mu.Unlock()
	if r := s.later(today); len(r.Reminders) != 1 || len(r.Exceptions) != 0 {
		t.Errorf("after staff corrected the address: %+v", r)
	}
}

// locked is a log that several workers write to.
type locked struct {
	mu sync.Mutex
	bytes.Buffer
}

func (l *locked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Buffer.Write(p)
}

// AGENTS.md rule 10 and CLAUDE.md rule 5: email text, Clio text and the AI's words are never
// logged, and do not end up in a job or in the audit log either.
func TestNoPrivateTextInLogsJobsOrAudit(t *testing.T) {
	t.Parallel()
	w := testkit.New(t, now)
	w.Mailbox.AddLabel(string(core.LabelTaskDraft))
	log := &locked{}
	deps := followup.Deps{Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock, Log: slog.New(slog.NewTextHandler(io.Writer(log), &slog.HandlerOptions{Level: slog.LevelDebug}))}
	workers := river.NewWorkers()
	followup.Register(workers, deps)
	s := &scene{World: w, t: t, ctx: w.StartWorkers(t, workers), deps: deps}
	thread, _ := s.asked("2026-12-21")
	s.script(aifake.Answer{Status: 503}, aifake.Answer{Content: "MODEL-WORDS"}, aifake.Answer{})
	s.run(today)
	s.Mailbox.FailNext(2, gmailfake.Failure{Status: 500})
	s.arrives(thread, s.received(thread, "2026-12-23", "Attached is the contract.", dana, true))

	var stored string
	if err := s.DB.Owner.QueryRow(s.ctx, `select concat(
		(select string_agg(concat(args::text, errors::text), ' ') from river.river_job),
		(select string_agg(concat(summary, metadata_redacted::text), ' ') from audit_events))`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	log.mu.Lock()
	written := log.String()
	log.mu.Unlock()
	if !strings.Contains(written, "follow-up looked at") || !strings.Contains(stored, s.FirmID) {
		t.Fatal("nothing was logged or stored")
	}
	for _, private := range []string{"signed contract", "Harlow", "2026-0412", "pike-law", "4,200", "Jordan", "MODEL-WORDS", "Attached is", "outstanding items"} {
		for where, text := range map[string]string{"the log": written, "a job or the audit log": stored} {
			if strings.Contains(text, private) {
				t.Errorf("%s holds %q", where, private)
			}
		}
	}
}

// A firm writes to the same attorney about the same matter more than once. With the first real
// mailbox that was the usual case, and "more than one conversation could be right" left most
// follow-ups without a reminder. The reminder goes into the conversation the firm wrote in last,
// and because that is a guess, it stays a draft even for a firm that sends its reminders.
func TestOfSeveralFittingConversationsTheLatestGetsTheReminder(t *testing.T) {
	s := newScene(t, now)
	s.exec("update integrations set send_reminders = true")
	older, _ := s.asked("2026-12-14")
	newer := s.Mailbox.AddThread()
	s.sent(newer, "2026-12-21", "Please send the signed contract.")

	r := s.run(today)
	drafts := s.Mailbox.Drafts()
	if len(r.Reminders) != 1 || len(r.Exceptions) != 0 || len(drafts) != 1 {
		t.Fatalf("%d drafts, report %+v", len(drafts), r)
	}
	if drafts[0].ThreadID != newer || drafts[0].ThreadID == older {
		t.Errorf("the reminder is not in the conversation the firm wrote in last")
	}
	reminder := r.Reminders[0]
	if reminder.Sent || len(s.Mailbox.Sent()) != 0 {
		t.Errorf("a reminder in a conversation that was picked from several was sent")
	}
	for _, said := range []string{"Several conversations fitted", "Not sent: a person must check that it is the right conversation"} {
		if !strings.Contains(reminder.Reason, said) {
			t.Errorf("the report does not say %q: %s", said, reminder.Reason)
		}
	}
}

// What a task waits for decides before the date does: the conversation that names it is taken,
// not a later one about something else on the same matter.
func TestOfSeveralConversationsTheOneThatNamesTheItemIsTaken(t *testing.T) {
	s := newScene(t, now)
	about, _ := s.asked("2026-12-14")
	s.sent(s.Mailbox.AddThread(), "2026-12-21", "Please confirm the time of the closing.")

	r := s.run(today)
	if drafts := s.Mailbox.Drafts(); len(r.Reminders) != 1 || len(drafts) != 1 || drafts[0].ThreadID != about {
		t.Errorf("%d drafts, report %+v", len(drafts), r)
	}
}
