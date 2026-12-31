package db_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
)

// oneOfEach puts one row in every table that holds firm data, in the order the references need.
// Each statement gets the firm's id as $1. Every other firm table's row is found by the firm.
var oneOfEach = []struct{ table, insert string }{
	{"users", `insert into users (firm_id, email, role) values ($1::uuid, 'person@' || $1::uuid::text || '.example', 'staff')`},
	{"sessions", `insert into sessions (firm_id, user_id, token_hash, expires_at) select $1::uuid, id, $1::uuid::text::bytea, now() + interval '1 hour' from users where firm_id = $1::uuid`},
	{"integrations", `insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Closings')`},
	{"gmail_labels", `insert into gmail_labels (firm_id, integration_id, label_name) select $1, id, 'Email Replies' from integrations where firm_id = $1`},
	{"matters", `insert into matters (firm_id, provider_matter_id) values ($1, '9101')`},
	{"matter_custom_fields", `insert into matter_custom_fields (firm_id, matter_id, field_id, field_name) select $1, id, '1', 'DEAD' from matters where firm_id = $1`},
	{"matter_contacts", `insert into matter_contacts (firm_id, matter_id, provider_contact_id) select $1, id, '1' from matters where firm_id = $1`},
	{"clio_tasks", `insert into clio_tasks (firm_id, provider_task_id, name, due_status) values ($1, '9201', 'Follow up', 'overdue')`},
	// The task's id differs by firm, so that a row moved to the other firm is no duplicate there.
	{"task_reminders", `insert into task_reminders (firm_id, provider_task_id, remind_on, set_by) select $1, '9201-' || $1::uuid::text, '2027-01-05', id from users where firm_id = $1`},
	{"email_messages", `insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, received_at) select $1, id, 'm', 't', now() from integrations where firm_id = $1`},
	{"email_task_matches", `insert into email_task_matches (firm_id, email_message_id, match_method, confidence) select $1, id, 'thread', 0.9 from email_messages where firm_id = $1`},
	{"instruction_versions", `insert into instruction_versions (firm_id, version, body, active) values ($1, 1, 'Be brief.', true)`},
	{"daily_runs", `insert into daily_runs (firm_id, run_date) values ($1, '2026-12-23')`},
	{"follow_up_groups", `insert into follow_up_groups (firm_id, daily_run_id, position, provider_matter_id, person, provider_task_ids) select $1, id, 1, '9101', '{}', '{9201}' from daily_runs where firm_id = $1`},
	{"off_topic_replies", `insert into off_topic_replies (firm_id, provider_thread_id, provider_message_id) values ($1, 't', 'm')`},
	{"matter_threads", `insert into matter_threads (firm_id, integration_id, provider_thread_id, matter_id, link_method, link_confidence)
		select $1, (select id from integrations where firm_id = $1 limit 1), 't', (select id from matters where firm_id = $1 limit 1), 'chosen', 1`},
	{"matter_conversations", `insert into matter_conversations (firm_id, matter_id, status) select $1, (select id from matters where firm_id = $1 limit 1), 'consolidation_requested'`},
	{"new_thread_files", `insert into new_thread_files (firm_id, matter_id, position, name, content_type, size_bytes, content_encrypted)
		select $1, matter_id, 1, 'survey.pdf', 'application/pdf', 1, 'x' from matter_conversations where firm_id = $1`},
	{"user_mailboxes", `insert into user_mailboxes (firm_id, user_id, integration_id)
		select $1, (select id from users where firm_id = $1 limit 1), (select id from integrations where firm_id = $1 limit 1)`},
	{"review_items", `insert into review_items (firm_id, kind, title, reason) values ($1, 'manual', 'Look', 'Unclear')`},
	{"approvals", `insert into approvals (firm_id, review_item_id, reviewer_id, decision) select $1, r.id, u.id, 'approve' from review_items r, users u where r.firm_id = $1 and u.firm_id = $1`},
	{"action_executions", `insert into action_executions (firm_id, action_type, target_provider, idempotency_key) values ($1, 'clio.create_task', 'clio', 'k')`},
	{"reminder_events", `insert into reminder_events (firm_id, event_type, event_date) values ($1, 'reminder_sent', '2026-12-23')`},
	{"audit_events", `insert into audit_events (firm_id, actor_type, event_type) values ($1, 'system', 'x.y')`},
	{"ai_calls", `insert into ai_calls (firm_id, purpose, provider, model, outcome) values ($1, 'follow_up', 'local', 'm', 'ok')`},
	{"ai_leases", `insert into ai_leases (firm_id, slot, holder, expires_at) values ($1, 1, 'h', now())`},
	{"bank_files", `insert into bank_files (firm_id, property_address) values ($1, '14 Example Street')`},
	// The conversation's id differs by firm, so that pointing a row at the other firm's mailbox is
	// refused for the mailbox and not as a duplicate.
	{"email_threads", `insert into email_threads (firm_id, integration_id, provider_thread_id) select $1, id, 't-' || $1::uuid::text from integrations where firm_id = $1`},
	{"watched_contacts", `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id) values ($1, 'vip', 'Dana Pike', 'dana@pike-law.example', '7001')`},
	{"ai_evaluations", `insert into ai_evaluations (firm_id, provider, endpoint, model, total, started_at) values ($1, 'local', '', 'm', 12, now())`},
}

