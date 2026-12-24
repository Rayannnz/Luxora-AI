// Package store reads and writes the rows that more than one feature shares: our copy of a
// firm's Clio tasks and matters, and the queue of items that wait for a person.
//
// Every function takes the transaction of db.WithFirm, so it can only touch one firm's rows.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
)

// SaveMatter records what Clio says about a matter now and returns our id for it. The custom
// fields we hold for the matter are replaced by m.CustomFields.
func SaveMatter(ctx context.Context, tx pgx.Tx, m core.Matter) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `
		insert into matters (firm_id, provider_matter_id, display_reference, description, status, etag, provider_updated_at)
		values (current_firm(), $1, $2, $3, $4, $5, $6)
		on conflict (firm_id, provider_matter_id) do update set
			display_reference = excluded.display_reference, description = excluded.description,
			status = excluded.status, etag = excluded.etag,
			provider_updated_at = excluded.provider_updated_at, last_synced_at = now()
		returning id::text`,
		m.ProviderID, m.DisplayNumber, m.Description, m.Status, m.ETag, optionalTime(m.UpdatedAt)).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("store: saving matter: %w", err)
	}
	kept := make([]string, 0, len(m.CustomFields))
	for _, f := range m.CustomFields {
		fieldID := f.FieldID
		if fieldID == "" {
			fieldID = "name:" + strings.ToLower(strings.TrimSpace(f.Name))
		}
		kept = append(kept, fieldID)
		if _, err := tx.Exec(ctx, `
			insert into matter_custom_fields (firm_id, matter_id, field_id, field_name, field_value)
			values (current_firm(), $1, $2, $3, $4)
			on conflict (matter_id, field_id) do update set
				field_name = excluded.field_name, field_value = excluded.field_value, last_synced_at = now()`,
			id, fieldID, f.Name, f.Value); err != nil {
			return "", fmt.Errorf("store: saving a custom field: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, "delete from matter_custom_fields where matter_id = $1 and field_id <> all($2)", id, kept); err != nil {
		return "", fmt.Errorf("store: %w", err)
	}
	return id, nil
}

// SaveContacts replaces the related contacts we hold for a matter. matterID is our id.
func SaveContacts(ctx context.Context, tx pgx.Tx, matterID string, contacts []core.Contact) error {
	if _, err := tx.Exec(ctx, "delete from matter_contacts where matter_id = $1", matterID); err != nil {
		return fmt.Errorf("store: %w", err)
	}
	for _, c := range contacts {
		if _, err := tx.Exec(ctx, `
			insert into matter_contacts (firm_id, matter_id, provider_contact_id, name, role, is_client, email, phone)
			values (current_firm(), $1, $2, $3, $4, $5, $6, $7)
			on conflict (matter_id, provider_contact_id, role) do nothing`,
			matterID, c.ProviderID, c.Name, c.Role, c.IsClient, c.Email, c.Phone); err != nil {
			return fmt.Errorf("store: saving a contact: %w", err)
		}
	}
	return nil
}

// SaveTask records what Clio says about a task now, with the due status the rules gave it,
// and returns our id for it. Save the task's matter first, or the task is saved without one.
func SaveTask(ctx context.Context, tx pgx.Tx, t core.Task, status core.DueStatus) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `
		insert into clio_tasks (firm_id, provider_task_id, matter_id, name, description, due_date, complete,
			provider_status, priority, assignee_reference, assignee_name, due_status, etag, provider_updated_at)
		values (current_firm(), $1, (select id from matters where provider_matter_id = nullif($2, '')),
			$3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		on conflict (firm_id, provider_task_id) do update set
			matter_id = excluded.matter_id, name = excluded.name, description = excluded.description,
			due_date = excluded.due_date, complete = excluded.complete, provider_status = excluded.provider_status,
			priority = excluded.priority, assignee_reference = excluded.assignee_reference,
			assignee_name = excluded.assignee_name, due_status = excluded.due_status, etag = excluded.etag,
			provider_updated_at = excluded.provider_updated_at, last_synced_at = now()
		returning id::text`,
		t.ProviderID, t.MatterProviderID, t.Name, t.Description, t.DueDate, t.Complete,
		t.ProviderStatus, t.Priority, t.AssigneeID, t.AssigneeName, string(status), t.ETag, optionalTime(t.UpdatedAt)).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("store: saving task: %w", err)
	}
	return id, nil
}

