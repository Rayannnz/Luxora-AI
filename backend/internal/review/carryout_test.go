package review_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/review"
	"luxora/backend/internal/store"
	"luxora/backend/internal/testkit"
)

// at reads a moment on the clock of the sample firm, such as "2026-12-23 09:00".
func at(t *testing.T, text string) time.Time {
	t.Helper()
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	moment, err := time.ParseInLocation("2006-01-02 15:04", text, newYork)
	if err != nil {
		t.Fatal(err)
	}
	return moment.UTC()
}

// newProposal is a firm with one proposed call task and one unclear email, and workers with the
// given dependencies. Unlike newScene it lets a test choose them.
func newProposal(t *testing.T, now time.Time, with func(*scene, *review.Deps)) *scene {
	t.Helper()
	s := &scene{World: testkit.New(t, now)}
	due := core.MustDate("2026-12-23")
	s.matter = s.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0377"})
	s.task = s.Clio.AddTask(core.Task{MatterProviderID: s.matter, Name: "Follow up re: survey", DueDate: &due, AssigneeID: "5"})
	s.InFirm(t, func(tx pgx.Tx) error {
		ctx := context.Background()
		taskID, err := store.SaveTask(ctx, tx, core.Task{ProviderID: s.task, MatterProviderID: s.matter, Name: "Follow up re: survey", DueDate: &due}, core.DueToday)
		if err != nil {
			return err
		}
		if s.change, _, err = store.AddReviewItem(ctx, tx, store.ReviewItem{Kind: review.KindClioChange, Title: "A title", Reason: "A reason.",
			TaskID: taskID, Payload: core.ReviewPayload{ProposedChange: s.proposal("key-1")}}); err != nil {
			return err
		}
		s.match, _, err = store.AddReviewItem(ctx, tx, store.ReviewItem{Kind: review.KindUnclearMatch, Title: "A title", Reason: "A reason.",
			Payload: core.ReviewPayload{Candidates: []core.ReviewCandidate{{ID: "cand-1"}}}})
		return err
	})
	deps := review.Deps{Pool: s.DB.App, Connectors: s.Connectors, Clock: s.Clock}
	with(s, &deps)
	workers := river.NewWorkers()
	review.Register(workers, deps)
	s.ctx = s.StartWorkers(t, workers)
	return s
}

