package review_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/review"
	"luxora/backend/internal/store"
	"luxora/backend/internal/testkit"
)

const (
	job     = "carry_out_approval"
	footer  = "This email is confidential and intended only for the named recipient."
	ending  = "\n\nRegards,\nExample Law Closing\n\n" + footer
	draft   = "Dear Counsel,\n\nPlease send the survey." + ending
	rewrite = "Dear Counsel,\n\nCould you please send the survey this week?" + ending
)

var (
	morning = time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC) // Wednesday, 10:00 AM in New York
	evening = time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)  // Wednesday, 8:00 PM
	dana    = core.Address{Name: "Dana Pike", Email: "dana@pike-law.example"}
	office  = core.Address{Name: "Example Law", Email: testkit.MailboxAddress}
)

// scene is a firm with one item of each kind and a running worker.
type scene struct {
	*testkit.World
	ctx                  context.Context
	matter, task         string // Clio's ids
	thread, draftID      string // Gmail's ids
	request              string
	change, check, match string
	manual               string
	matches              chan review.Match
}

func newScene(t *testing.T, now time.Time) *scene {
	t.Helper()
	s := &scene{World: testkit.New(t, now), matches: make(chan review.Match, 10)}
	due := core.MustDate("2026-12-23")
	s.matter = s.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0377", Status: "Open"})
	s.task = s.Clio.AddTask(core.Task{MatterProviderID: s.matter, Name: "Follow up re: survey", DueDate: &due, AssigneeID: "5", AssigneeName: "Sam Lee"})

	s.thread = s.Mailbox.AddThread()
	s.request = s.Mailbox.AddMessage(s.thread, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Survey",
		Text: "Please send the survey.", Labels: []string{"SENT"}, SentAt: now.Add(-48 * time.Hour)})
	mailbox, err := s.Connectors.Gmail(context.Background(), s.FirmID, s.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := mailbox.Thread(context.Background(), s.thread)
	if err != nil {
		t.Fatal(err)
	}
	created, err := mailbox.CreateReplyDraft(context.Background(), thread.Messages[0], []core.Address{dana}, nil, draft)
	if err != nil {
		t.Fatal(err)
	}
	s.draftID = created.ID

	s.InFirm(t, func(tx pgx.Tx) error {
		ctx := context.Background()
		matterID, err := store.SaveMatter(ctx, tx, core.Matter{ProviderID: s.matter, DisplayNumber: "2026-0377", Status: "Open"})
		if err != nil {
			return err
		}
		taskID, err := store.SaveTask(ctx, tx, core.Task{ProviderID: s.task, MatterProviderID: s.matter, Name: "Follow up re: survey", DueDate: &due}, core.DueToday)
		if err != nil {
			return err
		}
		for _, item := range []struct {
			id *string
			store.ReviewItem
		}{
			{&s.change, store.ReviewItem{Kind: review.KindClioChange, TaskID: taskID, Payload: core.ReviewPayload{ProposedChange: s.proposal("key-1")}}},
			{&s.check, store.ReviewItem{Kind: review.KindDraftCheck, IntegrationID: s.MailboxID, ProviderThreadID: s.thread,
				Payload: core.ReviewPayload{Draft: draft, GmailDraftID: s.draftID, ReplyToMessageID: s.request, DraftTo: []core.Address{dana}}}},
			{&s.match, store.ReviewItem{Kind: review.KindUnclearMatch, IntegrationID: s.MailboxID, ProviderThreadID: s.thread,
				Payload: core.ReviewPayload{Candidates: []core.ReviewCandidate{{ID: "cand-1", MatterID: matterID}, {ID: "cand-2"}}}}},
			{&s.manual, store.ReviewItem{Kind: review.KindManual}},
		} {
			item.Title, item.Reason, item.DedupeKey = "A title", "A reason.", item.Kind
			if *item.id, _, err = store.AddReviewItem(ctx, tx, item.ReviewItem); err != nil {
				return err
			}
		}
		return nil
	})

	workers := river.NewWorkers()
	review.Register(workers, review.Deps{Pool: s.DB.App, Connectors: s.Connectors, Clock: s.Clock,
		OnMatchChosen: func(_ context.Context, _ pgx.Tx, m review.Match) error { s.matches <- m; return nil }})
	s.ctx = s.StartWorkers(t, workers)
	return s
}