// FirmAddresses lists the email addresses that are the firm's own: its connected mailboxes
// and its users, in lower case. The rules package needs it to tell the firm's messages from
// everyone else's. An address missing here is treated as an outsider's.
func FirmAddresses(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `
		select lower(account_reference) from integrations where provider = 'gmail' and account_reference <> ''
		union
		select lower(email) from users
		order by 1`)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	addresses, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	return addresses, nil
}

// ReviewItem is something that waits for a person.
type ReviewItem struct {
	// Kind is "clio_change" (a change to Clio to approve), "draft_check" (a draft to look
	// at), "unclear_match" (an email that may belong to several matters) or "manual"
	// (something the system could not handle).
	Kind string
	// Title is one line saying what the person is asked to look at. Reason says why it is
	// waiting. Both are written by our code: neither holds email text.
	Title  string
	Reason string
	// DedupeKey names the subject of the item. While an item with the same key is still
	// waiting, AddReviewItem adds nothing: the follow-up monitor then does not queue the same
	// problem at every look. Empty means always add.
	DedupeKey string

	// Our ids of what the item is about, when known.
	MatterID       string
	TaskID         string
	EmailMessageID string
	IntegrationID  string // the mailbox

	ProviderThreadID string
	Person           string
	DueStatus        core.DueStatus
	GmailLabel       core.GmailLabel
	// Confidence is the AI's, from 0 to 1. Nil when no AI was involved.
	Confidence *float64
	// InstructionVersion and Model say which instructions and which model produced the
	// item. Zero and empty when no AI was involved.
	InstructionVersion int
	Model              string
	Payload            core.ReviewPayload
}

// AddReviewItem queues an item for a person and records that in the audit log. It returns
// the id people see, such as "R-1042". added is false when an item with the same DedupeKey
// was already waiting: its id is returned and nothing changes.
func AddReviewItem(ctx context.Context, tx pgx.Tx, item ReviewItem) (id string, added bool, err error) {
	if item.Kind == "" || item.Title == "" || item.Reason == "" {
		return "", false, errors.New("store: a review item needs a kind, a title and a reason")
	}
	payload, err := json.Marshal(item.Payload)
	if err != nil {
		return "", false, fmt.Errorf("store: %w", err)
	}
	var version *int
	if item.InstructionVersion > 0 {
		version = &item.InstructionVersion
	}
	var number int64
	err = tx.QueryRow(ctx, `
		insert into review_items (firm_id, kind, title, reason, dedupe_key, matter_id, clio_task_id, email_message_id,
			integration_id, provider_thread_id, person, due_status, gmail_label, confidence, instruction_version,
			model_identifier, payload)
		values (current_firm(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		on conflict (firm_id, dedupe_key) where status = 'pending' and dedupe_key is not null do nothing
		returning number`,
		item.Kind, item.Title, item.Reason, optional(item.DedupeKey), optional(item.MatterID), optional(item.TaskID),
		optional(item.EmailMessageID), optional(item.IntegrationID), optional(item.ProviderThreadID), optional(item.Person),
		optional(string(item.DueStatus)), optional(string(item.GmailLabel)), item.Confidence, version,
		optional(item.Model), payload).Scan(&number)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, "select number from review_items where dedupe_key = $1 and status = 'pending'",
			item.DedupeKey).Scan(&number)
		if err != nil {
			return "", false, fmt.Errorf("store: %w", err)
		}
		return fmt.Sprintf("R-%d", number), false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: queueing a review item: %w", err)
	}
	id = fmt.Sprintf("R-%d", number)
	err = audit.Record(ctx, tx, audit.Event{
		Type: "review.queued", ResourceType: "review_item", ResourceID: id, Summary: item.Title,
		Metadata: map[string]any{"kind": item.Kind},
	})
	return id, true, err
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
