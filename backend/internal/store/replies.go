package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/rules"
)

// KnownMatter is one matter of our copy of Clio, as a candidate for an incoming email, with our
// own ids for it and its tasks.
type KnownMatter struct {
	ID      string            // our id
	TaskIDs map[string]string // Clio's id of a task to ours
	rules.MatchCandidate
}

// KnownMatters lists every matter we hold with its custom fields, related contacts and open
// tasks. Closed matters are included: leaving one out could make another look like the only
// fit. Task descriptions are not read, because staff keep internal notes there.
//
// ponytail: every matter is read for every email. Narrow it in SQL by sender and matter number
// if a firm has tens of thousands of matters.
func KnownMatters(ctx context.Context, tx pgx.Tx) ([]KnownMatter, error) {
	var out []KnownMatter
	at := map[string]int{}
	// known returns nil for a matter that was added after the first query below.
	known := func(id string) *KnownMatter {
		if i, ok := at[id]; ok {
			return &out[i]
		}
		return nil
	}
	each := func(query string, fields []any, fn func()) error {
		rows, err := tx.Query(ctx, query)
		if err != nil {
			return err
		}
		_, err = pgx.ForEachRow(rows, fields, func() error { fn(); return nil })
		return err
	}

	var id string
	var m core.Matter
	err := each("select id::text, provider_matter_id, display_reference, description, status from matters order by provider_matter_id",
		[]any{&id, &m.ProviderID, &m.DisplayNumber, &m.Description, &m.Status}, func() {
			at[id] = len(out)
			out = append(out, KnownMatter{ID: id, TaskIDs: map[string]string{}, MatchCandidate: rules.MatchCandidate{Matter: m}})
		})
	if err != nil {
		return nil, fmt.Errorf("store: reading matters: %w", err)
	}

	var f core.CustomField
	err = each("select matter_id::text, field_id, field_name, field_value from matter_custom_fields order by field_id",
		[]any{&id, &f.FieldID, &f.Name, &f.Value}, func() {
			if k := known(id); k != nil {
				k.Matter.CustomFields = append(k.Matter.CustomFields, f)
			}
		})
	if err != nil {
		return nil, fmt.Errorf("store: reading custom fields: %w", err)
	}

	var c core.Contact
	err = each("select matter_id::text, provider_contact_id, name, role, is_client, email, phone from matter_contacts order by provider_contact_id, role",
		[]any{&id, &c.ProviderID, &c.Name, &c.Role, &c.IsClient, &c.Email, &c.Phone}, func() {
			if k := known(id); k != nil {
				k.Contacts = append(k.Contacts, c)
			}
		})
	if err != nil {
		return nil, fmt.Errorf("store: reading contacts: %w", err)
	}

	var taskID string
	var t core.Task
	err = each(`select matter_id::text, id::text, provider_task_id, name from clio_tasks
		where matter_id is not null and due_status not in ('completed', 'inactive') order by provider_task_id`,
		[]any{&id, &taskID, &t.ProviderID, &t.Name}, func() {
			if k := known(id); k != nil {
				t.MatterProviderID = k.Matter.ProviderID
				k.Tasks = append(k.Tasks, t)
				k.TaskIDs[t.ProviderID] = taskID
			}
		})
	if err != nil {
		return nil, fmt.Errorf("store: reading tasks: %w", err)
	}
	return out, nil
}

// How a match in email_task_matches was settled (review_status).
const (
	MatchAccepted = "accepted" // by the rules
	MatchChosen   = "chosen"   // by a person
)

// EmailMatch is the matter an email belongs to, once that is settled. The ids are ours.
type EmailMatch struct {
	EmailMessageID string
	MatterID       string
	TaskID         string // empty when the email is not about one task
	Method         string
	Confidence     float64
	Evidence       []string
	Settled        string // MatchAccepted or MatchChosen
}

