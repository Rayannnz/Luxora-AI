package review_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/review"
	"luxora/backend/internal/store"
)

// The first attempt failed before Clio made the task, and a colleague then added one of the same
// name by hand. That one is not ours: the item must not say that the approval was carried out.
func TestAColleaguesTaskIsNotTakenForOurs(t *testing.T) {
	s := newProposal(t, morning, func(s *scene, _ *review.Deps) {})
	s.InFirm(t, func(tx pgx.Tx) error { // the ledger's entry of the attempt that failed
		_, err := tx.Exec(context.Background(), `insert into action_executions (firm_id, action_type, target_provider, idempotency_key, execution_status, attempts)
			values (current_firm(), 'clio.create_task', 'clio', 'key-1', 'failed', 1)`)
		return err
	})
	due := core.MustDate("2026-12-23")
	s.Clio.AddTask(core.Task{MatterProviderID: s.matter, Name: "Call Dana Pike - survey", Description: "Ask about her holiday too.", DueDate: &due, AssigneeID: "9"})
	s.mustDecide(t, s.change, review.Decision{Action: review.ActionApprove})
	s.WaitForJobs(t)
	if status, reason := s.item(t, s.change); status != "superseded" || !strings.Contains(reason, "already on the matter") {
		t.Errorf("the item is %s: %s", status, reason)
	}
	if n := s.count(t, "select count(*) from audit_events where event_type = 'clio.create_task'"); n != 0 || len(s.Clio.CreatedTasks()) != 0 {
		t.Errorf("%d records say that the task was created, %d were", n, len(s.Clio.CreatedTasks()))
	}
}

// An edited draft goes back to the same people, those in copy included. And a second draft edited in
// the same conversation later is another approval, which is carried out as well.
func TestEditedDraftsKeepTheirRecipientsAndAreEachWritten(t *testing.T) {
	s := newScene(t, morning)
	robin := core.Address{Name: "Robin Vale", Email: "robin@pike-law.example"}
	// The draft as the system wrote it: to Dana Pike, with Robin Vale in copy.
	s.Mailbox.ChangeDraft(s.draftID, map[string]string{"Cc": "Robin Vale <robin@pike-law.example>"})
	s.exec(t, `update review_items set payload = jsonb_set(payload, '{draftCc}', '[{"name":"Robin Vale","email":"robin@pike-law.example"}]') where kind = 'draft_check'`)
	s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: rewrite})
	s.WaitForJobs(t)
	d := s.Mailbox.Drafts()
	if len(d) != 1 || len(d[0].To) != 1 || d[0].To[0].Email != dana.Email || len(d[0].Cc) != 1 || d[0].Cc[0].Email != robin.Email {
		t.Fatalf("after the first edit: %+v", d)
	}

	var second string
	s.InFirm(t, func(tx pgx.Tx) (err error) {
		second, _, err = store.AddReviewItem(s.ctx, tx, store.ReviewItem{Kind: review.KindDraftCheck, Title: "Again", Reason: "Again.",
			IntegrationID: s.MailboxID, ProviderThreadID: s.thread, Payload: core.ReviewPayload{Draft: rewrite, GmailDraftID: s.draftID,
				ReplyToMessageID: s.request, DraftTo: []core.Address{dana}, DraftCc: []core.Address{robin}}})
		return err
	})
	const third = "Dear Counsel,\n\nIs the survey ready?" + ending
	s.mustDecide(t, second, review.Decision{Action: review.ActionApprove, Draft: third})
	s.WaitForJobs(t)
	if d := s.Mailbox.Drafts(); len(d) != 1 || !strings.Contains(d[0].Body, "Is the survey ready?") {
		t.Errorf("after the second edit: %+v", d)
	}
}

// A browser sends line ends as CR LF. That is no edit: the draft stays as it is in Gmail, and the
// audit log does not say that somebody changed it.
func TestLineEndsOfABrowserAreNoEdit(t *testing.T) {
	s := newScene(t, morning)
	s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: strings.ReplaceAll(draft, "\n", "\r\n") + "\r\n"})
	s.WaitForJobs(t)
	if got := s.text(t, "select summary from audit_events where event_type = 'approval.approved'"); got != "Approved an email draft." {
		t.Errorf("the audit log says %q", got)
	}
	if n := s.count(t, "select count(*) from action_executions"); n != 0 {
		t.Errorf("%d actions in Gmail", n)
	}
}

// Two jobs for one approval at the same time, such as a replay beside the first. Whoever waits for the
// choice hears of it once.
func TestTwoJobsAtOnceEndAnApprovalOnce(t *testing.T) {
	var told atomic.Int32
	s := newProposal(t, morning, func(s *scene, deps *review.Deps) {
		deps.OnMatchChosen = func(ctx context.Context, _ pgx.Tx, _ review.Match) error {
			if told.Add(1) > 1 {
				return nil
			}
			// This job is ending the approval. Another one starts, and waits for it.
			if _, err := s.DB.Owner.Exec(ctx, `insert into river.river_job (state, args, kind, max_attempts, queue, priority)
				select 'available', args, kind, max_attempts, queue, priority from river.river_job where kind = $1`, job); err != nil {
				return err
			}
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				var waiting bool
				if err := s.DB.Owner.QueryRow(ctx, `select exists (select from pg_stat_activity
					where datname = current_database() and wait_event_type = 'Lock' and query like 'update approvals%')`).Scan(&waiting); err != nil {
					return err
				}
				if waiting {
					return nil
				}
				if time.Now().After(deadline) {
					t.Error("the second job did not come to the end of the approval")
					return nil
				}
			}
		}
	})
	s.mustDecide(t, s.match, review.Decision{Action: review.ActionMatch, CandidateID: "cand-1"})
	s.WaitForJobs(t)
	if told.Load() != 1 || s.Jobs(t, job, "completed") != 2 {
		t.Errorf("told %d times by %d jobs", told.Load(), s.Jobs(t, job, "completed"))
	}
}
