package api

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/testkit"
)

// rowsOf counts a firm's rows in every table with firm data, as "table=n" lines.
func (s *site) rowsOf(t *testing.T, firmID string) string {
	t.Helper()
	var out []string
	for _, table := range s.firmTables(t) {
		out = append(out, table+"="+s.one(t, "select count(*)::text from "+pgx.Identifier{table}.Sanitize()+" where firm_id = $1", firmID))
	}
	return strings.Join(out, " ")
}

func (s *site) firmTables(t *testing.T) []string {
	t.Helper()
	rows, err := s.DB.Owner.Query(context.Background(), `select c.table_name::text from information_schema.columns c
		join information_schema.tables t using (table_schema, table_name)
		where c.table_schema = 'public' and c.column_name = 'firm_id' and t.table_type = 'BASE TABLE' order by 1`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return tables
}

// workOfEveryKind adds to what fill made, so that the firm has a row in every table that holds
// its work, all of it about the mailbox with this id. It returns our id of an email of the mailbox.
func (s *site) workOfEveryKind(t *testing.T, firmID, mailboxID string) {
	t.Helper()
	for _, statement := range []string{
		`insert into matters (firm_id, provider_matter_id) values ($1, 'm-' || $2::text) on conflict do nothing`,
		`insert into matter_custom_fields (firm_id, matter_id, field_id, field_name) select $1, id, '1', 'DEAD' from matters where firm_id = $1 limit 1`,
		`insert into matter_contacts (firm_id, matter_id, provider_contact_id) select $1, id, '1' from matters where firm_id = $1 limit 1`,
		`insert into clio_tasks (firm_id, provider_task_id, name, due_status) values ($1, 't-' || $2::text, 'Follow up', 'overdue') on conflict do nothing`,
		`insert into task_reminders (firm_id, provider_task_id, remind_on, set_by) select $1, 't-' || $2::text, '2027-01-05', id from users where firm_id = $1 limit 1`,
		`insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, received_at) values ($1, $2, 'gmail-message', 'gmail-thread', now())`,
		`insert into email_task_matches (firm_id, email_message_id, match_method, confidence) select $1, id, 'thread', 0.9 from email_messages where integration_id = $2`,
		`insert into daily_runs (firm_id, run_date) values ($1, '2026-12-22') on conflict do nothing`,
		`insert into follow_up_groups (firm_id, daily_run_id, position, provider_matter_id, person, provider_task_ids, integration_id, provider_thread_id, draft_id)
			select $1, id, 1, '9101', '{}', '{9201}', $2, 'gmail-thread', 'gmail-draft' from daily_runs where firm_id = $1 limit 1`,
		`insert into off_topic_replies (firm_id, integration_id, provider_thread_id, provider_message_id) values ($1, $2, 'gmail-thread', 'gmail-message')`,
		`insert into reminder_events (firm_id, integration_id, provider_thread_id, event_type, event_date) values ($1, $2, 'gmail-thread', 'reminder_sent', '2026-12-22')`,
		`insert into matter_threads (firm_id, integration_id, provider_thread_id, matter_id, link_method, link_confidence)
			select $1, $2, 'gmail-thread', id, 'chosen', 1 from matters where firm_id = $1 limit 1`,
		`insert into matter_conversations (firm_id, matter_id) select $1, id from matters where firm_id = $1 limit 1 on conflict do nothing`,
		`insert into new_thread_files (firm_id, matter_id, position, name, content_type, size_bytes, content_encrypted)
			select $1, matter_id, 1, 'survey.pdf', 'application/pdf', 1, 'x' from matter_conversations where firm_id = $1 limit 1`,
		// An item that names only an email of the mailbox, with an approval and an AI call.
		`insert into review_items (firm_id, kind, title, reason, email_message_id) select $1, 'manual', 'An email', 'Unclear', id from email_messages where integration_id = $2`,
		`insert into approvals (firm_id, review_item_id, reviewer_id, decision)
			select $1, r.id, (select id from users where firm_id = $1 limit 1), 'approve' from review_items r where r.firm_id = $1 and r.email_message_id is not null`,
		`insert into ai_calls (firm_id, purpose, provider, model, outcome, review_item_id)
			select $1, 'follow_up', 'local', 'm', 'ok', id from review_items where firm_id = $1 and email_message_id is not null`,
		// What was done in the mailbox: a draft in its conversation, a draft that began a
		// conversation, a label, and an action that an approval of its item caused.
		`insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key, sent_to)
			values ($1, 'gmail.create_draft', 'gmail', 'gmail-thread', 'k1-' || $2::text, '{dana@pike-law.example}'),
			       ($1, 'gmail.create_draft', 'gmail', $2::text, 'k2-' || $2::text, '{}'),
			       ($1, 'gmail.create_label', 'gmail', $2::text || '/Email Replies', 'k3-' || $2::text, '{}')`,
		`insert into action_executions (firm_id, action_type, target_provider, idempotency_key, approval_id)
			select $1, 'clio.create_task', 'clio', 'k4-' || $2::text, id from approvals where firm_id = $1`,
		`insert into audit_events (firm_id, actor_type, event_type, summary) values ($1, 'system', 'review.queued', 'A title that names a matter')`,
	} {
		if strings.Contains(statement, "$2") {
			s.exec(t, statement, firmID, mailboxID)
		} else {
			s.exec(t, statement, firmID)
		}
	}
}

// PRD 1.7: an administrator deletes a mailbox that is not connected, and its data goes with it.
func TestDeletingAMailboxDeletesItsData(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	gone := s.MailboxID
	s.workOfEveryKind(t, s.FirmID, gone)
	// Another mailbox of the firm, whose conversation happens to have the same id at Gmail.
	stays := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference)
		values ($1, 'gmail', 'Second', 'connected', 'second@firm.example') returning id::text`, s.FirmID)
	for _, statement := range []string{
		`insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, received_at) values ($1, $2, 'other-message', 'shared-thread', now())`,
		`insert into review_items (firm_id, kind, title, reason, integration_id) values ($1, 'manual', 'Theirs', 'Unclear', $2)`,
		`insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key)
			values ($1, 'gmail.create_draft', 'gmail', 'shared-thread', 'other-1'), ($1, 'gmail.create_label', 'gmail', $2::text || '/Email Replies', 'other-2')`,
	} {
		s.exec(t, statement, s.FirmID, stays)
	}
	// The same id in the mailbox that goes: its record of that draft cannot be told from the other's.
	s.exec(t, `insert into matter_threads (firm_id, integration_id, provider_thread_id, matter_id, link_method, link_confidence)
		select $1, $2, 'shared-thread', id, 'chosen', 1 from matters where firm_id = $1 limit 1`, s.FirmID, gone)
	// A context and a new conversation that were made from the mailbox's conversations, and the day's report with its lines.
	s.exec(t, `update matter_conversations set context_state = 'ready', context_text = 'What its emails say.', status = 'consolidation_requested',
		context_threads = array(select id::text from matter_threads where integration_id = $1 limit 1), new_mailbox_id = $1, new_subject = 'One conversation',
		new_to = '["dana@pike-law.example"]', new_threads = array(select id::text from matter_threads where integration_id = $1 limit 1)`, gone)
	s.exec(t, `update daily_runs set collected = report, report = replace(report::text, '"mailboxId": ""', '"mailboxId": "x"')::jsonb where run_date = '2026-12-23'`)
	s.exec(t, `update daily_runs set report = jsonb_set(report, '{exceptions}', report->'exceptions' || jsonb_build_object('id', 'exc-9', 'kind', 'no_thread',
		'matter', 'PRIVATE-MATTER', 'task', 't', 'detail', 'd', 'mailboxId', $1::text)) where run_date = '2026-12-23'`, gone)
	otherFirm := s.rowsOf(t, s.otherID)

	path := "/v1/connections/"
	s.want(t, 409, `"connected"`, testkit.AdminEmail, "DELETE", path+gone, nil)
	s.exec(t, "update integrations set status = 'not_connected', credentials_encrypted = null where id = $1", gone)
	// The default mailbox stays while another one is connected, which can take its place.
	s.want(t, 409, `"is_default"`, testkit.AdminEmail, "DELETE", path+gone, nil)
	s.want(t, 403, "", testkit.StaffEmail, "DELETE", path+gone, nil)
	s.want(t, 404, "", otherAdmin, "DELETE", path+gone, nil)
	if list := s.want(t, 200, "", testkit.AdminEmail, "GET", "/v1/connections", nil); strings.Count(list, `"canRemove":true`) != 0 {
		t.Errorf("a mailbox is offered for deleting: %s", list)
	}
	s.exec(t, "update integrations set is_default = (id = $1) where firm_id = $2 and provider = 'gmail'", stays, s.FirmID)
	if list := s.want(t, 200, "", testkit.AdminEmail, "GET", "/v1/connections", nil); strings.Count(list, `"canRemove":true`) != 1 {
		t.Errorf("the disconnected mailbox is not offered for deleting: %s", list)
	}
	s.want(t, 204, "", testkit.AdminEmail, "DELETE", path+gone, nil)

	// No row of the database names the mailbox, in a column or inside a stored report.
	for _, c := range []struct{ what, query string }{
		{"rows with its id in a column", `select (select count(*) from integrations where id = $1) + (select count(*) from email_messages where integration_id = $1)
			+ (select count(*) from matter_threads where integration_id = $1) + (select count(*) from follow_up_groups where integration_id = $1)
			+ (select count(*) from reminder_events where integration_id = $1) + (select count(*) from off_topic_replies where integration_id = $1)
			+ (select count(*) from gmail_labels where integration_id = $1) + (select count(*) from user_mailboxes where integration_id = $1)
			+ (select count(*) from review_items where integration_id = $1) + (select count(*) from matter_conversations where new_mailbox_id = $1)`},
		{"stored reports with its lines", `select count(*) from daily_runs where report::text like '%' || $1::text || '%' or collected::text like '%' || $1::text || '%'
			or report::text like '%PRIVATE-MATTER%'`},
		{"records of what was done in it", `select count(*) from action_executions where idempotency_key like 'k_-' || $1::text`},
		{"review items about its emails", `select count(*) from review_items where title = 'An email' and $1::text <> ''`},
		{"AI call records of its items", `select count(*) from ai_calls where review_item_id is not null and $1::text <> ''`},
		{"approvals of its items", `select count(*) from approvals where $1::text <> ''`},
		{"the AI's text about its conversations", `select count(*) from matter_conversations where (context_state <> 'none' or context_text <> '' or new_subject <> ''
			or new_to <> '[]' or status <> 'open') and $1::text <> ''`},
		{"files that waited for its new conversation", "select count(*) from new_thread_files where firm_id = '" + s.FirmID + "' and $1::text <> ''"},
	} {
		if n := s.one(t, "select ("+c.query+")::text", gone); n != "0" {
			t.Errorf("%s: %s", c.what, n)
		}
	}
	// What is not the mailbox's stays: the other mailbox with its record, also of the conversation
	// whose id both knew, the items about a Clio task only, the day's other lines, and the other firm.
	if got := s.one(t, `select concat_ws(' ', (select count(*) from integrations where id = $1), (select count(*) from email_messages where integration_id = $1),
		(select count(*) from review_items where integration_id = $1), (select count(*) from action_executions where idempotency_key like 'other-%'),
		(select count(*) from review_items where integration_id is null), (select count(*) from daily_runs where report::text like '%"mailboxId": "x"%'))`, stays); got != "1 1 1 2 2 1" {
		t.Errorf("what stays: %s", got)
	}
	if after := s.rowsOf(t, s.otherID); after != otherFirm {
		t.Errorf("the other firm:\n%s\n%s", otherFirm, after)
	}
	if line := s.one(t, "select summary from audit_events where event_type = 'mailbox.removed'"); !strings.Contains(line, "was deleted with what was kept about it: 3 review items, 1 email, 4 conversations and 1 follow-up.") {
		t.Errorf("the audit line: %s", line)
	}
	// The day's report is still one the screen can read.
	s.want(t, 200, `"exceptions":`, testkit.AdminEmail, "GET", "/v1/daily-report?date=2026-12-23", nil)

	// The last mailbox can go too, also as the default: nothing could take its place.
	s.exec(t, "update integrations set status = 'not_connected' where id = $1", stays)
	s.want(t, 204, "", testkit.AdminEmail, "DELETE", path+stays, nil)
	if n := s.one(t, "select count(*)::text from integrations where provider = 'gmail' and firm_id = $1", s.FirmID); n != "0" {
		t.Errorf("%s mailboxes are left", n)
	}
}

// Every table with firm data is named by the reset, as cleared or as kept. A new table fails
// here until someone has decided which it is.
func TestAResetNamesEveryFirmTable(t *testing.T) {
	s := newSite(t)
	named := slices.Sorted(slices.Values(slices.Concat(resetClears, resetKeeps)))
	if tables := s.firmTables(t); !slices.Equal(named, tables) {
		t.Errorf("the reset names\n%v\nthe database has\n%v", named, tables)
	}
}

// PRD 1.7: an administrator resets the firm's data. The work goes, the audit log with it;
// users, settings and connections stay, and nothing can be sent as a consequence.
func TestAResetDeletesTheFirmsWorkAndKeepsItsSettings(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.workOfEveryKind(t, s.FirmID, s.MailboxID)
	theirs := s.one(t, "insert into integrations (firm_id, provider, name, send_reminders) values ($1, 'gmail', 'Theirs', true) returning id::text", s.otherID)
	s.workOfEveryKind(t, s.otherID, theirs)
	s.exec(t, "update integrations set send_reminders = true, send_answers = true where id = $1", s.MailboxID)
	for _, firm := range []string{s.FirmID, s.otherID} {
		for _, kind := range []string{"followup_group", "email_reply", "ai_evaluation", "gmail_check"} {
			s.exec(t, `insert into river.river_job (state, kind, args, max_attempts, queue) values ('available', $1, jsonb_build_object('firm_id', $2::text), 5, 'default')`, kind, firm)
		}
	}
	s.exec(t, `insert into river.river_job (state, kind, args, max_attempts, queue, attempted_at) values ('running', 'followup_group', jsonb_build_object('firm_id', $1::text), 5, 'default', now())`, s.FirmID)
	for _, table := range resetClears {
		if n := s.one(t, "select count(*)::text from "+pgx.Identifier{table}.Sanitize()+" where firm_id = $1", s.FirmID); n == "0" {
			t.Fatalf("the test has no row in %s, so it would not see that the reset leaves one", table)
		}
	}
	kept := func() string {
		return s.one(t, `select concat_ws(' ', (select md5(string_agg(u::text, '' order by id)) from users u where firm_id = $1),
			(select md5(string_agg(x::text, '' order by id)) from sessions x where firm_id = $1), (select md5(f::text) from firms f where id = $1),
			(select md5(string_agg(x::text, '' order by version)) from instruction_versions x where firm_id = $1),
			(select md5(string_agg(x::text, '' order by id)) from ai_evaluations x where firm_id = $1),
			(select md5(string_agg(x::text, '' order by label_name)) from gmail_labels x where firm_id = $1),
			(select md5(string_agg(concat(id, name, status, account_reference, is_default, handles_fields::text, sync_position, credentials_encrypted::text), '' order by id)) from integrations where firm_id = $1))`, s.FirmID)
	}
	before, otherFirm := kept(), s.rowsOf(t, s.otherID)

	const path = "/v1/settings/reset-data"
	s.want(t, 403, `"administrators_only"`, testkit.StaffEmail, "POST", path, nil)
	if n := s.one(t, "select count(*)::text from review_items where firm_id = $1", s.FirmID); n == "0" {
		t.Fatal("a staff member reset the data")
	}
	s.want(t, 204, "", testkit.AdminEmail, "POST", path, nil)

	for _, table := range resetClears {
		want := "0"
		if table == "audit_events" {
			want = "1" // the line about the reset itself
		}
		if n := s.one(t, "select count(*)::text from "+pgx.Identifier{table}.Sanitize()+" where firm_id = $1", s.FirmID); n != want {
			t.Errorf("%s holds %s rows of the firm after the reset", table, n)
		}
	}
	if after := kept(); after != before {
		t.Errorf("users, settings or connections changed:\n%s\n%s", before, after)
	}
	if after := s.rowsOf(t, s.otherID); after != otherFirm {
		t.Errorf("the other firm:\n%s\n%s", otherFirm, after)
	}
	if got := s.one(t, `select concat_ws(' ', (select count(*) from integrations where firm_id = $1 and (send_reminders or send_answers)),
		(select count(*) from integrations where firm_id = $2 and send_reminders))`, s.FirmID, s.otherID); got != "0 1" {
		t.Errorf("mailboxes that send, ours and theirs: %s", got)
	}
	// The jobs about what is gone are gone. A job that is running is left to end by itself, and
	// the checks of the mailboxes and an evaluation go on. The other firm's jobs are not touched.
	if got := s.one(t, `select string_agg(kind || ':' || state, ' ' order by kind, state) from river.river_job where args->>'firm_id' = $1`, s.FirmID); got != "ai_evaluation:available followup_group:running gmail_check:available" {
		t.Errorf("the firm's jobs: %s", got)
	}
	if n := s.one(t, `select count(*)::text from river.river_job where args->>'firm_id' = $1`, s.otherID); n != "4" {
		t.Errorf("the other firm has %s jobs", n)
	}
	line := s.one(t, "select event_type || ' ' || actor_name || ': ' || summary from audit_events where firm_id = $1", s.FirmID)
	for _, part := range []string{"data.reset ", "5 review items", "1 email,", "audit record", "Users, settings, connections, the contact lists and the bank closing files were kept.", "Automatic sending was switched off for every mailbox."} {
		if !strings.Contains(line, part) {
			t.Errorf("the audit line lacks %q: %s", part, line)
		}
	}
	// The screens work on the empty firm, and a second reset finds nothing and says so.
	if list := s.want(t, 200, "", testkit.AdminEmail, "GET", "/v1/review-items", nil); strings.TrimSpace(list) != "[]" {
		t.Errorf("the review queue after the reset: %s", list)
	}
	s.want(t, 404, `"no_report"`, testkit.AdminEmail, "GET", "/v1/daily-report", nil)
	s.want(t, 200, "data.reset", testkit.AdminEmail, "GET", "/v1/audit-events", nil)
	s.want(t, 204, "", testkit.AdminEmail, "POST", path, nil)
	if line := s.one(t, "select summary from audit_events where firm_id = $1", s.FirmID); !strings.Contains(line, "0 review items") || strings.Contains(line, "switched off") {
		t.Errorf("the second reset: %s", line)
	}
}
