package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
)

// What a firm's administrator asks the system to forget: one mailbox with everything that is
// kept about it (DELETE /v1/connections/{id}), or all the firm's work (POST
// /v1/settings/reset-data). Neither changes anything in Gmail or Clio. DECISIONS.md 5.7 and 8.6.

// forgotten counts what went with a mailbox, for the audit line.
type forgotten struct{ items, emails, conversations, followUps int }

// itsItems is an SQL condition on review_items: the items of mailbox $1. An item can name the
// mailbox, or only one of its emails.
const itsItems = `(integration_id = $1::uuid or email_message_id in (select id from email_messages where integration_id = $1::uuid))`

// forgetMailbox deletes what is kept about one mailbox and what the database would not delete
// with its row: the review items, the record of what was done in it, the AI's text about its
// conversations, and its lines in the stored daily reports. The rest hangs on the row and goes
// with it. id must be a mailbox of the caller's firm.
func forgetMailbox(ctx context.Context, tx pgx.Tx, id string) (n forgotten, err error) {
	if err = tx.QueryRow(ctx, `select (select count(*) from review_items where `+itsItems+`),
		(select count(*) from email_messages where integration_id = $1),
		(select count(*) from matter_threads where integration_id = $1),
		(select count(*) from follow_up_groups where integration_id = $1)`, id).
		Scan(&n.items, &n.emails, &n.conversations, &n.followUps); err != nil {
		return n, err
	}
	for _, statement := range []string{
		// The record of what was done in the mailbox. It has no column for the mailbox: a row is
		// the mailbox's when it names it, one of its review items, or one of Gmail's ids that we
		// know from this mailbox and from no other. Gmail's ids are unique within one mailbox
		// only, and another mailbox's record must stay, because it is what keeps an action from
		// being done twice.
		`with ids (mailbox, gmail_id) as (
			select integration_id, provider_thread_id from matter_threads
			union all select integration_id, provider_thread_id from email_messages
			union all select integration_id, provider_message_id from email_messages
			union all select integration_id, provider_thread_id from follow_up_groups
			union all select integration_id, draft_id from follow_up_groups
			union all select integration_id, provider_thread_id from reminder_events
			union all select integration_id, provider_message_id from reminder_events
			union all select integration_id, provider_thread_id from off_topic_replies
			union all select integration_id, provider_message_id from off_topic_replies
			union all select new_mailbox_id, new_draft_id from matter_conversations
			union all select new_mailbox_id, new_thread_id from matter_conversations)
		delete from action_executions a
		where a.review_item_id in (select id from review_items where ` + itsItems + `)
		   or a.approval_id in (select id from approvals where review_item_id in (select id from review_items where ` + itsItems + `))
		   or a.target_record_id = $1::uuid::text or a.target_record_id like $1::uuid::text || '/%'
		   or (exists (select from ids where mailbox = $1::uuid and gmail_id in (a.target_record_id, a.provider_response_reference))
		       and not exists (select from ids where mailbox is distinct from $1::uuid and gmail_id in (a.target_record_id, a.provider_response_reference)))`,
		`delete from ai_calls where review_item_id in (select id from review_items where ` + itsItems + `)`,
		// The AI's summary of its conversations is as private as the emails.
		`update matter_conversations set context_state = 'none', context_text = '', context_open = '[]', context_model = '',
			context_problem = '', context_threads = '{}', updated_at = now()
		where context_threads && array(select id::text from matter_threads where integration_id = $1)`,
		// The files that wait for a draft go with the request (migration 0870).
		`update matter_conversations set new_mailbox_id = null, new_subject = '', new_text = '', new_to = '[]', new_cc = '[]',
			new_threads = '{}', new_draft_id = null, new_thread_id = null, new_problem = '', new_requested_by = null,
			new_requested_at = null, updated_at = now(),
			status = case when status in ('consolidation_requested', 'consolidation_completed') then 'open' else status end
		where new_mailbox_id = $1 or new_threads && array(select id::text from matter_threads where integration_id = $1)`,
		`delete from review_items where ` + itsItems,
	} {
		if _, err = tx.Exec(ctx, statement, id); err != nil {
			return n, err
		}
	}
	if err = forgetInReports(ctx, tx, id); err != nil {
		return n, err
	}
	// Its emails, conversations, follow-ups, reminder history, labels and staff limits hang on the row.
	_, err = tx.Exec(ctx, "delete from integrations where id = $1", id)
	return n, err
}

