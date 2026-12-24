package followup_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/followup"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/testkit"
)

// PRD FR-12: a permission that Clio refuses does not come back by trying again. The report says so
// at the first look, without the minutes of retries that an outage gets.
func TestAMissingPermissionIsReportedAtOnce(t *testing.T) {
	for _, permission := range []string{"tasks", "notes"} {
		t.Run(permission, func(t *testing.T) {
			s := newScene(t, now)
			s.asked("2026-12-21")
			s.Clio.Forbid(permission)
			s.start(today)
			s.WaitForJobs(t) // nothing that waits for a retry is run
			if n := s.count("select count(*) from river.river_job where state = 'retryable'"); n != 0 {
				t.Errorf("%d jobs wait to be tried again", n)
			}
			if r := s.report(today); len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "lack of a permission") {
				t.Errorf("errors: %+v", r.Errors)
			}
		})
	}
}

// DECISIONS 2.8: a check that wakes up on a later day writes nothing into the day it belongs to.
func TestACheckLeftOverFromYesterdayWritesNothing(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.run(today)
	read := func() (report string) {
		t.Helper()
		if err := s.DB.Owner.QueryRow(context.Background(), "select report::text || checked_at from daily_runs").Scan(&report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	before := read()
	s.Clock.Advance(24 * time.Hour)
	s.InFirm(t, func(tx pgx.Tx) error {
		var run string
		if err := tx.QueryRow(s.ctx, "select id::text from daily_runs").Scan(&run); err != nil {
			return err
		}
		_, err := queue.Insert(s.ctx, tx, followup.CollectArgs{FirmID: s.FirmID, RunID: run}, nil)
		return err
	})
	s.WaitForJobs(t)
	if after := read(); after != before {
		t.Errorf("the report of %s changed the day after:\n%s\n%s", today, before, after)
	}
}

// PRD FR-12: without the firm's rule for the names of follow-up tasks nothing was checked. The report
// says so also on a day on which no task at all is due, when it would look like a quiet day.
func TestAMissingRuleIsReportedWhenNothingIsDue(t *testing.T) {
	s := newScene(t, now)
	s.exec("update firms set follow_up_task_rule = ''")
	if r := s.run(today); len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "follow-up task rule") {
		t.Errorf("errors: %+v", r.Errors)
	}
}

// PRD 6A: a follow-up is looked at again within 15 minutes of a change to its matter, and not only
// to its task or its person. Here the matter had a wrong number, so its conversation was not found.
func TestACorrectedMatterIsLookedAtAgain(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	matterID := s.matter("2026-9999")
	s.task(matterID, "Follow up with seller attorney re: survey")
	thread := s.Mailbox.AddThread()
	s.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "2026-0500 closing",
		Text: "Please send the survey map.", Labels: []string{"SENT"}, SentAt: at("2026-12-21")})
	if r := s.run(today); len(r.Reminders) != 1 || r.Reminders[0].Matter != "2026-0412 · Harlow purchase" || len(r.Exceptions) != 1 {
		t.Fatalf("before the correction: %+v", r)
	}
	s.Clio.AddMatter(core.Matter{ProviderID: matterID, DisplayNumber: "2026-0500", Description: "Harlow purchase", CustomFields: []core.CustomField{
		{Name: "LAW FIRM TELEPHONE", Value: "(555) 010-0142"}, {Name: "DEAD", Value: "No"}}}) // the fields as before: only the number differs
	if r := s.later(today); len(r.Reminders) != 2 || len(r.Exceptions) != 0 || len(s.Mailbox.Drafts()) != 2 {
		t.Errorf("after the correction: %d drafts, %+v", len(s.Mailbox.Drafts()), r)
	}
}

// Two tasks that name nobody are two problems, each with an item of its own.
func TestEachUnclearTaskHasItsOwnItem(t *testing.T) {
	s := newScene(t, now)
	matterID := s.matter("2026-0412")
	s.task(matterID, "Follow up with surveyor re: survey")
	s.task(matterID, "Follow up with broker re: invoice")
	r := s.run(today)
	if len(r.Exceptions) != 2 || r.Exceptions[0].ReviewID == r.Exceptions[1].ReviewID {
		t.Errorf("exceptions: %+v", r.Exceptions)
	}
	if n := s.count("select count(distinct payload ->> 'taskName') from review_items where status = 'pending'"); n != 2 {
		t.Errorf("%d tasks wait for a person, want 2", n)
	}
}

// DECISIONS 2.12: a message that was found to be an answer stays one, whatever the AI says when
// the person writes again.
func TestAnAnswerStaysAnAnswer(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	first := s.received(thread, "2026-12-22", "The contract is attached.", dana, true)
	s.script(answer("replied", first, "The contract is attached.", ""))
	if r := s.run(today); len(r.Responses) != 1 {
		t.Fatalf("the answer: %+v", r)
	}
	second := s.received(thread, "2026-12-23", "Lunch on Friday?", dana, true)
	s.script(answer("unrelated", second, "", ""))
	if r := s.arrives(thread, second); len(r.Responses) != 1 || len(r.Reminders)+len(r.Exceptions) != 0 {
		t.Errorf("after another message: %+v", r)
	}
	s.noDrafts()
}

// withFile is a mailbox in which a person has added a file to each draft, once added is set.
type withFile struct {
	gmail.Client
	added *atomic.Bool
}

