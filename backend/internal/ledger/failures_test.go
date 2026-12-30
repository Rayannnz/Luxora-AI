package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/ledger"
)

// The action was done and the database could not take that down. The caller gets an error, and the
// next attempt finds the result at the provider instead of doing the action a second time, also
// when that attempt cannot be written down either.
func TestADoneActionThatCouldNotBeRecordedIsNotRepeated(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	exec(t, d, `create function refuse() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$;
		create trigger refuse before update on action_executions for each row when (new.execution_status = 'succeeded') execute function refuse()`)
	done := 0
	do := func(context.Context) (string, error) { done++; return "task-77", nil }
	find := func(context.Context) (string, bool, error) { return "task-77", done > 0, nil }
	for attempt := 1; attempt <= 2; attempt++ {
		reference, already, err := ledger.Do(ctx, d.App, firm, action("k1"), find, do)
		var refused *pgconn.PgError
		if !errors.As(err, &refused) || already {
			t.Errorf("attempt %d: %q, %t, %v; want the database's error", attempt, reference, already, err)
		}
		if got := one(t, d, "select execution_status || ' ' || (select count(*) from audit_events) from action_executions"); got != "running 0" {
			t.Errorf("attempt %d left the ledger and the audit log at %s, want running 0", attempt, got)
		}
		// The worker's claim runs out.
		exec(t, d, "update action_executions set started_at = now() - interval '1 day'")
	}
	exec(t, d, "drop trigger refuse on action_executions")
	reference, already, err := ledger.Do(ctx, d.App, firm, action("k1"), find, do)
	if err != nil || !already || reference != "task-77" || done != 1 {
		t.Errorf("in the end: %q, %t, %v, done %d times", reference, already, err, done)
	}
	if got := one(t, d, "select execution_status || ' ' || provider_response_reference || ' ' || (select count(*) from audit_events) from action_executions"); got != "succeeded task-77 1" {
		t.Errorf("the ledger says %s", got)
	}
}
