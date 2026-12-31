package migrations_test

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/migrations"
)

// None of these tests gives Run another password than the one the tests use: the role luxora_app
// belongs to the whole test server, and changing it would break every test that runs at the same time.

// empty is a database with nothing in it.
func empty(t *testing.T) *dbtest.DB {
	t.Helper()
	d := dbtest.New(t)
	exec(t, d, "drop schema public cascade; drop schema river cascade; create schema public; grant usage on schema public to public")
	return d
}

func exec(t *testing.T, d *dbtest.DB, statement string, args ...any) {
	t.Helper()
	if _, err := d.Owner.Exec(context.Background(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

func list(t *testing.T, d *dbtest.DB, query string) []string {
	t.Helper()
	rows, err := d.Owner.Query(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// files are the migrations in the repository, in the order of their numbers.
func files(t *testing.T) (out []string) {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			out = append(out, e.Name())
		}
	}
	return out
}

// upTo makes the database of an older release: the files before the one named are applied.
func upTo(t *testing.T, d *dbtest.DB, before string) {
	t.Helper()
	exec(t, d, "create table schema_migrations (name text primary key, applied_at timestamptz not null default now())")
	for _, name := range files(t) {
		if name >= before {
			return
		}
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, d, string(body))
		exec(t, d, "insert into schema_migrations (name) values ($1)", name)
	}
	t.Fatalf("no migration %s", before)
}

const applied = "select name from schema_migrations order by applied_at, name"

func TestNumbersAreUniqueAndInOrder(t *testing.T) {
	pattern, seen := regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`), map[string]string{}
	for _, name := range files(t) {
		m := pattern.FindStringSubmatch(name)
		if m == nil {
			t.Errorf("%s is not a number of four digits and a name", name)
		} else if other := seen[m[1]]; other != "" {
			t.Errorf("%s and %s have the same number, so their order is only by name", other, name)
		} else {
			seen[m[1]] = name
		}
	}
}

// The API, the worker and a second installer may all start `migrate` at once. Each file is applied
// once, in order, and running it again changes nothing.
func TestEachMigrationIsAppliedOnce(t *testing.T) {
	ctx := context.Background()
	d := empty(t)
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			if err := migrations.Run(ctx, d.OwnerURL, ""); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if got := list(t, d, applied); !slices.Equal(got, files(t)) {
		t.Errorf("applied %v, want %v", got, files(t))
	}

	// The product works on it: a firm's data can be written and read as the program's role.
	firm := d.Firm(t, "Example Law")
	if err := db.CheckApplicationRole(ctx, d.App); err != nil {
		t.Error(err)
	}
	if err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error {
		if _, err := db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "insert into river.river_job (kind, args, max_attempts) values ('ping', '{}', 1)")
		return err
	}); err != nil {
		t.Errorf("the program cannot work on a new database: %v", err)
	}

	const everything = `select table_name || '.' || column_name || ' ' || data_type from information_schema.columns where table_schema in ('public', 'river')
		union all select conname || ' ' || pg_get_constraintdef(oid) from pg_constraint where connamespace = 'public'::regnamespace
		union all select name || ' ' || applied_at from schema_migrations union all select 'firm ' || name from firms order by 1`
	before := list(t, d, everything)
	if err := migrations.Run(ctx, d.OwnerURL, ""); err != nil {
		t.Fatal(err)
	}
	if after := list(t, d, everything); !slices.Equal(before, after) {
		t.Error("a second run changed the database")
	}
}

// An installation that already has data is brought up to date with the data still right.
func TestUpgradeOfAnInstallationWithData(t *testing.T) {
	ctx := context.Background()
	d := empty(t)
	upTo(t, d, "0610_removed_at.sql")
	firm := d.Firm(t, "Example Law")
	d.User(t, firm, "alex@firm.example", "administrator")
	gone := d.User(t, firm, "kim@firm.example", "none")
	unknown := d.User(t, firm, "lee@firm.example", "none")
	exec(t, d, `insert into audit_events (firm_id, actor_type, event_type, resource_id, created_at) values
		($1, 'user', 'user.removed', $2, '2026-11-01T10:00:00Z'), ($1, 'user', 'user.removed', $2, '2026-12-01T10:00:00Z'), ($1, 'user', 'user.added', $2, '2026-12-05T10:00:00Z')`, firm, gone)
	if err := migrations.Run(ctx, d.OwnerURL, ""); err != nil {
		t.Fatal(err)
	}
	if got := list(t, d, applied); !slices.Equal(got, files(t)) {
		t.Errorf("applied %v", got)
	}
	// Mail that Kim's address sent after the removal must not count as the firm's (DECISIONS 4.3).
	got := list(t, d, `select email || ' ' || case when removed_at is null then 'here' when removed_at = '2026-12-01T10:00:00Z' then 'December 1'
		when removed_at > now() - interval '1 hour' then 'now' else removed_at::text end || ' ' || (joined_at is null) from users order by email`)
	if want := []string{"alex@firm.example here true", "kim@firm.example December 1 true", "lee@firm.example now true"}; !slices.Equal(got, want) {
		t.Errorf("users %v, want %v (%s has no audit record)", got, want, unknown)
	}
}

// Sending was a switch of the firm and became one of each mailbox (0750). An upgrade switches nothing on
// that was off, and nothing off that was on.
func TestAnUpgradeKeepsWhatMayBeSent(t *testing.T) {
	d := empty(t)
	upTo(t, d, "0750_sending_per_mailbox.sql")
	for name, on := range map[string]string{"Answers Law": "false, true", "Quiet Law": "false, false", "Reminders Law": "true, false"} {
		firm := d.Firm(t, name)
		exec(t, d, "update firms set (send_reminders, send_answers) = ("+on+") where id = $1", firm)
		exec(t, d, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'One'), ($1, 'gmail', 'Two'), ($1, 'clio', 'Clio')", firm)
	}
	if err := migrations.Run(context.Background(), d.OwnerURL, ""); err != nil {
		t.Fatal(err)
	}
	got := list(t, d, `select f.name || ' ' || i.name || ' ' || i.send_reminders || ' ' || i.send_answers
		from integrations i join firms f on f.id = i.firm_id order by f.name, i.name`)
	want := []string{"Answers Law Clio false false", "Answers Law One false true", "Answers Law Two false true",
		"Quiet Law Clio false false", "Quiet Law One false false", "Quiet Law Two false false",
		"Reminders Law Clio false false", "Reminders Law One true false", "Reminders Law Two true false"}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The priority contacts and VIP clients that were typed in by hand go, as the owner decided, once
// (0890, DECISIONS 16.6). The lead sources stay, and a second run deletes nothing.
func TestAnUpgradeKeepsTheLeadSources(t *testing.T) {
	d := empty(t)
	upTo(t, d, "0890_contacts_from_clio.sql")
	firm := d.Firm(t, "Example Law")
	exec(t, d, `insert into watched_contacts (firm_id, kind, name, email) values ($1, 'priority', 'Rosa Ibarra', 'rosa@ibarra.example'),
		($1, 'vip', 'Rosa Ibarra', 'rosa@ibarra.example'), ($1, 'lead', 'Website form', 'forms@example.com')`, firm)
	const all = "select kind || ' ' || email from watched_contacts order by kind"
	if err := migrations.Run(context.Background(), d.OwnerURL, ""); err != nil {
		t.Fatal(err)
	}
	if got := list(t, d, all); !slices.Equal(got, []string{"lead forms@example.com"}) {
		t.Errorf("after the upgrade: %v", got)
	}
	exec(t, d, "insert into watched_contacts (firm_id, kind, name, email, provider_contact_id) values ($1, 'vip', 'Rosa Ibarra', 'rosa@ibarra.example', '81')", firm)
	if err := migrations.Run(context.Background(), d.OwnerURL, ""); err != nil {
		t.Fatal(err)
	}
	if got := list(t, d, all); !slices.Equal(got, []string{"lead forms@example.com", "vip rosa@ibarra.example"}) {
		t.Errorf("after a second run: %v", got)
	}
}

// A file that fails leaves nothing of itself behind and is named. After the cause is gone, the
// next run goes on from there.
func TestAMigrationThatFailsIsUndoneAndCanBeRepeated(t *testing.T) {
	ctx := context.Background()
	d := empty(t)
	upTo(t, d, "0300_followup.sql")
	// The second half of 0300 creates this table. It is in the way.
	exec(t, d, "create table off_topic_replies (x integer)")
	err := migrations.Run(ctx, d.OwnerURL, "")
	if err == nil || !strings.Contains(err.Error(), "0300_followup.sql") {
		t.Fatalf("got %v, want an error that names the file", err)
	}
	if got := list(t, d, "select coalesce(to_regclass('follow_up_groups')::text, 'none') || ' ' || (select count(*) from schema_migrations where name >= '0300')"); got[0] != "none 0" {
		t.Errorf("half of the file was kept: %v", got)
	}
	exec(t, d, "drop table off_topic_replies")
	if err := migrations.Run(ctx, d.OwnerURL, ""); err != nil {
		t.Fatal(err)
	}
	if got := list(t, d, applied); !slices.Equal(got, files(t)) {
		t.Errorf("applied %v", got)
	}
}