func (s *scene) proposal(key string) *core.ProposedChange {
	return &core.ProposedChange{Summary: "Create a task in Clio", CreateTask: &core.ProposedTask{
		MatterProviderID: s.matter, Name: "Call Dana Pike - survey", Description: "No reply after 3 reminder days.",
		Priority: "High", DueDate: core.MustDate("2026-12-24"), AssigneeID: "5", IdempotencyKey: key}}
}

func (s *scene) decide(id string, d review.Decision) error {
	d.Number, _ = strconv.ParseInt(strings.TrimPrefix(id, "R-"), 10, 64)
	d.User = core.User{ID: s.StaffID, FirmID: s.FirmID, Name: "Sam Lee", Role: core.RoleStaff}
	d.Now = s.Clock.Now()
	return db.WithFirm(s.ctx, s.DB.App, s.FirmID, func(tx pgx.Tx) error { return review.Decide(s.ctx, tx, d) })
}

func (s *scene) mustDecide(t *testing.T, id string, d review.Decision) {
	t.Helper()
	if err := s.decide(id, d); err != nil {
		t.Fatalf("deciding %s: %v", id, err)
	}
}

func (s *scene) item(t *testing.T, id string) (status, reason string) {
	t.Helper()
	err := s.DB.Owner.QueryRow(context.Background(), "select status, reason from review_items where 'R-' || number = $1", id).Scan(&status, &reason)
	if err != nil {
		t.Fatal(err)
	}
	return status, reason
}