func (s *scene) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	if _, err := s.DB.Owner.Exec(context.Background(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

func (s *scene) text(t *testing.T, query string, args ...any) (value string) {
	t.Helper()
	if err := s.DB.Owner.QueryRow(context.Background(), query, args...).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

// runAgain queues the job of the only approval once more.
func (s *scene) runAgain(t *testing.T) {
	t.Helper()
	id := s.text(t, "select id::text from approvals")
	s.InFirm(t, func(tx pgx.Tx) error {
		_, err := queue.Insert(s.ctx, tx, review.Args{FirmID: s.FirmID, ApprovalID: id}, nil)
		return err
	})
	s.WaitForJobs(t)
}

// untilDone lets the first failure of the only job be followed by its next attempt.
func (s *scene) untilDone(t *testing.T) {
	t.Helper()
	s.WaitForJobs(t)
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
	if n := s.Jobs(t, job, "completed"); n != 1 {
		t.Fatalf("%d jobs completed, want 1", n)
	}
}

// waitsFor is how long, to the minute, the only waiting job waits.
func (s *scene) waitsFor(t *testing.T) time.Duration {
	t.Helper()
	seconds := s.count(t, "select round(extract(epoch from scheduled_at - now()))::int from river.river_job where state in ('scheduled', 'retryable')")
	return (time.Duration(seconds) * time.Second).Round(time.Minute)
}

// The firm is open from 9:00 AM, and from 7:00 PM nothing new is started (PRD FR-10).
func TestTheHoursInWhichAnApprovalIsCarriedOut(t *testing.T) {
	for name, c := range map[string]struct {
		now      string
		settings string // changed before the approval
		waits    time.Duration
	}{
		"a minute before opening":         {"2026-12-23 08:59", "", time.Minute},
		"at the opening":                  {"2026-12-23 09:00", "", 0},
		"a minute before closing":         {"2026-12-23 18:59", "", 0},
		"at closing":                      {"2026-12-23 19:00", "", 14 * time.Hour},
		"Friday at closing":               {"2026-12-18 19:00", "", 62 * time.Hour},
		"Saturday at noon":                {"2026-12-19 12:00", "", 45 * time.Hour},
		"open later by the firm's choice": {"2026-12-23 20:00", "closes_at = '21:00'", 0},
		"open on Saturday by choice":      {"2026-12-19 12:00", "working_days = '{sat}'", 0},
		"five o'clock on the west coast":  {"2026-12-23 20:00", "timezone = 'America/Los_Angeles'", 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newProposal(t, at(t, c.now), func(*scene, *review.Deps) {})
			if c.settings != "" {
				s.exec(t, "update firms set "+c.settings)
			}
			s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
			s.WaitForJobs(t)
			created, waiting := len(s.Clio.CreatedTasks()), s.Jobs(t, job, "scheduled")
			if c.waits == 0 {
				if created != 1 || waiting != 0 {
					t.Errorf("%d tasks created, %d jobs waiting; want it done at once", created, waiting)
				}
				return
			}
			if created != 0 || waiting != 1 {
				t.Fatalf("%d tasks created, %d jobs waiting; want it to wait", created, waiting)
			}
			if wait := s.waitsFor(t); wait != c.waits {
				t.Errorf("it waits %s, want %s", wait, c.waits)
			}
		})
	}
}

// slowClio takes two hours to read a matter.
type slowClio struct {
	clio.Client
	clock *cliofake.Clock
}

func (c slowClio) Matters(ctx context.Context, ids []string) ([]core.Matter, error) {
	defer c.clock.Advance(2 * time.Hour)
	return c.Client.Matters(ctx, ids)
}

// The hours are checked again right before the write: the firm closed while Clio was being read.
func TestTheFirmClosesWhileTheRecordsAreRead(t *testing.T) {
	s := newProposal(t, at(t, "2026-12-23 18:00"), func(s *scene, d *review.Deps) {
		open := d.Connectors.Clio
		d.Connectors.Clio = func(ctx context.Context, firmID string) (clio.Client, error) {
			client, err := open(ctx, firmID)
			return slowClio{client, s.Clock}, err
		}
	})
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	if n := len(s.Clio.CreatedTasks()); n != 0 {
		t.Errorf("%d tasks created at 8 PM", n)
	}
	if s.Jobs(t, job, "scheduled") != 1 || s.waitsFor(t) != 13*time.Hour {
		t.Error("the job does not wait for 9 AM")
	}
}

// A provider that asks us to slow down is waited for, however often it asks. That is no failure.
func TestARateLimitIsWaitedOut(t *testing.T) {
	for name, c := range map[string]struct {
		decide func(t *testing.T, s *scene)
		limit  func(s *scene)
		done   func(s *scene) bool
	}{
		"Clio": {
			func(t *testing.T, s *scene) {
				s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
			},
			func(s *scene) { s.Clio.FailNext(1, 429, 10*time.Minute) },
			func(s *scene) bool { return len(s.Clio.CreatedTasks()) == 1 },
		},
		"Gmail": {
			func(t *testing.T, s *scene) {
				s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: rewrite})
			},
			func(s *scene) { s.Mailbox.FailNext(1, gmailfake.Failure{Status: 429, RetryAfter: 10 * time.Minute}) },
			func(s *scene) bool { return s.Mailbox.Drafts()[0].Body == rewrite },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScene(t, morning)
			c.limit(s)
			c.decide(t, s)
			for range 6 { // more often than a failing job is tried
				s.WaitForJobs(t)
				if s.Jobs(t, job, "scheduled") != 1 || c.done(s) {
					t.Fatalf("%d jobs wait, done: %t", s.Jobs(t, job, "scheduled"), c.done(s))
				}
				if wait := s.waitsFor(t); wait != 10*time.Minute {
					t.Fatalf("it waits %s, want the 10 minutes the provider asked for", wait)
				}
				c.limit(s)
				s.RunWaitingJobsNow(t)
			}
			s.WaitForJobs(t)
			s.Mailbox.FailNext(0, gmailfake.Failure{})
			s.Clio.FailNext(0, 0, 0)
			s.RunWaitingJobsNow(t)
			s.WaitForJobs(t)
			if !c.done(s) || s.Jobs(t, job, "completed") != 1 || s.Jobs(t, job, "discarded") != 0 {
				t.Errorf("done: %t, %d completed, %d discarded", c.done(s), s.Jobs(t, job, "completed"), s.Jobs(t, job, "discarded"))
			}
		})
	}
}

