// Package ledger makes an action outside our database happen once, however often the job
// that performs it runs (PRD FR-09).
//
// Creating a Gmail draft, adding a label, creating a Clio task: none of these is undone by
// rolling back a transaction, and a job can be retried after a crash at any point. So every
// such action goes through Do, which records it in action_executions under an idempotency
// key and refuses to do the same thing twice.
package ledger

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/db"
)

// Action describes one thing done outside our database.
type Action struct {
	// Key is the idempotency key, built by the rules package. The same real-world action
	// always has the same key.
	Key string
	// Type names the action as "provider.verb": gmail.create_draft, gmail.update_draft,
	// gmail.delete_draft, gmail.add_label, gmail.create_label, clio.create_task.
	Type string
	// TargetID is the provider's id of what is acted on: a thread, a message, a matter.
	TargetID string
	// ReviewItemID and ApprovalID are our ids, when the action comes from a review item or
	// an approval. Empty otherwise.
	ReviewItemID string
	ApprovalID   string
	// Summary is the sentence the audit log shows when the action succeeds. It must not
	// hold email text, a task description or a key.
	Summary string
	// ActorID and ActorName name the user who caused the action. Empty for the system.
	ActorID   string
	ActorName string
}

// ErrInProgress means another worker is doing this action right now. Snooze the job for a
// short time and try again: do not fail it.
var ErrInProgress = errors.New("ledger: the action is being done elsewhere")

// claimLasts is how long a worker's claim on an action holds if the worker dies. After
// that, another attempt may take over.
const claimLasts = 10 * time.Minute

// Do performs the action unless the ledger shows it was done before.
//
// do carries the action out and returns the provider's id of the result: the draft id, the
// task id.
//
// find may be nil. It is asked before do when an earlier attempt may have reached the
// provider without the ledger hearing of it, for example because the worker died in between.
// It reports whether the result already exists there. Give one whenever the provider can be
// asked: without it, such a crash can make the action happen twice.
//
// already is true when nothing was done now because the action had been done before.
// When do fails, its error is returned and the action may be tried again later.
func Do(ctx context.Context, pool *pgxpool.Pool, firmID string, a Action,
	find func(ctx context.Context) (reference string, found bool, err error),
	do func(ctx context.Context) (reference string, err error),
) (reference string, already bool, err error) {
	provider, _, hasVerb := strings.Cut(a.Type, ".")
	if a.Key == "" || a.Summary == "" || !hasVerb {
		return "", false, errors.New("ledger: an action needs a key, a type such as gmail.create_draft, and a summary")
	}

	var status string
	var earlier *string
	var attempts int
	var claimed bool
	err = db.WithFirm(ctx, pool, firmID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			insert into action_executions
				(firm_id, approval_id, review_item_id, action_type, target_provider, target_record_id, idempotency_key)
			values (current_firm(), $1, $2, $3, $4, $5, $6)
			on conflict (firm_id, idempotency_key) do nothing`,
			optional(a.ApprovalID), optional(a.ReviewItemID), a.Type, provider, a.TargetID, a.Key)
		if err != nil {
			return err
		}
		// The row lock makes two workers with the same key take turns here.
		err = tx.QueryRow(ctx, `
			select execution_status, provider_response_reference, attempts,
			       coalesce(started_at > now() - make_interval(secs => $2), false)
			from action_executions where idempotency_key = $1 for update`,
			a.Key, claimLasts.Seconds()).Scan(&status, &earlier, &attempts, &claimed)
		if err != nil || status == "succeeded" || status == "running" && claimed {
			return err
		}
		_, err = tx.Exec(ctx, `
			update action_executions
			set execution_status = 'running', started_at = now(), attempts = attempts + 1, error = null
			where idempotency_key = $1`, a.Key)
		return err
	})
	switch {
	case err != nil:
		return "", false, fmt.Errorf("ledger: %w", err)
	case status == "succeeded":
		if earlier != nil {
			reference = *earlier
		}
		return reference, true, nil
	case status == "running" && claimed:
		return "", false, ErrInProgress
	}

	// What follows must be written down even if the job's time runs out meanwhile.
	record := func(reference string, failure error) error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		return db.WithFirm(ctx, pool, firmID, func(tx pgx.Tx) error {
			if failure != nil {
				// Only while the entry is still ours. A worker whose claim ran out may have been
				// overtaken by one that succeeded, and its late failure must not undo that: the
				// next attempt would do the action a second time.
				_, err := tx.Exec(ctx, `
					update action_executions set execution_status = 'failed', error = left($2, 300)
					where idempotency_key = $1 and execution_status = 'running' and attempts = $3`,
					a.Key, failure.Error(), attempts+1)
				return err
			}
			if _, err := tx.Exec(ctx, `
				update action_executions
				set execution_status = 'succeeded', provider_response_reference = $2, executed_at = now()
				where idempotency_key = $1`, a.Key, reference); err != nil {
				return err
			}
			return audit.Record(ctx, tx, audit.Event{
				ActorID: a.ActorID, ActorName: a.ActorName,
				Type: a.Type, ResourceType: provider, ResourceID: reference, Summary: a.Summary,
				Metadata: map[string]any{"target": a.TargetID, "attempts": attempts + 1},
			})
		})
	}

	if attempts > 0 && find != nil {
		reference, found, err := find(ctx)
		if err != nil {
			_ = record("", err)
			return "", false, err
		}
		if found {
			if err := record(reference, nil); err != nil {
				return "", false, fmt.Errorf("ledger: %w", err)
			}
			return reference, true, nil
		}
	}

	reference, err = do(ctx)
	if err != nil {
		_ = record("", err)
		return "", false, err
	}
	if err := record(reference, nil); err != nil {
		// The action happened and could not be written down. The next attempt asks find.
		return "", false, fmt.Errorf("ledger: the action was done but not recorded: %w", err)
	}
	return reference, false, nil
}

func optional(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}