func (m withFile) Thread(ctx context.Context, id string) (core.Thread, error) {
	thread, err := m.Client.Thread(ctx, id)
	for i := range thread.Messages {
		if thread.Messages[i].IsDraft && m.added.Load() {
			thread.Messages[i].Attachments = []core.Attachment{{Filename: "rider.pdf", MimeType: "application/pdf", Size: 1000}}
		}
	}
	return thread, err
}

// A person's own work in Gmail is never removed. A file added to the draft is such work, also when
// the words are still the system's.
func TestADraftWithAPersonsFileIsNotRemoved(t *testing.T) {
	var added atomic.Bool
	s := newScene(t, now, func(w *testkit.World) {
		open := w.Connectors.Gmail
		w.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
			client, err := open(ctx, firmID, id)
			return withFile{client, &added}, err
		}
	})
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	added.Store(true)
	r := s.arrives(thread, s.received(thread, "2026-12-23", "Attached is the contract.", dana, true))
	if len(s.Mailbox.Drafts()) != 1 || len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction {
		t.Errorf("%d drafts, responses %+v; want the draft left and staff told", len(s.Mailbox.Drafts()), r.Responses)
	}
}

// PRD FR-10: the hours are checked again right before a draft is removed, as before one is made.
func TestAReminderIsNotTakenBackAfterClosing(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	s.Clock.Advance(9*time.Hour - 4*time.Minute) // 6:56 PM
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	_, url := serveAI(t, func() { s.Clock.Advance(5 * time.Minute) }, answer("replied", reply, "The contract is attached.", ""))
	s.exec("update firms set ai_endpoint = $1", url)
	s.Clock.Advance(3 * time.Minute)
	s.record(thread, reply)
	s.WaitForJobs(t)
	if n := len(s.Mailbox.Drafts()); n != 1 {
		t.Errorf("%d drafts after closing, want the one that was there", n)
	}
}

// PRD 6A step 4: the conversation to follow up in is one in which the firm itself wrote to the
// person. Mail that someone else sent to the same person is no second candidate.
func TestMailOfOthersToThePersonIsNoCandidate(t *testing.T) {
	s := newScene(t, now)
	s.task(s.matter("2026-0412"), "Follow up with seller attorney re: signed contract")
	ours := s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Survey", Text: "Please send it.",
		Labels: []string{"SENT"}, SentAt: at("2026-12-21")})
	s.Mailbox.AddThread(gmailfake.Message{From: para, To: []core.Address{dana, office}, Subject: "Deed", Text: "Please look at it.",
		Headers: testkit.Verified(para), SentAt: at("2026-12-21")})
	r := s.run(today)
	if d := s.Mailbox.Drafts(); len(d) != 1 || d[0].ThreadID != ours {
		t.Errorf("drafts %+v, want one in the firm's conversation; report %+v", d, r)
	}
}

// What ties a conversation to a matter is what the firm wrote in it. Anyone else can write any
// matter's number: Dana is on two matters, and her words alone do not say which one was asked about.
func TestAnotherPersonsWordsDoNotTieAConversation(t *testing.T) {
	s := newScene(t, now)
	s.task(s.matter("2026-0412"), "Follow up with seller attorney re: signed contract")
	s.task(s.matter("2026-0999"), "Follow up with seller attorney re: keys")
	add := func(m gmailfake.Message, thread, date string) {
		m.Subject, m.SentAt = "Survey", at(date)
		s.Mailbox.AddMessage(thread, m)
	}
	thread := s.Mailbox.AddThread()
	asks := gmailfake.Message{From: office, To: []core.Address{dana}, Text: "Please send it.", Labels: []string{"SENT"}}
	add(asks, thread, "2026-12-18")
	add(gmailfake.Message{From: dana, To: []core.Address{office}, Text: "This is about 2026-0412.", Headers: testkit.Verified(dana)}, thread, "2026-12-19")
	add(asks, thread, "2026-12-21")
	if r := s.run(today); len(r.Exceptions) != 2 || len(r.Reminders) != 0 {
		t.Errorf("report: %+v", r)
	}
	s.noDrafts()
}

// DECISIONS 2.12: only a message that was found to be beside the point is not judged again. When the
// AI was unsure and asked for a person, the message is still open: a later look can find that it is
// the answer.
func TestAnUnsureJudgementIsMadeAgain(t *testing.T) {
	s := newScene(t, now)
	thread, matterID := s.asked("2026-12-21")
	reply := s.received(thread, "2026-12-22", "See the other email.", dana, true)
	s.script(change(answer("unrelated", reply, "", ""), `"requires_human_review":false`, `"requires_human_review":true`))
	if r := s.run(today); len(r.Exceptions) != 1 || len(r.Responses)+len(r.Reminders) != 0 {
		t.Fatalf("the unsure judgement: %+v", r)
	}
	s.Clock.Advance(24 * time.Hour)
	tomorrow := today.AddDays(1)
	s.Clio.AddNote(matterID, core.Note{Subject: "Call", Detail: "Spoke to the office.", Date: tomorrow})
	s.script(answer("replied", reply, "The contract was sent in another email.", ""))
	if r := s.run(tomorrow); len(r.Responses) != 1 {
		t.Errorf("the next day: %+v", r)
	}
}