// Another worker holds the claim on the same action. This one neither acts nor gives up.
func TestAnActionInProgressElsewhereIsWaitedFor(t *testing.T) {
	s := newScene(t, morning)
	s.exec(t, `insert into action_executions (firm_id, action_type, target_provider, idempotency_key, execution_status, attempts, started_at)
		values ($1, 'clio.create_task', 'clio', 'key-1', 'running', 1, now())`, s.FirmID)
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	if n := len(s.Clio.CreatedTasks()); n != 0 || s.Jobs(t, job, "scheduled") != 1 {
		t.Fatalf("%d tasks created, %d jobs waiting", n, s.Jobs(t, job, "scheduled"))
	}
	// The other worker died without creating anything. Its claim runs out.
	s.exec(t, "update action_executions set started_at = now() - interval '11 minutes'")
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
	if status, reason := s.item(t, s.change); len(s.Clio.CreatedTasks()) != 1 || status != "approved" {
		t.Errorf("%d tasks created, item %s: %s", len(s.Clio.CreatedTasks()), status, reason)
	}
}

// What is written down about an approved action: who, when, what, where and the result (PRD FR-09).
func TestTheRecordOfAnApprovedTask(t *testing.T) {
	s := newScene(t, morning)
	s.exec(t, "update users set name = 'Sam Lee' where id = $1", s.StaffID)
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	created := s.Clio.CreatedTasks()
	if len(created) != 1 {
		t.Fatalf("%d tasks created", len(created))
	}
	if task := created[0]; task.Description != "No reply after 3 reminder days." || task.DueDate == nil || *task.DueDate != core.MustDate("2026-12-24") || task.AssigneeID != "5" {
		t.Errorf("the task in Clio is not the one that was approved: %+v", task)
	}
	approval := s.text(t, `select concat_ws(' ', reviewer_id = $1, decision, reviewed_at = $2::timestamptz, completed_at = $2::timestamptz) from approvals`, s.StaffID, morning)
	if approval != "t approve t t" {
		t.Errorf("approval: %s", approval)
	}
	action := s.text(t, `select concat_ws(' ', action_type, target_record_id = $1, provider_response_reference = $2, execution_status,
		approval_id = (select id from approvals), 'R-' || (select number from review_items i where i.id = review_item_id)) from action_executions`, s.matter, created[0].ProviderID)
	if action != "clio.create_task t t succeeded t "+s.change {
		t.Errorf("ledger: %s", action)
	}
	for event, resource := range map[string]string{"approval.approved": s.change, "clio.create_task": created[0].ProviderID} {
		got := s.text(t, "select concat_ws(' ', actor_type, actor_id = $2, actor_name, resource_id) from audit_events where event_type = $1", event, s.StaffID)
		if got != "user t Sam Lee "+resource {
			t.Errorf("audit record of %s: %s", event, got)
		}
	}
	// The original task is never completed or edited (PRD section 6A, step 9).
	client, _ := s.Connectors.Clio(s.ctx, s.FirmID)
	if original, err := client.Task(s.ctx, s.task); err != nil || original.Complete || original.Name != "Follow up re: survey" {
		t.Errorf("the original task: %+v, %v", original, err)
	}
}

