package review_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/review"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// decided records a decision while the firm is closed, so that its job rests in the queue, and
// lets the firm open. The test then runs the attempts itself, with carry.
func (s *scene) decided(t *testing.T, id string, d review.Decision) {
	t.Helper()
	s.mustDecide(t, id, d)
	s.WaitForJobs(t)
	if n := s.count(t, "select count(*) from approvals where completed_at is null"); n != 1 {
		t.Fatalf("%d approvals wait for the opening", n)
	}
	s.Clock.Advance(14 * time.Hour)
}

func (s *scene) deps() review.Deps {
	return review.Deps{Pool: s.DB.App, Connectors: s.Connectors, Clock: s.Clock}
}

func (s *scene) carry(t *testing.T, deps review.Deps) error {
	t.Helper()
	return review.Work(context.Background(), deps, review.Args{FirmID: s.FirmID, ApprovalID: s.text(t, "select id::text from approvals"), ReviewID: "R-1"})
}

func (s *scene) stillOpen(t *testing.T) bool {
	t.Helper()
	return s.count(t, "select count(*) from approvals where completed_at is null") == 1
}

// A decision, the item's new status, its audit record and its job are saved together or not at
// all. The person is told, and can decide again.
func TestADecisionIsSavedWholeWhereverTheDatabaseFails(t *testing.T) {
	s := newSender(t, evening)
	saved := func() string {
		status, _ := s.item(t, s.check)
		return status + " " + s.text(t, `select (select count(*) from approvals) || ' ' || (select count(*) from audit_events where event_type like 'approval.%') || ' ' || (select count(*) from river.river_job)`)
	}
	d := s.approve(rewrite)
	d.Number, d.Now = int64(s.count(t, "select number from review_items where 'R-' || number = $1", s.check)), s.Clock.Now()
	d.User = core.User{ID: s.StaffID, FirmID: s.FirmID, Name: "Sam Lee", Role: core.RoleStaff}
	atEachStatement(t, s.World, func(pool *pgxpool.Pool) error {
		return db.WithFirm(s.ctx, pool, s.FirmID, func(tx pgx.Tx) error { return review.Decide(s.ctx, tx, d) })
	}, func(statement string, err error) {
		if err == nil || saved() != "pending 0 0 0" {
			t.Errorf("failing at %q: %v, %s", statement, err, saved())
		}
	})
	if got := saved(); got != "approved 1 1 1" {
		t.Errorf("in the end: %s", got)
	}
}

// PRD FR-09: whatever statement the database fails at, the attempt reports it, and the attempts
// after it end with one email, sent once with the edited text, labelled and on record.
func TestAnApprovedEmailIsSentOnceWhereverTheDatabaseFails(t *testing.T) {
	s := newSender(t, evening)
	s.decided(t, s.check, s.approve(rewrite))
	atEachStatement(t, s.World, func(pool *pgxpool.Pool) error {
		deps := s.deps()
		deps.Pool = pool
		return s.carry(t, deps)
	}, func(statement string, err error) {
		if err == nil || !s.stillOpen(t) || len(s.Mailbox.Sent()) > 1 {
			t.Errorf("failing at %q: %v, %d sent", statement, err, len(s.Mailbox.Sent()))
		}
	})
	s.sentOnce(t, rewrite)
}

// The same for a task in Clio: one task, however often the attempt was cut off.
func TestAnApprovedTaskIsCreatedOnceWhereverTheDatabaseFails(t *testing.T) {
	t.Parallel()
	s := newScene(t, evening)
	s.decided(t, s.change, review.Decision{Action: review.ActionApprove})
	atEachStatement(t, s.World, func(pool *pgxpool.Pool) error {
		deps := s.deps()
		deps.Pool = pool
		return s.carry(t, deps)
	}, func(statement string, err error) {
		if err == nil || !s.stillOpen(t) || len(s.Clio.CreatedTasks()) > 1 {
			t.Errorf("failing at %q: %v, %d tasks", statement, err, len(s.Clio.CreatedTasks()))
		}
	})
	if n := s.count(t, "select count(*) from audit_events where event_type = 'clio.create_task'"); n != 1 || len(s.Clio.CreatedTasks()) != 1 || s.stillOpen(t) {
		t.Errorf("in the end: %d tasks, %d records", len(s.Clio.CreatedTasks()), n)
	}
}