// twoFirms is a database in which two firms each have one row in every firm table.
func twoFirms(t *testing.T) (d *dbtest.DB, own, other string) {
	t.Helper()
	d = dbtest.New(t)
	own, other = d.Firm(t, "Own"), d.Firm(t, "Other")
	for _, firm := range []string{own, other} {
		for _, row := range oneOfEach {
			if _, err := d.Owner.Exec(context.Background(), row.insert, firm); err != nil {
				t.Fatalf("%s: %v", row.table, err)
			}
		}
	}
	return d, own, other
}

func text(t *testing.T, d *dbtest.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := d.Owner.Query(context.Background(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func code(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code
	}
	return fmt.Sprint(err)
}

const (
	noPrivilege = "42501" // also the code of a row that breaks a row-level security policy
	noSuchRow   = "23503" // a reference to a row that is not there
)

// PRD section 13: one firm cannot read another firm's records. Here for every table there is,
// and for changing, removing, adding and moving them too.
func TestEveryFirmTableKeepsFirmsApart(t *testing.T) {
	ctx := context.Background()
	d, own, other := twoFirms(t)

	// A new firm table must be added to the list above, or nothing here would look at it.
	listed := []string{}
	for _, row := range oneOfEach {
		listed = append(listed, row.table)
	}
	slices.Sort(listed)
	tables := text(t, d, `select table_name::text from information_schema.columns
		where table_schema = 'public' and column_name = 'firm_id' order by 1`)
	if !slices.Equal(tables, listed) {
		t.Fatalf("the firm tables are %v, this test has rows for %v", tables, listed)
	}

	inFirm := func(statement string, args ...any) (n int64, err error) {
		err = db.WithFirm(ctx, d.App, own, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, statement, args...)
			n = tag.RowsAffected()
			return err
		})
		return n, err
	}
	for _, table := range tables {
		t.Run(table, func(t *testing.T) {
			before := text(t, d, "select x::text from "+table+" x where firm_id = $1", other)

			var mine, theirs int
			if err := db.WithFirm(ctx, d.App, own, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx, "select count(*) filter (where firm_id = $1), count(*) filter (where firm_id <> $1) from "+table, own).Scan(&mine, &theirs)
			}); err != nil || mine != 1 || theirs != 0 {
				t.Errorf("a firm sees %d rows of its own and %d of the other firm, %v; want 1 and 0", mine, theirs, err)
			}
			// The audit log cannot be changed at all.
			for _, statement := range []string{"update " + table + " set firm_id = firm_id where firm_id = $1", "delete from " + table + " where firm_id = $1"} {
				if n, err := inFirm(statement, other); n != 0 || (err != nil) != (table == "audit_events") {
					t.Errorf("%s: %d rows of the other firm, %v", statement, n, err)
				}
			}
			// Emptying a table is not held back by row-level security, so it must not be allowed.
			if _, err := inFirm("truncate " + table + " cascade"); code(err) != noPrivilege {
				t.Errorf("truncate: %v, want no permission", err)
			}

			// A row for the other firm, made from one of its own.
			columns := text(t, d, `select column_name::text from information_schema.columns where table_schema = 'public' and table_name = $1
				and column_name not in ('id', 'firm_id') and is_identity = 'NO'`, table)
			list := strings.Join(columns, ", ")
			if _, err := inFirm(fmt.Sprintf("insert into %s (firm_id, %s) select $1, %s from %[1]s", table, list, list), other); code(err) != noPrivilege {
				t.Errorf("adding a row to the other firm: %v, want it refused by row-level security", err)
			}
			if _, err := inFirm("update "+table+" set firm_id = $1", other); code(err) != noPrivilege {
				t.Errorf("moving a row to the other firm: %v, want it refused by row-level security", err)
			}

			if after := text(t, d, "select x::text from "+table+" x where firm_id = $1", other); !slices.Equal(before, after) {
				t.Errorf("the other firm's row changed from %v to %v", before, after)
			}

			// Outside WithFirm there is nothing to see and nothing to add.
			var visible int
			if err := d.App.QueryRow(ctx, "select count(*) from "+table).Scan(&visible); err != nil || visible != 0 {
				t.Errorf("with no firm set: %d rows, %v; want 0", visible, err)
			}
			for _, row := range oneOfEach {
				if row.table != table {
					continue
				}
				if tag, err := d.App.Exec(ctx, row.insert, own); err == nil && tag.RowsAffected() != 0 {
					t.Error("with no firm set a row was added")
				}
			}
		})
	}
}