// SaveEmailMatch records the match of an email. A second one that was settled the same way for
// the same email changes nothing, and added is then false.
func SaveEmailMatch(ctx context.Context, tx pgx.Tx, m EmailMatch) (added bool, err error) {
	tag, err := tx.Exec(ctx, `
		insert into email_task_matches (firm_id, email_message_id, matter_id, clio_task_id, match_method, confidence, evidence, review_status)
		select current_firm(), $1, $2, $3, $4, $5, $6, $7
		where not exists (select from email_task_matches where email_message_id = $1 and review_status = $7)`,
		m.EmailMessageID, m.MatterID, optional(m.TaskID), m.Method, m.Confidence, append([]string{}, m.Evidence...), m.Settled)
	if err != nil {
		return false, fmt.Errorf("store: saving the match of an email: %w", err)
	}
	if tag.RowsAffected() == 0 || m.MatterID == "" {
		return false, nil
	}
	// The email's conversation is the matter's from now on (FR-17).
	link := ThreadLink{MatterID: m.MatterID, Method: rules.MatchMethod(m.Method), Confidence: m.Confidence}
	if m.Settled == MatchChosen {
		link.Method, link.ByPerson = rules.MatchChosen, true
	}
	if err := tx.QueryRow(ctx, "select integration_id::text, provider_thread_id from email_messages where id = $1", m.EmailMessageID).
		Scan(&link.IntegrationID, &link.ThreadID); err != nil {
		return false, fmt.Errorf("store: reading the conversation of an email: %w", err)
	}
	return true, LinkThread(ctx, tx, link)
}

// ChosenMatch returns the match a person chose for an email. found is false when nobody did.
func ChosenMatch(ctx context.Context, tx pgx.Tx, emailMessageID string) (m EmailMatch, found bool, err error) {
	m = EmailMatch{EmailMessageID: emailMessageID, Settled: MatchChosen}
	err = tx.QueryRow(ctx, `
		select matter_id::text, coalesce(clio_task_id::text, ''), match_method, confidence::float8, evidence
		from email_task_matches where email_message_id = $1 and review_status = $2`, emailMessageID, MatchChosen).
		Scan(&m.MatterID, &m.TaskID, &m.Method, &m.Confidence, &m.Evidence)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, false, nil
	}
	if err != nil {
		return m, false, fmt.Errorf("store: reading the match of an email: %w", err)
	}
	return m, true, nil
}

// ThreadMatter returns Clio's id of the matter that a conversation in a mailbox was last matched
// to, or "" when it never was. The last match counts: the rules never move a conversation to
// another matter by themselves, so a newer one that differs was chosen by a person.
func ThreadMatter(ctx context.Context, tx pgx.Tx, integrationID, threadID string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `
		select m.provider_matter_id
		from email_task_matches x
		join email_messages e on e.id = x.email_message_id
		join matters m on m.id = x.matter_id
		where e.integration_id = $1 and e.provider_thread_id = $2 and x.review_status in ($3, $4)
		order by x.created_at desc limit 1`, integrationID, threadID, MatchAccepted, MatchChosen).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: reading the matter of a conversation: %w", err)
	}
	return id, nil
}

// FollowUpMatter returns Clio's id of the matter that the firm follows up on in a conversation,
// or "". The follow-up monitor found the conversation by what the firm itself wrote in it. It
// counts only when those words name the matter's number or its client, and while every
// follow-up that uses the conversation is on the same matter.
//
// This says what the conversation is about, not who may be answered in it. Use it only for a
// sender whose address Clio holds for that matter: anyone who has one message of a
// conversation can write into it.
func FollowUpMatter(ctx context.Context, tx pgx.Tx, integrationID, threadID string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `
		select min(g.provider_matter_id)
		from follow_up_groups g
		where g.provider_thread_id = $2 and g.integration_id = $1
		having count(distinct g.provider_matter_id) = 1 and bool_or(g.thread_tied)`, integrationID, threadID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: reading the follow-up of a conversation: %w", err)
	}
	return id, nil
}