// An approval that is not carried out ends with its reason on the item and in the audit log, or
// goes on waiting: never an item that says one thing and an approval that says another.
func TestAnApprovalThatIsNotCarriedOutEndsWhole(t *testing.T) {
	for name, tc := range map[string]struct {
		change     func(t *testing.T, s *scene)
		from, to   string // the status of the item, and how many records say so
		audit, say string
	}{
		"superseded": {func(_ *testing.T, s *scene) {
			s.Clio.AddTask(core.Task{ProviderID: s.task, MatterProviderID: s.matter, Name: "Follow up re: survey", Complete: true})
		}, "approved 0", "superseded 1", "approval.superseded", "The original task was completed in Clio"},
		"given back": {func(t *testing.T, s *scene) {
			s.exec(t, "alter table users drop constraint users_role_check")
			s.exec(t, "update users set role = 'none' where id = $1", s.StaffID)
		}, "approved 0", "pending 1", "approval.returned", "may no longer approve"},
		"given back, and queued again meanwhile": {func(t *testing.T, s *scene) {
			s.exec(t, "alter table users drop constraint users_role_check")
			s.exec(t, "update users set role = 'none' where id = $1", s.StaffID)
			s.InFirm(t, func(tx pgx.Tx) error {
				_, _, err := store.AddReviewItem(context.Background(), tx, store.ReviewItem{Kind: review.KindManual, Title: "Again", Reason: "Again.", DedupeKey: review.KindClioChange})
				return err
			})
		}, "approved 0", "superseded 1", "approval.returned", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScene(t, evening)
			s.decided(t, s.change, review.Decision{Action: review.ActionApprove})
			tc.change(t, s)
			state := func() string {
				status, _ := s.item(t, s.change)
				return status + " " + s.text(t, "select count(*)::text from audit_events where event_type = $1", tc.audit)
			}
			atEachStatement(t, s.World, func(pool *pgxpool.Pool) error {
				deps := s.deps()
				deps.Pool = pool
				return s.carry(t, deps)
			}, func(statement string, err error) {
				if err == nil || !s.stillOpen(t) || state() != tc.from {
					t.Errorf("failing at %q: %v, %s", statement, err, state())
				}
			})
			if _, reason := s.item(t, s.change); state() != tc.to || s.stillOpen(t) || !strings.Contains(reason, tc.say) {
				t.Errorf("in the end: %s: %s", state(), reason)
			}
			if len(s.Clio.CreatedTasks()) != 0 {
				t.Error("a task was created")
			}
		})
	}
}

// After a reset of the firm's data, or with a mailbox that was deleted, a job can be left whose
// approval is gone. There is nothing to carry out, and that is no failure.
func TestAJobWhoseApprovalIsGoneEndsQuietly(t *testing.T) {
	t.Parallel()
	s := newScene(t, morning)
	before := s.Mailbox.Drafts()
	s.InFirm(t, func(tx pgx.Tx) error {
		_, err := queue.Insert(s.ctx, tx, review.Args{FirmID: s.FirmID, ApprovalID: "7d0c5c0e-3f0b-4c5e-9d53-0a1f4c1b2e77", ReviewID: "R-999"}, &river.InsertOpts{MaxAttempts: 5})
		return err
	})
	s.WaitForJobs(t)
	if got := s.text(t, "select string_agg(state || ' ' || attempt || ' ' || coalesce(array_length(errors, 1), 0), ', ') from river.river_job"); got != "completed 1 0" {
		t.Errorf("the job: %s", got)
	}
	after := s.Mailbox.Drafts()
	if len(s.Mailbox.Sent()) != 0 || len(after) != len(before) || after[0].MessageID != before[0].MessageID || after[0].Body != before[0].Body {
		t.Errorf("%d sent, drafts %+v", len(s.Mailbox.Sent()), after)
	}
	if labels := s.Mailbox.MessageLabels(s.request); !slices.Equal(labels, []string{"SENT"}) {
		t.Errorf("labels %v", labels)
	}
	if n := s.count(t, "select count(*) from action_executions"); n != 0 || len(s.Clio.CreatedTasks()) != 0 {
		t.Errorf("%d actions, %d tasks created", n, len(s.Clio.CreatedTasks()))
	}
}