func TestMoreRecordsThatChangedBeforeTheTaskWasCreated(t *testing.T) {
	for name, c := range map[string]struct {
		change func(t *testing.T, s *scene)
		reason string
	}{
		"the original task was cancelled": {func(_ *testing.T, s *scene) {
			s.Clio.AddTask(core.Task{ProviderID: s.task, MatterProviderID: s.matter, Name: "Follow up re: survey", ProviderStatus: "cancelled"})
		}, "The original task is no longer active"},
		"the matter is gone": {func(t *testing.T, s *scene) {
			s.Clio.AddTask(core.Task{ProviderID: s.task, MatterProviderID: "990099", Name: "Follow up re: survey"})
			s.exec(t, `update review_items set payload = jsonb_set(payload, '{proposedChange}', replace(payload->>'proposedChange', '"' || $1 || '"', '"990099"')::jsonb)
				where kind = 'clio_change'`, s.matter)
		}, "The matter is no longer in Clio"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScene(t, morning)
			c.change(t, s)
			s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
			s.WaitForJobs(t)
			if status, reason := s.item(t, s.change); status != "superseded" || !strings.HasPrefix(reason, c.reason) || len(s.Clio.CreatedTasks()) != 0 {
				t.Errorf("%s: %q, %d tasks created", status, reason, len(s.Clio.CreatedTasks()))
			}
		})
	}
}

// A task of the same name that was completed is no reason against a new one: only an open one is.
func TestACompletedCallTaskDoesNotBlockANewOne(t *testing.T) {
	s := newScene(t, morning)
	s.Clio.AddTask(core.Task{MatterProviderID: s.matter, Name: "Call Dana Pike - survey", Description: "Last month.", Complete: true})
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	if status, reason := s.item(t, s.change); status != "approved" || len(s.Clio.CreatedTasks()) != 1 {
		t.Errorf("%s: %q, %d tasks created", status, reason, len(s.Clio.CreatedTasks()))
	}
}

// What a person did in Gmail between the item and the job.
func TestADraftThatMovedOnInGmail(t *testing.T) {
	sent := func(t *testing.T, s *scene) {
		mailbox, _ := s.Connectors.Gmail(s.ctx, s.FirmID, s.MailboxID)
		if err := mailbox.DeleteDraft(s.ctx, s.draftID); err != nil {
			t.Fatal(err)
		}
		s.Mailbox.AddMessage(s.thread, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Re: Survey", Text: draft, Labels: []string{"SENT"}})
	}
	conversationGone := func(t *testing.T, s *scene) {
		s.exec(t, "update review_items set provider_thread_id = 'ffff' where kind = 'draft_check'")
	}
	answeredGone := func(t *testing.T, s *scene) {
		s.exec(t, "update review_items set payload = jsonb_set(payload, '{replyToMessageId}', '\"ffff\"') where kind = 'draft_check'")
	}
	edit, reject := review.Decision{Action: review.ActionApprove, Draft: rewrite}, review.Decision{Action: review.ActionReject}
	for name, c := range map[string]struct {
		before func(t *testing.T, s *scene)
		review.Decision
		status, reason string
		drafts         int
	}{
		"edited after it was sent":                  {sent, edit, "superseded", "The draft is no longer in Gmail", 0},
		"edited, the conversation is gone":          {conversationGone, edit, "superseded", "The conversation is no longer in Gmail", 1},
		"edited, the message it answers is gone":    {answeredGone, edit, "superseded", "The message this draft replies to is no longer in Gmail", 1},
		"rejected, the conversation is gone":        {conversationGone, reject, "rejected", "A reason.", 1},
		"rejected after it was sent, nothing to do": {sent, reject, "rejected", "A reason.", 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScene(t, morning)
			c.before(t, s)
			s.mustDecide(t, s.check, c.Decision)
			s.WaitForJobs(t)
			if status, reason := s.item(t, s.check); status != c.status || !strings.HasPrefix(reason, c.reason) {
				t.Errorf("%s: %q, want %s with %q", status, reason, c.status, c.reason)
			}
			drafts := s.Mailbox.Drafts()
			if len(drafts) != c.drafts || len(drafts) == 1 && drafts[0].Body != draft {
				t.Errorf("drafts: %+v", drafts)
			}
			// Nothing was done, so no record says that something was.
			if n := s.count(t, "select count(*) from audit_events where event_type like 'gmail.%'"); n != 0 {
				t.Errorf("%d audit records of an action in Gmail", n)
			}
			if n := s.count(t, "select count(*) from approvals where completed_at is null"); n != 0 {
				t.Error("the approval is still open")
			}
		})
	}
}

