package ledger_test

import (
	"context"
	"errors"
	"testing"

	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/ledger"
)

// A worker that was taken for dead comes back with an error while the one that took over is still
// at work. The action is still being done, so a third worker must wait and not start it as well.
func TestALateFailureDoesNotEndTheNewClaim(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	// start begins an attempt that stays at work until its answer is given.
	start := func() (answer chan error, ended chan struct{}) {
		started := make(chan struct{})
		answer, ended = make(chan error), make(chan struct{})
		go func() {
			defer close(ended)
			_, _, _ = ledger.Do(ctx, d.App, firm, action("k1"), nil, func(context.Context) (string, error) {
				close(started)
				return "task-1", <-answer
			})
		}()
		select {
		case <-started:
		case <-ended:
			t.Fatal("the attempt did not start")
		}
		return answer, ended
	}
	first, firstEnded := start()
	exec(t, d, "update action_executions set started_at = now() - interval '1 hour'")
	second, secondEnded := start()

	first <- errors.New("the connection was lost")
	<-firstEnded
	_, _, err := ledger.Do(ctx, d.App, firm, action("k1"), nil, func(context.Context) (string, error) {
		t.Error("the action was started while another worker was at it")
		return "task-2", nil
	})
	if !errors.Is(err, ledger.ErrInProgress) {
		t.Errorf("a third worker got %v, want ErrInProgress", err)
	}
	second <- nil
	<-secondEnded
	if got := one(t, d, "select execution_status || ' ' || provider_response_reference from action_executions"); got != "succeeded task-1" {
		t.Errorf("the ledger says %q", got)
	}
}