// stubClio fails at the call that is given an error.
type stubClio struct {
	clio.Client
	matters, named error
}

func (c stubClio) Matters(ctx context.Context, ids []string) ([]core.Matter, error) {
	if c.matters != nil {
		return nil, c.matters
	}
	return c.Client.Matters(ctx, ids)
}

func (c stubClio) OpenTasksNamed(ctx context.Context, matterID, name string) ([]core.Task, error) {
	if c.named != nil {
		return nil, c.named
	}
	return c.Client.OpenTasksNamed(ctx, matterID, name)
}

// AGENTS rule 18: a check that cannot be made is no permission. The approval waits, and no task is
// created on a guess.
func TestNoTaskIsCreatedWhenACheckCannotBeMade(t *testing.T) {
	t.Parallel()
	s := newScene(t, evening)
	s.decided(t, s.change, review.Decision{Action: review.ActionApprove})
	broken := errors.New("clio: no answer")
	refused := func(name string, deps review.Deps) {
		t.Helper()
		if err := s.carry(t, deps); err == nil || !s.stillOpen(t) || len(s.Clio.CreatedTasks()) != 0 {
			t.Errorf("%s: %v, %d tasks", name, err, len(s.Clio.CreatedTasks()))
		}
	}
	with := func(c stubClio) review.Deps {
		deps := s.deps()
		deps.Connectors.Clio = func(ctx context.Context, firmID string) (clio.Client, error) {
			client, err := s.Connectors.Clio(ctx, firmID)
			c.Client = client
			return c, err
		}
		return deps
	}
	closed := s.deps()
	closed.Connectors.Clio = func(context.Context, string) (clio.Client, error) { return nil, connect.ErrNotConnected }
	refused("Clio is not connected", closed)
	refused("the matter cannot be read", with(stubClio{matters: broken}))
	refused("the open tasks cannot be read", with(stubClio{named: broken}))

	s.exec(t, "update firms set working_days = '{}'")
	refused("the hours are not valid", s.deps())
	s.exec(t, "update firms set working_days = '{mon,tue,wed,thu,fri}'")

	s.exec(t, "create table kept as select id, payload from review_items")
	s.exec(t, "update review_items set payload = '{}'")
	refused("the item holds no task", s.deps())
	s.exec(t, `update review_items set payload = '"text"'`)
	refused("the item cannot be read", s.deps())
	s.exec(t, "update review_items i set payload = k.payload from kept k where k.id = i.id")

	if err := s.carry(t, s.deps()); err != nil || len(s.Clio.CreatedTasks()) != 1 || s.stillOpen(t) {
		t.Errorf("with everything back: %v, %d tasks", err, len(s.Clio.CreatedTasks()))
	}
}

// A draft approved as it stands, for a mailbox that sends nothing, leaves nothing to do in Gmail.
// A job that finds such an approval open only closes it.
func TestNothingToDoClosesTheApproval(t *testing.T) {
	t.Parallel()
	s := newScene(t, morning)
	s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove})
	s.exec(t, "update approvals set completed_at = null")
	if err := s.carry(t, s.deps()); err != nil || s.stillOpen(t) {
		t.Errorf("error %v", err)
	}
	if d := s.Mailbox.Drafts(); len(d) != 1 || d[0].Body != draft || s.count(t, "select count(*) from action_executions") != 0 {
		t.Errorf("drafts %+v", d)
	}
}

// The matter a person chose must be one that the item offered. A program that waits for no choice
// closes the approval all the same.
func TestAChoiceThatTheItemDoesNotOffer(t *testing.T) {
	t.Parallel()
	s := newProposal(t, evening, func(*scene, *review.Deps) {})
	s.decided(t, s.match, review.Decision{Action: review.ActionMatch, CandidateID: "cand-1"})
	told := 0
	deps := s.deps()
	deps.OnMatchChosen = func(context.Context, pgx.Tx, review.Match) error { told++; return nil }
	s.exec(t, "update approvals set candidate_id = 'cand-9'")
	if err := s.carry(t, deps); err == nil || told != 0 || !s.stillOpen(t) {
		t.Errorf("error %v, told %d times", err, told)
	}
	s.exec(t, "update approvals set candidate_id = 'cand-1'")
	if err := s.carry(t, s.deps()); err != nil || s.stillOpen(t) {
		t.Errorf("without anybody to tell: %v", err)
	}
}