// A person's own draft in the same conversation is not ours to change or remove.
func TestAnotherDraftInTheConversationIsLeftAlone(t *testing.T) {
	for name, c := range map[string]struct {
		review.Decision
		left []string
	}{
		"edited":   {review.Decision{Action: review.ActionApprove, Draft: rewrite}, []string{rewrite, "My own words."}},
		"rejected": {review.Decision{Action: review.ActionReject}, []string{"My own words."}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScene(t, morning)
			mailbox, _ := s.Connectors.Gmail(s.ctx, s.FirmID, s.MailboxID)
			thread, err := mailbox.Thread(s.ctx, s.thread)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mailbox.CreateReplyDraft(s.ctx, thread.Messages[0], []core.Address{dana}, nil, "My own words."); err != nil {
				t.Fatal(err)
			}
			s.mustDecide(t, s.check, c.Decision)
			s.WaitForJobs(t)
			var left []string
			for _, d := range s.Mailbox.Drafts() {
				left = append(left, d.Body)
			}
			slices.Sort(left)
			if !slices.Equal(left, c.left) {
				t.Errorf("drafts left: %q", left)
			}
		})
	}
}

// Gmail fails for a moment in the middle of the action. The action is tried again and is recorded
// once, and running the job once more changes nothing.
func TestAnActionInGmailIsTriedAgainAndRecordedOnce(t *testing.T) {
	for name, c := range map[string]struct {
		review.Decision
		method, event string
		drafts        int
	}{
		"edited":   {review.Decision{Action: review.ActionApprove, Draft: rewrite}, "drafts.update", "gmail.update_draft", 1},
		"rejected": {review.Decision{Action: review.ActionReject}, "drafts.delete", "gmail.delete_draft", 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScene(t, morning)
			s.Mailbox.FailNext(1, gmailfake.Failure{Method: c.method, Status: 500})
			s.mustDecide(t, s.check, c.Decision)
			s.untilDone(t)
			if n := s.count(t, "select attempt from river.river_job"); n != 2 {
				t.Errorf("done at attempt %d, want the second", n)
			}
			s.runAgain(t)
			s.exec(t, "update approvals set completed_at = null") // as if the worker died before it closed the approval
			s.runAgain(t)
			drafts := s.Mailbox.Drafts()
			if len(drafts) != c.drafts || c.drafts == 1 && (drafts[0].Body != rewrite || drafts[0].ID != s.draftID) {
				t.Errorf("drafts: %+v", drafts)
			}
			if n := s.count(t, "select count(*) from audit_events where event_type = $1 and actor_id = $2", c.event, s.StaffID); n != 1 {
				t.Errorf("%d audit records, want 1", n)
			}
			if n := s.count(t, "select count(*) from approvals where completed_at is null"); n != 0 {
				t.Error("the approval was not closed")
			}
		})
	}
}

// The approver lost access while the approval waited, and the same problem was raised again
// meanwhile. The newer item stays, so that a person decides once.
func TestAReturnedItemGivesWayToANewerOne(t *testing.T) {
	s := newScene(t, evening)
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	var newer string
	s.InFirm(t, func(tx pgx.Tx) (err error) {
		newer, _, err = store.AddReviewItem(s.ctx, tx, store.ReviewItem{Kind: review.KindClioChange, Title: "Again", Reason: "Again.", DedupeKey: review.KindClioChange})
		return err
	})
	s.exec(t, "update users set role = 'none' where id = $1", s.StaffID)
	s.Clock.Advance(13 * time.Hour)
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
	old, _ := s.item(t, s.change)
	if status, _ := s.item(t, newer); old != "superseded" || status != "pending" || len(s.Clio.CreatedTasks()) != 0 {
		t.Errorf("the old item is %s, the newer one %s, %d tasks created", old, status, len(s.Clio.CreatedTasks()))
	}
	if n := s.count(t, "select count(*) from audit_events where event_type = 'approval.returned' and resource_id = $1", s.change); n != 1 {
		t.Errorf("%d audit records", n)
	}
}

