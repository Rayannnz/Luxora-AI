package evaluation_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/db"
	"luxora/backend/internal/evaluation"
)

// fault is something the database refuses, and the way back.
type fault struct{ breaks, restores string }

func without(table, column string) fault {
	return fault{"alter table " + table + " rename column " + column + " to out_of_reach",
		"alter table " + table + " rename column out_of_reach to " + column}
}

func refusing(when, table string) fault {
	return fault{`create or replace function refuse() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$;
		create trigger refuse before ` + when + " execute function refuse()", "drop trigger refuse on " + table}
}

// The run, its job and its line in the audit log come together or not at all: a run without a job
// would look as if it was at work.
func TestAnEvaluationIsStartedWholeOrNotAtAll(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		name  string
		fault fault
	}{
		{"the turn of two administrators", fault{"revoke update on firms from luxora_app", "grant update on firms to luxora_app"}},
		{"the firm's settings", without("firms", "ai_model")},
		{"a run that had stopped", refusing("update on ai_evaluations for each statement", "ai_evaluations")},
		{"the run", refusing("insert on ai_evaluations for each statement", "ai_evaluations")},
		{"the job", refusing("insert on river.river_job for each statement", "river.river_job")},
		{"the run's job", refusing("update on ai_evaluations for each row when (new.job_id is not null)", "ai_evaluations")},
		{"the audit log", refusing("insert on audit_events for each statement", "audit_events")},
	} {
		w.exec(t, c.fault.breaks)
		var refused *pgconn.PgError
		if err := w.start(); !errors.As(err, &refused) {
			t.Errorf("%s: %v, want the database's error", c.name, err)
		}
		w.exec(t, c.fault.restores)
		if got := w.one(t, "select concat_ws(' ', (select count(*) from ai_evaluations), (select count(*) from river.river_job), (select count(*) from audit_events))"); got != "0 0 0" {
			t.Errorf("%s: runs, jobs and audit records %s, want none", c.name, got)
		}
	}
	w.mustStart(t)
}

// "No evaluation yet" is something else than one that cannot be read.
func TestResultsThatCannotBeReadAreAnError(t *testing.T) {
	w := newWorld(t)
	w.mustStart(t)
	w.latest(t)
	settings := w.Firm(t).AI
	f := without("ai_evaluations", "passed")
	w.exec(t, f.breaks)
	for range 2 {
		err := db.WithFirm(context.Background(), w.DB.App, w.FirmID, func(tx pgx.Tx) error {
			runs, err := evaluation.Latest(context.Background(), tx, settings)
			if runs != nil {
				t.Errorf("an error came with %d runs", len(runs))
			}
			return err
		})
		if err == nil || !strings.HasPrefix(err.Error(), "evaluation: ") {
			t.Errorf("got %v", err)
		}
	}
	w.exec(t, f.restores)
	if got := w.latest(t); got.Status != "running" {
		t.Errorf("afterwards: %+v", got)
	}
}

// A database that refuses a step does not leave the run at work for ever, and no answer is counted
// that was not saved.
func TestAnEvaluationThatCannotBeSavedEnds(t *testing.T) {
	for _, c := range []struct {
		name     string
		fault    fault
		answered int // before the fault
		requests int
	}{
		{"the run", without("ai_evaluations", "total"), 0, 0},
		{"a slot", refusing("insert on ai_leases for each statement", "ai_leases"), 0, 0},
		{"the calls", refusing("insert on ai_calls for each statement", "ai_calls"), 0, 4},
		{"an answer", refusing("update on ai_evaluations for each row when (new.answered > old.answered)", "ai_evaluations"), 0, 4},
		{"the end", refusing("update on ai_evaluations for each row when (new.status = 'finished')", "ai_evaluations"), 11, 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.mustStart(t)
			w.exec(t, "update ai_evaluations set answered = $1", c.answered)
			w.exec(t, c.fault.breaks)
			w.work(t)
			w.untilDone(t)
			w.exec(t, c.fault.restores)
			got := w.latest(t)
			if got.Status != "failed" || got.Problem != "Something went wrong. Try again in a moment." || got.Answered != c.answered || got.Passed != 0 {
				t.Errorf("got %+v, want a failed run with %d answers", got, c.answered)
			}
			if n := len(w.model.Requests()); n != c.requests {
				t.Errorf("%d requests, want %d", n, c.requests)
			}
			if n := w.one(t, "select count(*) from audit_events where event_type = 'ai.evaluation_finished'"); n != "0" {
				t.Error("the audit log says that it finished")
			}
		})
	}
}

// Even the failure cannot be saved. The job then stays a failed job, which is tried again, and
// ends the run once the database takes it.
func TestAFailureThatCannotBeSavedIsTriedAgain(t *testing.T) {
	w := newWorld(t)
	w.mustStart(t)
	w.exec(t, "update ai_evaluations set total = 11") // the case set was changed: no attempt can help
	f := refusing("update on ai_evaluations for each statement", "ai_evaluations")
	w.exec(t, f.breaks)
	w.work(t)
	w.WaitForJobs(t)
	if w.Jobs(t, "ai_evaluation", "retryable") != 1 {
		t.Fatal("the job is not waiting to be tried again")
	}
	if text := w.one(t, "select errors[1]->>'error' from river.river_job"); !strings.Contains(text, "case set was changed") || !strings.Contains(text, "injected fault") {
		t.Errorf("the job says %q, want both errors", text)
	}
	w.exec(t, f.restores)
	w.untilDone(t)
	if got := w.latest(t); got.Status != "failed" || !strings.Contains(got.Problem, "was updated") {
		t.Errorf("got %+v", got)
	}
}

// A slot that was not given back costs time, not the answer: it is saved, and the next case waits
// until the slot runs out.
func TestASlotThatIsNotGivenBack(t *testing.T) {
	w := newWorld(t)
	w.mustStart(t)
	f := refusing("delete on ai_leases for each row", "ai_leases")
	w.exec(t, f.breaks)
	w.work(t)
	w.WaitForJobs(t)
	if got := w.latest(t); got.Status != "running" || got.Answered != 1 {
		t.Errorf("got %+v, want one answer saved", got)
	}
	if w.Jobs(t, "ai_evaluation", "scheduled") != 1 {
		t.Error("the next case is not waiting for the slot")
	}
	w.exec(t, f.restores)
	w.exec(t, "update ai_leases set expires_at = now() - interval '1 second'")
	w.untilDone(t)
	if got := w.latest(t); got.Status != "finished" || got.Answered != got.Total {
		t.Errorf("in the end: %+v", got)
	}
}

func TestAModelThatIsTooSlow(t *testing.T) {
	slow := aifake.Answer{Delay: 5 * time.Second}
	w := newWorld(t, slow, slow, slow)
	w.exec(t, "alter table firms drop constraint firms_ai_timeout_seconds_check") // no firm can set one second
	w.exec(t, "update firms set ai_timeout_seconds = 1")
	w.mustStart(t)
	w.exec(t, "update river.river_job set attempt = max_attempts - 1")
	w.work(t)
	w.untilDone(t)
	if got := w.latest(t); got.Status != "failed" || !strings.Contains(got.Problem, "did not answer in time") || got.Answered != 0 {
		t.Errorf("got %+v", got)
	}
	if outcomes := w.one(t, "select string_agg(distinct outcome, ',') from ai_calls"); outcomes != "timeout" {
		t.Errorf("the calls are recorded as %s", outcomes)
	}
}
