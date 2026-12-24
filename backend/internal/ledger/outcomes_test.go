package ledger_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/ledger"
)

func one(t *testing.T, d *dbtest.DB, query string, args ...any) string {
	t.Helper()
	var out string
	if err := d.Owner.QueryRow(context.Background(), "select coalesce(("+query+")::text, 'null')", args...).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func exec(t *testing.T, d *dbtest.DB, statement string, args ...any) {
	t.Helper()
	if _, err := d.Owner.Exec(context.Background(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

// PRD FR-11: the audit log has every external action once, says who caused it, and does not
// claim one that did not happen.
func TestWhatTheAuditLogSaysOfAnAction(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	alex := d.User(t, firm, "alex@firm.example", "administrator")
	a := action("k1")
	a.ActorID, a.ActorName = alex, "Alex Morgan"
	audited := func() string {
		return one(t, d, "select count(*) from audit_events")
	}

	if _, _, err := ledger.Do(ctx, d.App, firm, a, nil, func(context.Context) (string, error) { return "", errors.New("down") }); err == nil {
		t.Fatal("the failure was hidden")
	}
	if audited() != "0" {
		t.Error("an action that failed is in the audit log")
	}
	// The second attempt finds that the first one did reach the provider.
	find := func(context.Context) (string, bool, error) { return "task-5", true, nil }
	for range 3 {
		reference, already, err := ledger.Do(ctx, d.App, firm, a, find, func(context.Context) (string, error) { return "", errors.New("must not be called") })
		if reference != "task-5" || !already || err != nil {
			t.Fatalf("got %q, %t, %v; want the task that was found", reference, already, err)
		}
	}
	if audited() != "1" {
		t.Errorf("%s audit records of one action", audited())
	}
	got := one(t, d, `select concat_ws('|', actor_type, actor_id = $1, actor_name, event_type, resource_type, resource_id, summary, metadata_redacted ->> 'target', metadata_redacted ->> 'attempts') from audit_events`, alex)
	if got != "user|t|Alex Morgan|clio.create_task|clio|task-5|Created a call task in Clio.|matter-1|2" {
		t.Errorf("audit record: %s", got)
	}
	if got := one(t, d, "select concat_ws('|', execution_status, provider_response_reference, attempts, coalesce(error, '-'), executed_at is not null) from action_executions"); got != "succeeded|task-5|2|-|t" {
		t.Errorf("ledger: %s", got)
	}
}

// Without a key or a sentence for the audit log nothing may happen outside.
func TestAnActionThatIsNotDescribedIsNotDone(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm, other := d.Firm(t, "Firm A"), d.Firm(t, "Firm B")
	var foreign string
	if err := d.Owner.QueryRow(ctx, "insert into review_items (firm_id, kind, title, reason) values ($1, 'manual', 't', 'r') returning id::text", other).Scan(&foreign); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*ledger.Action){
		"no key":                             func(a *ledger.Action) { a.Key = "" },
		"no summary":                         func(a *ledger.Action) { a.Summary = "" },
		"a type without a verb":              func(a *ledger.Action) { a.Type = "clio" },
		"another firm's review item":         func(a *ledger.Action) { a.ReviewItemID = foreign },
		"an approval that is not in the log": func(a *ledger.Action) { a.ApprovalID = foreign },
	} {
		t.Run(name, func(t *testing.T) {
			a := action("k1")
			change(&a)
			done := false
			_, _, err := ledger.Do(ctx, d.App, firm, a, nil, func(context.Context) (string, error) { done = true; return "x", nil })
			if err == nil || done {
				t.Errorf("%v, done %t; want an error and nothing done", err, done)
			}
		})
	}
	if n := one(t, d, "select count(*) from action_executions"); n != "0" {
		t.Errorf("%s entries in the ledger", n)
	}
}

// Fail closed: when the provider cannot say whether the thing is there, it is not made again.
func TestWhenTheProviderCannotBeAskedNothingIsRepeated(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	attempt := func(find func(context.Context) (string, bool, error), do func(context.Context) (string, error)) error {
		_, _, err := ledger.Do(ctx, d.App, firm, action("k1"), find, do)
		return err
	}
	timeout, done := errors.New("clio: no answer"), 0
	asked := func(context.Context) (string, bool, error) {
		t.Error("a first attempt asked the provider")
		return "", false, nil
	}
	if err := attempt(asked, func(context.Context) (string, error) { return "", timeout }); !errors.Is(err, timeout) {
		t.Fatal(err)
	}
	do := func(context.Context) (string, error) { done++; return "task-1", nil }
	unavailable := errors.New("clio: down " + strings.Repeat("x", 400))
	if err := attempt(func(context.Context) (string, bool, error) { return "", false, unavailable }, do); !errors.Is(err, unavailable) || done != 0 {
		t.Errorf("%v, done %d times; want the error of asking, and nothing done", err, done)
	}
	if got := one(t, d, "select execution_status || ' ' || length(error) from action_executions"); got != "failed 300" {
		t.Errorf("ledger: %s, want a failure with a short error", got)
	}
	if err := attempt(func(context.Context) (string, bool, error) { return "", false, nil }, do); err != nil || done != 1 {
		t.Errorf("once Clio answers again: %v, done %d times", err, done)
	}
}

// A claim holds for ten minutes. Until then the first worker may still be at it.
func TestAClaimIsTakenOverOnlyWhenItIsOld(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, age string
		takenOver bool
	}{{"nine minutes", "9 minutes", false}, {"eleven minutes", "11 minutes", true}} {
		t.Run(c.name, func(t *testing.T) {
			d := dbtest.New(t)
			firm := d.Firm(t, "Firm A")
			exec(t, d, `insert into action_executions (firm_id, action_type, target_provider, idempotency_key, execution_status, started_at, attempts)
				values ($1, 'clio.create_task', 'clio', 'k1', 'running', now() - $2::interval, 1)`, firm, c.age)
			// Many workers come at once. One of them takes over.
			var asked, done, waiting atomic.Int32
			var group sync.WaitGroup
			for range 8 {
				group.Go(func() {
					_, already, err := ledger.Do(ctx, d.App, firm, action("k1"),
						func(context.Context) (string, bool, error) { asked.Add(1); return "", false, nil },
						func(context.Context) (string, error) { done.Add(1); return "task-2", nil })
					if errors.Is(err, ledger.ErrInProgress) {
						waiting.Add(1)
					} else if err != nil {
						t.Error(err)
					} else if !already && !c.takenOver {
						t.Error("a claim that still holds was ignored")
					}
				})
			}
			group.Wait()
			if want := map[bool]int32{true: 1, false: 0}[c.takenOver]; asked.Load() != want || done.Load() != want || !c.takenOver && waiting.Load() != 8 {
				t.Errorf("asked %d times, done %d times, %d told to wait", asked.Load(), done.Load(), waiting.Load())
			}
		})
	}
}

// The job's time runs out while the provider is still working. What the provider did must be
// written down all the same, or the next attempt would do it again.
func TestAnActionIsRecordedAlsoWhenTheJobWasStopped(t *testing.T) {
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	ctx, stop := context.WithCancel(context.Background())
	reference, already, err := ledger.Do(ctx, d.App, firm, action("k1"), nil, func(context.Context) (string, error) { stop(); return "draft-1", nil })
	if reference != "draft-1" || already || err != nil {
		t.Errorf("got %q, %t, %v", reference, already, err)
	}
	if got := one(t, d, "select execution_status || ' ' || (select count(*) from audit_events) from action_executions"); got != "succeeded 1" {
		t.Errorf("ledger and audit records: %s", got)
	}
}

// The provider did the work, and then the database would not take the audit record. The ledger
// may not say "done" without it. The next attempt finds the work and records both.
func TestLedgerAndAuditRecordAreWrittenTogether(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	_, _, err := ledger.Do(ctx, d.App, firm, action("k1"), nil, func(context.Context) (string, error) {
		exec(t, d, "revoke insert on audit_events from luxora_app")
		return "task-3", nil
	})
	if err == nil {
		t.Fatal("an action with no audit record was reported as done")
	}
	if got := one(t, d, "select execution_status from action_executions"); got != "running" {
		t.Errorf("the ledger says %q", got)
	}
	exec(t, d, "grant insert on audit_events to luxora_app")
	exec(t, d, "update action_executions set started_at = now() - interval '1 hour'")
	reference, already, err := ledger.Do(ctx, d.App, firm, action("k1"),
		func(context.Context) (string, bool, error) { return "task-3", true, nil },
		func(context.Context) (string, error) { return "", errors.New("must not be called") })
	if reference != "task-3" || !already || err != nil || one(t, d, "select count(*) from audit_events") != "1" {
		t.Errorf("the next attempt: %q, %t, %v", reference, already, err)
	}
}

// A worker that was taken for dead comes back with an error, after another one did the work: a
// machine that slept, for example. The action was done, and must stay done.
func TestALateFailureDoesNotUndoASuccess(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	started, release, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		_, _, _ = ledger.Do(ctx, d.App, firm, action("k1"), nil, func(context.Context) (string, error) {
			close(started)
			<-release
			return "", errors.New("the connection was lost")
		})
	}()
	<-started
	exec(t, d, "update action_executions set started_at = now() - interval '1 hour'")
	done := 0
	do := func(context.Context) (string, error) { done++; return fmt.Sprintf("task-%d", done), nil }
	if _, _, err := ledger.Do(ctx, d.App, firm, action("k1"), nil, do); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-ended
	if got := one(t, d, "select execution_status from action_executions"); got != "succeeded" {
		t.Errorf("the ledger says %q, want succeeded", got)
	}
	if reference, already, err := ledger.Do(ctx, d.App, firm, action("k1"), nil, do); reference != "task-1" || !already || err != nil || done != 1 {
		t.Errorf("the next attempt: %q, %t, %v; done %d times, want once", reference, already, err, done)
	}
}