// PRD FR-08: the email is out and its label is missing. The approval stays open until the label is
// there, except when the email went out from another mailbox, which labels its own.
func TestTheLabelOfASentEmailIsCaughtUp(t *testing.T) {
	for name, elsewhere := range map[string]bool{"this mailbox": false, "another mailbox": true} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t, evening)
			s.decided(t, s.check, s.approve(""))
			s.Mailbox.FailNext(1, gmailfake.Failure{Method: "messages.modify", Status: 500})
			if err := s.carry(t, s.deps()); err == nil || len(s.Mailbox.Sent()) != 1 {
				t.Fatalf("%v, %d sent", err, len(s.Mailbox.Sent()))
			}
			deps := s.deps()
			deps.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return nil, connect.ErrNotConnected }
			if err := s.carry(t, deps); !errors.Is(err, connect.ErrNotConnected) || !s.stillOpen(t) {
				t.Errorf("without the mailbox: %v", err)
			}
			if elsewhere {
				s.exec(t, "update action_executions set provider_response_reference = 'their-message' where action_type = 'gmail.send_answer'")
			}
			if err := s.carry(t, s.deps()); err != nil || s.stillOpen(t) {
				t.Errorf("in the end: %v", err)
			}
			if labelled := slices.Contains(s.Mailbox.MessageLabels(s.Mailbox.Sent()[0].MessageID), "Email Replies"); labelled == elsewhere || len(s.Mailbox.Sent()) != 1 {
				t.Errorf("labelled: %t, %d sent", labelled, len(s.Mailbox.Sent()))
			}
		})
	}
}

// Gmail that gives no answer to a check before the edit or the sending: the draft stays as it is.
func TestADraftIsLeftAloneWhenGmailDoesNotAnswer(t *testing.T) {
	s := newSender(t, evening)
	s.decided(t, s.check, s.approve(rewrite))
	key := s.answerKey(t)
	unchanged := func(name string, err error) {
		t.Helper()
		if err == nil || !s.stillOpen(t) {
			t.Errorf("%s: %v", name, err)
		}
		s.notSent(t, 1)
		if s.Mailbox.Drafts()[0].Body != draft {
			t.Errorf("%s: the draft was changed", name)
		}
	}
	deps := s.deps()
	deps.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return nil, connect.ErrNotConnected }
	unchanged("not connected", s.carry(t, deps))
	s.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.get", Status: 500})
	unchanged("the draft cannot be read", s.carry(t, s.deps()))
	// An earlier run's sending is not settled, and Gmail cannot say how it ended.
	s.exec(t, `insert into action_executions (firm_id, approval_id, review_item_id, action_type, target_provider, target_record_id, idempotency_key, execution_status, send_mark, attempts)
		select firm_id, id, review_item_id, 'gmail.send_answer', 'gmail', $1, $2, 'failed', 'a mark', 1 from approvals`, s.thread, key)
	s.Mailbox.FailNext(1, gmailfake.Failure{Method: "labels.list", Status: 500})
	unchanged("an earlier sending is not settled", s.carry(t, s.deps()))

	if err := s.carry(t, s.deps()); err != nil {
		t.Fatal(err)
	}
	s.sentOnce(t, rewrite)
}