func (s *scene) count(t *testing.T, query string, args ...any) (n int) {
	t.Helper()
	if err := s.DB.Owner.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestApprovingCreatesOneTask(t *testing.T) {
	s := newScene(t, morning)

	// Many people press Approve at the same moment.
	var accepted, refused atomic.Int32
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			switch err := s.decide(s.change, review.Decision{Action: review.ActionApprove}); {
			case err == nil:
				accepted.Add(1)
			case errors.Is(err, review.ErrAlreadyDecided):
				refused.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	group.Wait()
	s.WaitForJobs(t)
	if accepted.Load() != 1 || refused.Load() != 7 {
		t.Errorf("%d accepted, %d refused; want 1 and 7", accepted.Load(), refused.Load())
	}

	// The job runs again, as after a crash: once with the approval closed, once with it open.
	var approval string
	if err := s.DB.Owner.QueryRow(s.ctx, "select id::text from approvals").Scan(&approval); err != nil {
		t.Fatal(err)
	}
	for _, reopen := range []bool{false, true} {
		if reopen {
			if _, err := s.DB.Owner.Exec(s.ctx, "update approvals set completed_at = null"); err != nil {
				t.Fatal(err)
			}
		}
		s.InFirm(t, func(tx pgx.Tx) error {
			_, err := queue.Insert(s.ctx, tx, review.Args{FirmID: s.FirmID, ApprovalID: approval, ReviewID: s.change}, nil)
			return err
		})
		s.WaitForJobs(t)
	}

	created := s.Clio.CreatedTasks()
	if len(created) != 1 || created[0].Name != "Call Dana Pike - survey" || created[0].Priority != "High" || created[0].MatterProviderID != s.matter {
		t.Fatalf("created in Clio: %+v", created)
	}
	if status, _ := s.item(t, s.change); status != "approved" {
		t.Errorf("status %q", status)
	}
	if n := s.Jobs(t, job, "completed"); n != 3 {
		t.Errorf("%d jobs completed, want 3", n)
	}
	for event, want := range map[string]int{"approval.approved": 1, "clio.create_task": 1, "approval.superseded": 0} {
		if n := s.count(t, "select count(*) from audit_events where event_type = $1", event); n != want {
			t.Errorf("%d audit records of %s, want %d", n, event, want)
		}
	}
}

// A task Clio created just before the worker died is found, not created again.
func TestATaskCreatedBeforeACrashIsFound(t *testing.T) {
	s := newScene(t, morning)
	p := s.proposal("key-1").CreateTask
	s.Clio.AddTask(core.Task{MatterProviderID: s.matter, Name: p.Name, Description: p.Description, AssigneeID: "5"})
	s.InFirm(t, func(tx pgx.Tx) error {
		_, err := tx.Exec(s.ctx, `insert into action_executions (firm_id, action_type, target_provider, idempotency_key, execution_status, attempts, started_at)
			values (current_firm(), 'clio.create_task', 'clio', 'key-1', 'running', 1, now() - interval '1 hour')`)
		return err
	})
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	if status, reason := s.item(t, s.change); len(s.Clio.CreatedTasks()) != 0 || status != "approved" {
		t.Errorf("created %d tasks, item is %s: %s", len(s.Clio.CreatedTasks()), status, reason)
	}
}

func TestAnApprovalOutsideBusinessHoursWaits(t *testing.T) {
	s := newScene(t, evening)
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.mustDecide(t, s.check, review.Decision{Action: review.ActionReject})
	s.WaitForJobs(t)
	if len(s.Clio.CreatedTasks()) != 0 || len(s.Mailbox.Drafts()) != 1 || s.Jobs(t, job, "scheduled") != 2 {
		t.Fatalf("at 8 PM: %d tasks created, %d drafts, %d jobs waiting", len(s.Clio.CreatedTasks()), len(s.Mailbox.Drafts()), s.Jobs(t, job, "scheduled"))
	}
	// They wait for 9:00 AM, 13 hours later.
	if n := s.count(t, `select count(*) from river.river_job where scheduled_at between now() + interval '12 hours 50 minutes' and now() + interval '13 hours'`); n != 2 {
		t.Errorf("%d jobs wait for the opening, want 2", n)
	}

	s.Clock.Advance(13 * time.Hour)
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
	if len(s.Clio.CreatedTasks()) != 1 || len(s.Mailbox.Drafts()) != 0 {
		t.Errorf("at 9 AM: %d tasks created, %d drafts", len(s.Clio.CreatedTasks()), len(s.Mailbox.Drafts()))
	}
}

func TestAnApprovalWhoseRecordsChangedCreatesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		change func(s *scene)
		reason string
	}{
		"task completed": {func(s *scene) {
			s.Clio.AddTask(core.Task{ProviderID: s.task, MatterProviderID: s.matter, Name: "Follow up re: survey", Complete: true})
		}, "The original task was completed in Clio"},
		"task on another matter": {func(s *scene) {
			other := s.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0400"})
			due := core.MustDate("2026-12-23")
			s.Clio.AddTask(core.Task{ProviderID: s.task, MatterProviderID: other, Name: "Follow up re: survey", DueDate: &due})
		}, "The original task is now on another matter"},
		"task gone": {func(s *scene) {
			_, err := s.DB.Owner.Exec(context.Background(), "update clio_tasks set provider_task_id = '424242'")
			if err != nil {
				panic(err)
			}
		}, "The original task is no longer in Clio"},
		"matter closed": {func(s *scene) {
			s.Clio.AddMatter(core.Matter{ProviderID: s.matter, DisplayNumber: "2026-0377", Status: "Closed"})
		}, "The matter was closed"},
		"matter dead": {func(s *scene) {
			s.Clio.AddMatter(core.Matter{ProviderID: s.matter, DisplayNumber: "2026-0377", CustomFields: []core.CustomField{{Name: "DEAD", Value: "Yes"}}})
		}, "The matter is marked dead"},
		"same task already open": {func(s *scene) {
			s.Clio.AddTask(core.Task{MatterProviderID: s.matter, Name: "call dana pike - survey", Description: "Written by a person."})
		}, "An open task with the same name"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScene(t, morning)
			c.change(s)
			s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
			s.WaitForJobs(t)
			status, reason := s.item(t, s.change)
			if status != "superseded" || !strings.HasPrefix(reason, c.reason) || len(s.Clio.CreatedTasks()) != 0 {
				t.Errorf("%s: %q, %d tasks created", status, reason, len(s.Clio.CreatedTasks()))
			}
			if n := s.count(t, "select count(*) from audit_events where event_type = 'approval.superseded'"); n != 1 {
				t.Errorf("%d audit records", n)
			}
		})
	}
}