// A job that names one firm and another firm's approval does nothing. That firm has no such
// approval, so the job ends as one whose approval is gone.
func TestAJobCannotCarryOutAnotherFirmsApproval(t *testing.T) {
	s := newScene(t, evening)
	other := s.DB.Firm(t, "Other Law")
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	s.exec(t, "update river.river_job set args = jsonb_set(args, '{firm_id}', to_jsonb($1::text))", other)
	s.Clock.Advance(13 * time.Hour)
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
	if n := len(s.Clio.CreatedTasks()); n != 0 || s.Jobs(t, job, "completed") != 1 {
		t.Errorf("%d tasks created, %d jobs completed", n, s.Jobs(t, job, "completed"))
	}
	if n := s.count(t, "select count(*) from approvals where completed_at is not null"); n != 0 {
		t.Error("the approval was closed")
	}
}

// The follow-up monitor is told about the task that now exists, in the transaction that ends the
// approval, and only when a task was created.
func TestTheMonitorIsToldOfTheCreatedTask(t *testing.T) {
	told := make(chan string, 10)
	hook := func(_ *scene, d *review.Deps) {
		d.OnTaskCreated = func(_ context.Context, _ pgx.Tx, firmID, taskID string) error {
			told <- firmID + " " + taskID
			return nil
		}
	}
	t.Run("created", func(t *testing.T) {
		s := newProposal(t, morning, hook)
		s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
		s.WaitForJobs(t)
		s.runAgain(t)
		if len(told) != 1 {
			t.Fatalf("told %d times", len(told))
		}
		if got := <-told; got != s.FirmID+" "+s.task {
			t.Errorf("told %q", got)
		}
	})
	t.Run("not created", func(t *testing.T) {
		s := newProposal(t, morning, hook)
		s.Clio.AddTask(core.Task{ProviderID: s.task, MatterProviderID: s.matter, Name: "Follow up re: survey", Complete: true})
		s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
		s.WaitForJobs(t)
		if len(told) != 0 {
			t.Errorf("told of a task that does not exist: %s", <-told)
		}
	})
}

// The task was created, and the transaction that ends the approval failed, as when the database
// is restarted. The next run must still tell the monitor, or the daily report goes on saying
// "proposed" for a task that is in Clio.
func TestTheMonitorIsToldAfterAFailureToo(t *testing.T) {
	var calls atomic.Int32
	s := newProposal(t, morning, func(_ *scene, d *review.Deps) {
		d.OnTaskCreated = func(ctx context.Context, tx pgx.Tx, _, _ string) error {
			if err := audit.Record(ctx, tx, audit.Event{Type: "test.told"}); err != nil {
				return err
			}
			if calls.Add(1) == 1 {
				return errors.New("the connection was lost")
			}
			return nil
		}
	})
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.untilDone(t)
	if n := len(s.Clio.CreatedTasks()); n != 1 {
		t.Errorf("%d tasks created", n)
	}
	if n := s.count(t, "select count(*) from audit_events where event_type = 'test.told'"); n != 1 {
		t.Errorf("the monitor was told %d times, want once", n)
	}
}

// The same for a chosen matter: whatever fails, the choice is passed on once.
func TestAChosenMatterIsPassedOnAfterAFailure(t *testing.T) {
	var calls atomic.Int32
	s := newProposal(t, morning, func(_ *scene, d *review.Deps) {
		d.OnMatchChosen = func(ctx context.Context, tx pgx.Tx, m review.Match) error {
			if err := audit.Record(ctx, tx, audit.Event{Type: "test.matched", ResourceID: m.Candidate.ID}); err != nil {
				return err
			}
			if calls.Add(1) == 1 {
				return errors.New("the connection was lost")
			}
			return nil
		}
	})
	s.mustDecide(t, s.match, review.Decision{Action: review.ActionMatch, CandidateID: "cand-1"})
	s.untilDone(t)
	s.runAgain(t)
	if n := s.count(t, "select count(*) from audit_events where event_type = 'test.matched' and resource_id = 'cand-1'"); n != 1 {
		t.Errorf("passed on %d times, want once", n)
	}
}
