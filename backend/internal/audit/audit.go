// Package audit writes the record of every decision and action (PRD FR-11 and section 10).
//
// The audit log is append-only: the application role can insert and read rows, never change
// or delete them.
package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Event is one line of the audit log.
//
// Summary is the sentence the audit log screen shows. Summary and Metadata must not contain
// email text, tokens, keys, or anything else sensitive: write ids and short facts.
type Event struct {
	// ActorID and ActorName are the user who acted. Leave both empty for the system.
	ActorID   string
	ActorName string
	// Type is a dotted name such as "approval.approved" or "gmail.draft_created".
	Type         string
	ResourceType string
	ResourceID   string
	Summary      string
	Metadata     map[string]any
}

// Record adds the event to the audit log of the firm the transaction belongs to. Call it in
// the same transaction as the change it describes, so neither exists without the other.
func Record(ctx context.Context, tx pgx.Tx, e Event) error {
	if e.Type == "" {
		return fmt.Errorf("audit: an event needs a type")
	}
	metadata := []byte("{}")
	if len(e.Metadata) > 0 {
		var err error
		if metadata, err = json.Marshal(e.Metadata); err != nil {
			return fmt.Errorf("audit: %w", err)
		}
	}
	actorType, actorName := "user", e.ActorName
	var actorID *string
	if e.ActorID == "" {
		actorType, actorName = "system", "System"
	} else {
		actorID = &e.ActorID
	}
	_, err := tx.Exec(ctx, `
		insert into audit_events
			(firm_id, actor_type, actor_id, actor_name, event_type, resource_type, resource_id, summary, metadata_redacted)
		values (current_firm(), $1, $2, $3, $4, $5, $6, $7, $8)`,
		actorType, actorID, actorName, e.Type, e.ResourceType, e.ResourceID, e.Summary, metadata)
	if err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	return nil
}