// The same call task proposed again in the same round has the same key.
func TestASecondProposalOfTheSameTaskCreatesNothing(t *testing.T) {
	s := newScene(t, morning)
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	var second string
	s.InFirm(t, func(tx pgx.Tx) (err error) {
		var taskID string
		if err := tx.QueryRow(s.ctx, "select id::text from clio_tasks").Scan(&taskID); err != nil {
			return err
		}
		second, _, err = store.AddReviewItem(s.ctx, tx, store.ReviewItem{Kind: review.KindClioChange, Title: "Again", Reason: "Again.",
			TaskID: taskID, Payload: core.ReviewPayload{ProposedChange: s.proposal("key-1")}})
		return err
	})
	s.mustDecide(t, second, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	if status, _ := s.item(t, second); status != "superseded" || len(s.Clio.CreatedTasks()) != 1 {
		t.Errorf("%s, %d tasks created", status, len(s.Clio.CreatedTasks()))
	}
}

func TestClioDownIsRetriedAndThenListedAsFailed(t *testing.T) {
	s := newScene(t, morning)
	s.Clio.SetRevoked(true)
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	for range 5 {
		s.WaitForJobs(t)
		s.RunWaitingJobsNow(t)
	}
	s.WaitForJobs(t)
	if status, _ := s.item(t, s.change); s.Jobs(t, job, "discarded") != 1 || status != "approved" || len(s.Clio.CreatedTasks()) != 0 {
		t.Errorf("%d failed jobs, item %s", s.Jobs(t, job, "discarded"), status)
	}
}

func TestDraftDecisions(t *testing.T) {
	t.Run("edited", func(t *testing.T) {
		s := newScene(t, morning)
		// A browser may send Windows line endings and space at the end.
		s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: strings.ReplaceAll(rewrite, "\n", "\r\n") + "\r\n"})
		s.WaitForJobs(t)
		drafts := s.Mailbox.Drafts()
		if len(drafts) != 1 || drafts[0].ID != s.draftID || drafts[0].Body != rewrite || drafts[0].ThreadID != s.thread ||
			!slices.Equal(drafts[0].To, []core.Address{dana}) {
			t.Errorf("drafts: %+v", drafts)
		}
	})
	t.Run("unchanged", func(t *testing.T) {
		s := newScene(t, morning)
		s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: draft})
		s.WaitForJobs(t)
		if drafts := s.Mailbox.Drafts(); len(drafts) != 1 || drafts[0].Body != draft || s.Jobs(t, job, "completed") != 0 {
			t.Errorf("drafts: %+v", drafts)
		}
	})
	t.Run("rejected", func(t *testing.T) {
		s := newScene(t, morning)
		s.mustDecide(t, s.check, review.Decision{Action: review.ActionReject})
		s.WaitForJobs(t)
		if n := len(s.Mailbox.Drafts()); n != 0 {
			t.Errorf("%d drafts left", n)
		}
	})
	t.Run("rejected after it was changed in Gmail", func(t *testing.T) {
		s := newScene(t, morning)
		mailbox, _ := s.Connectors.Gmail(s.ctx, s.FirmID, s.MailboxID)
		thread, err := mailbox.Thread(s.ctx, s.thread)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mailbox.UpdateDraft(s.ctx, s.draftID, thread.Messages[0], []core.Address{dana}, nil, "My own words."); err != nil {
			t.Fatal(err)
		}
		s.mustDecide(t, s.check, review.Decision{Action: review.ActionReject})
		s.WaitForJobs(t)
		// A person's own work is left where it is.
		if status, _ := s.item(t, s.check); status != "superseded" || len(s.Mailbox.Drafts()) != 1 || s.Mailbox.Drafts()[0].Body != "My own words." {
			t.Errorf("%s, drafts %+v", status, s.Mailbox.Drafts())
		}
	})
	t.Run("rejected after it was sent or deleted", func(t *testing.T) {
		s := newScene(t, morning)
		mailbox, _ := s.Connectors.Gmail(s.ctx, s.FirmID, s.MailboxID)
		if err := mailbox.DeleteDraft(s.ctx, s.draftID); err != nil {
			t.Fatal(err)
		}
		s.mustDecide(t, s.check, review.Decision{Action: review.ActionReject})
		s.WaitForJobs(t)
		if status, _ := s.item(t, s.check); status != "rejected" || s.Jobs(t, job, "completed") != 1 {
			t.Errorf("status %s, %d jobs completed", status, s.Jobs(t, job, "completed"))
		}
	})
	t.Run("without the sign-off", func(t *testing.T) {
		s := newScene(t, morning)
		for name, text := range map[string]string{
			"no footer":        "Dear Counsel,\n\nPlease send it.\n\nRegards,\nExample Law Closing",
			"no sign-off":      "Dear Counsel,\n\nPlease send it.\n\n" + footer,
			"changed sign-off": strings.Replace(rewrite, "Example Law Closing", "Sam", 1),
			"text after":       rewrite + "\nPS",
			"not on its line":  "Dear Counsel, Example Law Closing\n\n" + footer,
		} {
			var wrong *review.InvalidError
			if err := s.decide(s.check, review.Decision{Action: review.ActionApprove, Draft: text}); !errors.As(err, &wrong) || wrong.Field != "draft" {
				t.Errorf("%s: %v", name, err)
			}
		}
		if status, _ := s.item(t, s.check); status != "pending" {
			t.Errorf("status %s", status)
		}
	})
	t.Run("changed in Gmail meanwhile", func(t *testing.T) {
		s := newScene(t, morning)
		mailbox, _ := s.Connectors.Gmail(s.ctx, s.FirmID, s.MailboxID)
		thread, err := mailbox.Thread(s.ctx, s.thread)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mailbox.UpdateDraft(s.ctx, s.draftID, thread.Messages[0], []core.Address{dana}, nil, "My own words."); err != nil {
			t.Fatal(err)
		}
		s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: rewrite})
		s.WaitForJobs(t)
		if status, _ := s.item(t, s.check); status != "superseded" || s.Mailbox.Drafts()[0].Body != "My own words." {
			t.Errorf("%s, drafts %+v", status, s.Mailbox.Drafts())
		}
	})
	t.Run("answered before it was carried out", func(t *testing.T) {
		s := newScene(t, evening)
		s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: rewrite})
		s.WaitForJobs(t)
		s.Clock.Advance(13 * time.Hour)
		s.Mailbox.AddMessage(s.thread, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Re: Survey", Text: "Attached.", Headers: testkit.Verified(dana)})
		s.RunWaitingJobsNow(t)
		s.WaitForJobs(t)
		if status, reason := s.item(t, s.check); status != "pending" || !strings.HasPrefix(reason, "A new message arrived") || s.Mailbox.Drafts()[0].Body != draft {
			t.Errorf("%s: %s", status, reason)
		}
		// The item can be decided again.
		s.mustDecide(t, s.check, review.Decision{Action: review.ActionReject})
		s.WaitForJobs(t)
		if len(s.Mailbox.Drafts()) != 0 {
			t.Error("the draft was not removed")
		}
	})
}

