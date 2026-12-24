package ledger_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/ledger"
)

func action(key string) ledger.Action {
	return ledger.Action{Key: key, Type: "clio.create_task", TargetID: "matter-1", Summary: "Created a call task in Clio."}
}

func TestAnActionIsDoneOnce(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")

	calls := 0
	do := func(context.Context) (string, error) { calls++; return "task-77", nil }

	reference, already, err := ledger.Do(ctx, d.App, firm, action("k1"), nil, do)
	if err != nil || already || reference != "task-77" {
		t.Fatalf("first time: %q %t %v", reference, already, err)
	}
	reference, already, err = ledger.Do(ctx, d.App, firm, action("k1"), nil, do)
	if err != nil || !already || reference != "task-77" || calls != 1 {
		t.Fatalf("second time: %q %t %v, done %d times", reference, already, err, calls)
	}

	// The audit log has it once, and another firm with the same key is a different action.
	var audited int
	if err := d.Owner.QueryRow(ctx, "select count(*) from audit_events where event_type = 'clio.create_task'").Scan(&audited); err != nil {
		t.Fatal(err)
	}
	other := d.Firm(t, "Firm B")
	if _, already, err := ledger.Do(ctx, d.App, other, action("k1"), nil, do); err != nil || already {
		t.Errorf("another firm: already %t, %v", already, err)
	}
	if audited != 1 || calls != 2 {
		t.Errorf("audited %d times, done %d times", audited, calls)
	}

	if _, _, err := ledger.Do(ctx, d.App, firm, ledger.Action{Key: "k", Type: "nonsense"}, nil, do); err == nil {
		t.Error("an action with no summary and a bad type was accepted")
	}
}

func TestAFailedActionCanBeTriedAgain(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")

	down := errors.New("clio: Clio answered with HTTP status 503")
	if _, _, err := ledger.Do(ctx, d.App, firm, action("k1"), nil, func(context.Context) (string, error) { return "", down }); !errors.Is(err, down) {
		t.Fatalf("got %v", err)
	}
	var status, recorded string
	if err := d.Owner.QueryRow(ctx, "select execution_status, error from action_executions").Scan(&status, &recorded); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || recorded != down.Error() {
		t.Errorf("after a failure: %q %q", status, recorded)
	}

	// The next attempt asks the provider first. It is not there, so the action is done.
	asked, done := 0, 0
	find := func(context.Context) (string, bool, error) { asked++; return "", false, nil }
	reference, already, err := ledger.Do(ctx, d.App, firm, action("k1"), find, func(context.Context) (string, error) { done++; return "task-1", nil })
	if err != nil || already || reference != "task-1" || asked != 1 || done != 1 {
		t.Errorf("retry: %q %t %v, asked %d, done %d", reference, already, err, asked, done)
	}
}

// A worker can die after the provider did the work and before the ledger was told.
func TestWorkLostInACrashIsFoundNotRepeated(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")

	started := make(chan struct{})
	release := make(chan struct{})
	go func() {
		_, _, _ = ledger.Do(ctx, d.App, firm, action("k1"), nil, func(context.Context) (string, error) {
			close(started)
			<-release
			return "", errors.New("the worker died")
		})
	}()
	<-started

	// While the first worker holds its claim, a second one waits its turn.
	if _, _, err := ledger.Do(ctx, d.App, firm, action("k1"), nil, nil); !errors.Is(err, ledger.ErrInProgress) {
		t.Fatalf("a second worker: got %v, want ErrInProgress", err)
	}

	// The claim is old: the first worker is taken for dead.
	if _, err := d.Owner.Exec(ctx, "update action_executions set started_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	done := 0
	reference, already, err := ledger.Do(ctx, d.App, firm, action("k1"),
		func(context.Context) (string, bool, error) { return "task-9", true, nil },
		func(context.Context) (string, error) { done++; return "task-10", nil })
	if err != nil || !already || reference != "task-9" || done != 0 {
		t.Errorf("after a crash: %q %t %v, done %d times", reference, already, err, done)
	}
	close(release)
}

func TestManyWorkersOneAction(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")

	var done, succeeded, waiting atomic.Int32
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			_, _, err := ledger.Do(ctx, d.App, firm, action("k1"), nil, func(context.Context) (string, error) {
				done.Add(1)
				time.Sleep(50 * time.Millisecond)
				return "draft-1", nil
			})
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, ledger.ErrInProgress):
				waiting.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	group.Wait()
	if done.Load() != 1 || succeeded.Load()+waiting.Load() != 12 {
		t.Errorf("done %d times; %d succeeded, %d told to wait", done.Load(), succeeded.Load(), waiting.Load())
	}
}