// The settings, the AI key among them, are in the firms table itself.
func TestAFirmsSettingsAreItsOwn(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	own, other := d.Firm(t, "Own"), d.Firm(t, "Other")
	for _, c := range []struct {
		statement, code string
		changed         int64
	}{
		{"update firms set name = 'Renamed'", "", 1}, // no condition: only the firm itself
		{"update firms set name = 'Stolen' where id = '" + other + "'", "", 0},
		{"update firms set id = gen_random_uuid()", noPrivilege, 0},
		{"insert into firms (name) values ('New')", noPrivilege, 0},
		{"delete from firms", noPrivilege, 0},
	} {
		var changed int64
		err := db.WithFirm(ctx, d.App, own, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, c.statement)
			changed = tag.RowsAffected()
			return err
		})
		if (c.code == "") != (err == nil) || err != nil && code(err) != c.code || changed != c.changed {
			t.Errorf("%s: %d rows, %v", c.statement, changed, err)
		}
	}
	if got := text(t, d, "select name from firms order by name"); !slices.Equal(got, []string{"Other", "Renamed"}) {
		t.Errorf("the firms are now %v", got)
	}
}

// DECISIONS 8.2: a row can never point at another firm's row, even by a programming mistake.
func TestNoRowCanPointAtAnotherFirmsRow(t *testing.T) {
	ctx := context.Background()
	d, own, other := twoFirms(t)
	// The two rows must differ, or some would be refused as duplicates and prove nothing.
	if _, err := d.Owner.Exec(ctx, strings.ReplaceAll(`
		update email_messages set provider_message_id = 'm2' where firm_id = 'OTHER'; update follow_up_groups set position = 2 where firm_id = 'OTHER';
		update gmail_labels set label_name = 'Task Draft (Clio)' where firm_id = 'OTHER'; update matter_contacts set role = 'Client' where firm_id = 'OTHER';
		update matter_custom_fields set field_id = '2' where firm_id = 'OTHER'; update matter_threads set provider_thread_id = 't2' where firm_id = 'OTHER'`,
		"OTHER", other)); err != nil {
		t.Fatal(err)
	}
	rows, err := d.Owner.Query(ctx, `
		select c.conrelid::regclass::text, a.attname::text, c.confrelid::regclass::text, b.attname::text
		from pg_constraint c cross join unnest(c.conkey, c.confkey) k (here, there)
		join pg_attribute a on a.attrelid = c.conrelid and a.attnum = k.here and a.attname <> 'firm_id'
		join pg_attribute b on b.attrelid = c.confrelid and b.attnum = k.there
		where c.contype = 'f' and c.connamespace = 'public'::regnamespace order by 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	type reference struct{ From, Column, To, Key string }
	references, err := pgx.CollectRows(rows, pgx.RowToStructByPos[reference])
	if err != nil {
		t.Fatal(err)
	}
	// A column that names a row and has no reference is only safe where this list says so. The audit
	// log keeps the user's id for good. The other three are the fault that the next test shows.
	loose := text(t, d, `select c.table_name || '.' || c.column_name from information_schema.columns c
		where c.table_schema = 'public' and c.data_type = 'uuid' and c.table_name <> 'firms' and c.column_name not in ('id', 'firm_id') and not exists (
			select from pg_constraint f join pg_attribute a on a.attrelid = f.conrelid and a.attnum = any(f.conkey)
			where f.contype = 'f' and f.conrelid = c.table_name::regclass and a.attname = c.column_name) order by 1`)
	if want := []string{"audit_events.actor_id"}; !slices.Equal(loose, want) {
		t.Errorf("columns without a reference: %v, want %v", loose, want)
	}
	for _, r := range references {
		t.Run(r.From+"."+r.Column, func(t *testing.T) {
			point := func(firm string) error {
				id := text(t, d, "select "+r.Key+"::text from "+r.To+" where firm_id = $1", firm)[0]
				return db.WithFirm(ctx, d.App, own, func(tx pgx.Tx) error {
					tag, err := tx.Exec(ctx, fmt.Sprintf("update %s set %s = $1", r.From, r.Column), id)
					if err == nil && tag.RowsAffected() != 1 {
						return fmt.Errorf("%d rows changed", tag.RowsAffected())
					}
					return err
				})
			}
			if err := point(other); code(err) != noSuchRow {
				t.Errorf("pointing at the other firm's %s: %v, want it refused", r.To, err)
			}
			if err := point(own); err != nil {
				t.Errorf("pointing at the firm's own %s: %v", r.To, err)
			}
		})
	}
}

func TestColumnsThatNameARowWithoutAReference(t *testing.T) {
	ctx := context.Background()
	d, own, other := twoFirms(t)
	for _, c := range []struct{ table, column, to string }{
		{"ai_calls", "review_item_id", "review_items"},
		{"review_items", "decided_by", "users"},
		{"instruction_versions", "created_by", "users"},
	} {
		id := text(t, d, "select id::text from "+c.to+" where firm_id = $1", other)[0]
		err := db.WithFirm(ctx, d.App, own, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, fmt.Sprintf("update %s set %s = $1", c.table, c.column), id)
			return err
		})
		if code(err) != noSuchRow {
			t.Errorf("%s.%s pointing at the other firm's %s: %v, want it refused", c.table, c.column, c.to, err)
		}
	}
}

// The program's role cannot take the protection away.
func TestTheProgramCannotSwitchSeparationOff(t *testing.T) {
	ctx := context.Background()
	d, own, _ := twoFirms(t)
	for _, statement := range []string{
		"alter table users disable row level security",
		"drop policy firm_isolation on users",
		"create policy open_door on users using (true)",
		"alter role luxora_app bypassrls",
		"create or replace function current_firm() returns uuid language sql as 'select null::uuid'",
		"grant truncate on users to luxora_app",
	} {
		err := db.WithFirm(ctx, d.App, own, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, statement)
			return err
		})
		// The last one is only a warning in PostgreSQL, so what counts is what is true afterwards.
		if err == nil && !strings.HasPrefix(statement, "grant") {
			t.Errorf("%q was allowed", statement)
		}
	}
	var truncate, bypass bool
	if err := d.Owner.QueryRow(ctx, `select has_table_privilege('luxora_app', 'users', 'truncate'), rolbypassrls from pg_roles where rolname = 'luxora_app'`).
		Scan(&truncate, &bypass); err != nil || truncate || bypass {
		t.Errorf("luxora_app may truncate: %t, bypasses row-level security: %t, %v", truncate, bypass, err)
	}
	if _, err := d.App.Exec(ctx, "set row_security = off; select from users"); err == nil {
		t.Error("with row_security off the role read the users of every firm")
	}
}

// The one way to delete audit lines is the reset's function (migration 0800). It runs with the
// owner's rights, which no row-level security holds back, so its own condition must keep it to
// the caller's firm, and without a firm it must remove nothing.
func TestAResetEmptiesOnlyTheOwnAuditLog(t *testing.T) {
	ctx := context.Background()
	d, own, _ := twoFirms(t)
	lines := func() []string {
		return text(t, d, "select f.name || '=' || count(a.id) from firms f left join audit_events a on a.firm_id = f.id group by f.name order by 1")
	}
	var gone int64
	if err := d.App.QueryRow(ctx, "select clear_audit_events()").Scan(&gone); err != nil || gone != 0 {
		t.Errorf("without a firm: %d lines removed, %v", gone, err)
	}
	if got := lines(); !slices.Equal(got, []string{"Other=1", "Own=1"}) {
		t.Fatalf("before: %v", got)
	}
	err := db.WithFirm(ctx, d.App, own, func(tx pgx.Tx) error { return tx.QueryRow(ctx, "select clear_audit_events()").Scan(&gone) })
	if err != nil || gone != 1 {
		t.Errorf("the own firm: %d lines removed, %v", gone, err)
	}
	if got := lines(); !slices.Equal(got, []string{"Other=1", "Own=0"}) {
		t.Errorf("after: %v", got)
	}
}

// SECURITY.md lists the functions that cross firms. A new one must be added there and here, and
// only the program's role may call them.
func TestOnlyTheKnownFunctionsCrossFirms(t *testing.T) {
	d := dbtest.New(t)
	got := text(t, d, `select p.proname || ' public=' || has_function_privilege('public', p.oid, 'execute') || ' app=' || has_function_privilege('luxora_app', p.oid, 'execute')
		from pg_proc p where p.pronamespace = 'public'::regnamespace and p.prosecdef order by 1`)
	// clear_audit_events has the owner's rights for another reason: the program's role may not
	// delete an audit line. It stays within the caller's firm (TestAResetEmptiesOnlyTheOwnAuditLog).
	want := []string{"auth_find_user public=false app=true", "auth_use_session public=false app=true",
		"clear_audit_events public=false app=true", "system_firms public=false app=true"}
	if !slices.Equal(got, want) {
		t.Errorf("functions with the owner's rights:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// They give no more than was asked for: no key, no name of a firm.
	columns := text(t, d, `select unnest(proargnames)::text from pg_proc where proname = 'system_firms' order by 1`)
	if !slices.Equal(columns, []string{"closes_at", "gmail_poll_seconds", "id", "last_daily_run_on", "opens_at", "timezone", "working_days"}) {
		t.Errorf("system_firms gives %v", columns)
	}
}