func TestAMatchIsPassedOnOnce(t *testing.T) {
	s := newScene(t, morning)
	var wrong *review.InvalidError
	for _, id := range []string{"", "cand-9"} {
		if err := s.decide(s.match, review.Decision{Action: review.ActionMatch, CandidateID: id}); !errors.As(err, &wrong) || wrong.Field != "candidateId" {
			t.Errorf("candidate %q: %v", id, err)
		}
	}
	s.mustDecide(t, s.match, review.Decision{Action: review.ActionMatch, CandidateID: "cand-1"})
	s.WaitForJobs(t)
	s.InFirm(t, func(tx pgx.Tx) error {
		var approval string
		if err := tx.QueryRow(s.ctx, "select id::text from approvals").Scan(&approval); err != nil {
			return err
		}
		_, err := queue.Insert(s.ctx, tx, review.Args{FirmID: s.FirmID, ApprovalID: approval}, nil)
		return err
	})
	s.WaitForJobs(t)
	if len(s.matches) != 1 {
		t.Fatalf("passed on %d times", len(s.matches))
	}
	m := <-s.matches
	if m.Candidate.ID != "cand-1" || m.Candidate.MatterID == "" || m.ReviewID != s.match || m.ThreadID != s.thread || m.ChosenBy.ID != s.StaffID {
		t.Errorf("match: %+v", m)
	}
	if status, _ := s.item(t, s.match); status != "matched" {
		t.Errorf("status %s", status)
	}
}