// forgetInReports takes the mailbox's lines out of the stored report of every day, and out of
// the part of it that the day's check wrote: the lines name matters and people.
func forgetInReports(ctx context.Context, tx pgx.Tx, mailboxID string) error {
	type day struct {
		ID                string
		Report, Collected []byte
	}
	rows, err := tx.Query(ctx, "select id::text, report, collected from daily_runs for update")
	if err != nil {
		return err
	}
	days, err := pgx.CollectRows(rows, pgx.RowToStructByPos[day])
	if err != nil {
		return err
	}
	strip := func(stored []byte) ([]byte, error) {
		var report core.DailyReport
		if stored == nil || json.Unmarshal(stored, &report) != nil || report.Date.IsZero() {
			return stored, nil // not a report yet: the day's first check has not ended
		}
		report.WithoutMailbox(mailboxID)
		return json.Marshal(report)
	}
	for _, d := range days {
		report, err := strip(d.Report)
		if err != nil {
			return err
		}
		collected, err := strip(d.Collected)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "update daily_runs set report = $2, collected = $3 where id = $1", d.ID, report, collected); err != nil {
			return err
		}
	}
	return nil
}

// resetClears lists the tables that a reset empties, in an order the references allow. The audit
// log is the last of them and goes through clear_audit_events (migration 0800), because the
// program's role may not delete from it.
var resetClears = []string{
	"action_executions", "ai_calls", "approvals", "review_items", "email_task_matches", "email_messages",
	"reminder_events", "off_topic_replies", "follow_up_groups", "daily_runs", "new_thread_files", "matter_conversations", "matter_threads", "email_threads",
	"task_reminders", "clio_tasks", "matter_contacts", "matter_custom_fields", "matters", "audit_events",
}

// resetKeeps lists the tables that a reset leaves alone: who may sign in, what the firm set, and
// its connections. ai_leases are the turns of jobs that are running now and end with them.
// Every table with firm data is in one of the two lists: TestAResetNamesEveryFirmTable fails
// for a new table until someone has decided.
var resetKeeps = []string{
	"users", "sessions", "user_mailboxes", "integrations", "gmail_labels", "instruction_versions", "ai_evaluations", "ai_leases",
	"bank_files",       // staff typed them in, and nothing could bring them back
	"watched_contacts", // the priority, VIP and lead lists are the firm's own settings
}

// resetJobs are the kinds of job that name a row a reset deletes. The others (the checks of
// the mailboxes, the alerts, an evaluation) go on.
var resetJobs = []string{
	"followup_collect", "followup_group", "email_reply", "carry_out_approval", "conversation_context",
	"conversation_new_thread", "alert_webhook",
}

// resetData deletes the firm's work: what the system read, worked out and did, and the audit
// log. Users, settings, connections, the contact lists and the bank closing files stay. Sending is
// switched off for every mailbox, because
// the system no longer knows which reminders it already wrote and will write them again: as
// drafts they cannot reach anyone a second time.
func (s *Server) resetData(r *http.Request) error {
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		var items, emails, tasks, matters, records int64
		for _, table := range resetClears {
			if table == "audit_events" {
				if err := tx.QueryRow(ctx, "select clear_audit_events()").Scan(&records); err != nil {
					return err
				}
				continue
			}
			gone, err := tx.Exec(ctx, "delete from "+pgx.Identifier{table}.Sanitize())
			if err != nil {
				return err
			}
			switch table {
			case "review_items":
				items = gone.RowsAffected()
			case "email_messages":
				emails = gone.RowsAffected()
			case "clio_tasks":
				tasks = gone.RowsAffected()
			case "matters":
				matters = gone.RowsAffected()
			}
		}
		off, err := tx.Exec(ctx, "update integrations set send_reminders = false, send_answers = false, updated_at = now() where send_reminders or send_answers")
		if err != nil {
			return err
		}
		// River's tables have no row-level security: the firm_id condition is the separation. A job
		// that is running now is left: it finds its row gone and ends.
		if _, err := tx.Exec(ctx, "delete from "+riverJobs+" where args->>'firm_id' = $1 and kind = any($2) and state <> 'running'",
			user.FirmID, resetJobs); err != nil {
			return err
		}
		summary := fmt.Sprintf("The firm's data was reset: %s, %s, %s, %s and %s were deleted, with the reports, follow-ups and conversations. Users, settings, connections, the contact lists and the bank closing files were kept.",
			plural(int(items), "review item"), plural(int(emails), "email"), plural(int(tasks), "Clio task"),
			plural(int(matters), "matter"), plural(int(records), "audit record"))
		if off.RowsAffected() > 0 {
			summary += " Automatic sending was switched off for every mailbox."
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "data.reset",
			ResourceType: "firm", ResourceID: user.FirmID, Summary: summary})
	})
}