// answerKey is the ledger's key of the answer to the email of the item.
func (s *scene) answerKey(t *testing.T) string {
	t.Helper()
	thread, err := s.gmail(t).Thread(context.Background(), s.thread)
	if err != nil {
		t.Fatal(err)
	}
	key, err := rules.AnswerSendKey(s.FirmID, thread.Messages[0].MessageIDHeader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// meanwhile is a mailbox in which something happens at one call of the job. Each is used once.
type meanwhile struct {
	gmail.Client
	draft, label func()
	update       error
}

func (m *meanwhile) Draft(ctx context.Context, id string) (core.Message, error) {
	if m.draft != nil {
		m.draft()
		m.draft = nil
	}
	return m.Client.Draft(ctx, id)
}

func (m *meanwhile) FindLabel(ctx context.Context, label core.GmailLabel) (string, bool, error) {
	if m.label != nil {
		m.label()
		m.label = nil
	}
	return m.Client.FindLabel(ctx, label)
}

func (m *meanwhile) UpdateDraft(ctx context.Context, id string, replyTo core.Message, to, cc []core.Address, body string) (gmail.Draft, error) {
	if m.update != nil {
		return gmail.Draft{}, m.update
	}
	return m.Client.UpdateDraft(ctx, id, replyTo, to, cc, body)
}

// What happens between the checks and the write counts as much as what happened before them.
func TestWhatHappensWhileAnApprovalIsCarriedOut(t *testing.T) {
	const elsewhere = "already answered from another mailbox"
	for name, tc := range map[string]struct {
		edit   string
		during func(t *testing.T, s *scene, m *meanwhile)
		waits  bool // for the next opening
		status string
		reason string
	}{
		"the firm closes before the edit": {rewrite, func(_ *testing.T, s *scene, m *meanwhile) {
			m.draft = func() { s.Clock.Advance(10 * time.Hour) }
		}, true, "approved", ""},
		"the firm closes just before the sending": {"", func(_ *testing.T, s *scene, m *meanwhile) {
			m.label = func() { s.Clock.Advance(10 * time.Hour) }
		}, true, "approved", ""},
		"the draft is deleted before the edit": {rewrite, func(_ *testing.T, _ *scene, m *meanwhile) {
			m.update = gmail.ErrNotFound
		}, false, "superseded", "no longer in Gmail"},
		"answered from another mailbox before": {"", func(t *testing.T, s *scene, _ *meanwhile) { s.answeredElsewhere(t) }, false, "superseded", elsewhere},
		"answered from another mailbox meanwhile": {"", func(t *testing.T, s *scene, m *meanwhile) {
			m.draft = func() { s.answeredElsewhere(t) }
		}, false, "superseded", elsewhere},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t, evening)
			s.decided(t, s.check, s.approve(tc.edit))
			m := &meanwhile{Client: s.gmail(t)}
			tc.during(t, s, m)
			deps := s.deps()
			deps.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return m, nil }
			err := s.carry(t, deps)
			var snooze *river.JobSnoozeError
			if waits := errors.As(err, &snooze) && snooze.Duration > 0; waits != tc.waits || !waits && err != nil || s.stillOpen(t) != tc.waits {
				t.Errorf("error %v, still open: %t", err, s.stillOpen(t))
			}
			if status, reason := s.item(t, s.check); status != tc.status || !strings.Contains(reason, tc.reason) {
				t.Errorf("the item is %s: %s", status, reason)
			}
			s.notSent(t, 1)
			if s.Mailbox.Drafts()[0].Body != draft {
				t.Error("the draft was changed")
			}
		})
	}
}

func (s *scene) answeredElsewhere(t *testing.T) {
	t.Helper()
	s.exec(t, `insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key, execution_status, provider_response_reference, attempts)
		values ($1, $2, 'gmail', 'their-thread', $3, 'succeeded', 'their-message', 1)`, s.FirmID, drafts.Answer, s.answerKey(t))
}

// A rejected draft whose conversation cannot be read stays until it can.
func TestARejectedDraftWaitsForGmail(t *testing.T) {
	t.Parallel()
	s := newScene(t, evening)
	s.decided(t, s.check, review.Decision{Action: review.ActionReject})
	s.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.get", Status: 500})
	if err := s.carry(t, s.deps()); err == nil || !s.stillOpen(t) || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("error %v, %d drafts", err, len(s.Mailbox.Drafts()))
	}
	if err := s.carry(t, s.deps()); err != nil || s.stillOpen(t) || len(s.Mailbox.Drafts()) != 0 {
		t.Errorf("the next attempt: %v, %d drafts", err, len(s.Mailbox.Drafts()))
	}
}