func TestSomeoneWhoMayNoLongerApprove(t *testing.T) {
	s := newScene(t, evening)
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	if _, err := s.DB.Owner.Exec(s.ctx, "alter table users drop constraint users_role_check; update users set role = 'none' where email = '"+testkit.StaffEmail+"'"); err != nil {
		t.Fatal(err)
	}
	s.Clock.Advance(13 * time.Hour)
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
	if status, reason := s.item(t, s.change); status != "pending" || len(s.Clio.CreatedTasks()) != 0 {
		t.Errorf("%s: %s, %d tasks", status, reason, len(s.Clio.CreatedTasks()))
	}
}

func TestEachKindRefusesTheActionsOfTheOthers(t *testing.T) {
	s := newScene(t, morning)
	allowed := map[string][]string{
		s.change: {review.ActionApprove, review.ActionReject}, s.check: {review.ActionApprove, review.ActionReject},
		s.match: {review.ActionMatch, review.ActionNoMatch}, s.manual: {review.ActionReviewed},
	}
	for id, fits := range allowed {
		for _, action := range []string{review.ActionApprove, review.ActionReject, review.ActionMatch, review.ActionNoMatch, review.ActionReviewed, "", "delete"} {
			if slices.Contains(fits, action) {
				continue
			}
			var wrong *review.InvalidError
			if err := s.decide(id, review.Decision{Action: action}); !errors.As(err, &wrong) || wrong.Field != "action" {
				t.Errorf("%s %q: %v", id, action, err)
			}
		}
	}
	// The closing actions need no job.
	s.mustDecide(t, s.manual, review.Decision{Action: review.ActionReviewed})
	s.mustDecide(t, s.match, review.Decision{Action: review.ActionNoMatch})
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionReject})
	if n := s.count(t, "select count(*) from river.river_job where kind = $1", job); n != 0 {
		t.Errorf("%d jobs", n)
	}
	if n := s.count(t, "select count(*) from approvals where completed_at is not null"); n != 3 {
		t.Errorf("%d approvals closed, want 3", n)
	}
	if err := s.decide(s.manual, review.Decision{Action: review.ActionReviewed}); !errors.Is(err, review.ErrAlreadyDecided) {
		t.Errorf("deciding again: %v", err)
	}
}
