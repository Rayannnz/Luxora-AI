package migrations_test

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"testing"

	"luxora/backend/internal/db/dbtest"
	"luxora/backend/migrations"
)

// with adds a setting of the connection to an address.
func with(t *testing.T, address, name, value string) string {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set(name, value)
	u.RawQuery = q.Encode()
	return u.String()
}

func TestAnAddressThatIsNone(t *testing.T) {
	err := migrations.Run(context.Background(), "postgres://owner:hunter2secret@127.0.0.1:port/luxora", "")
	if err == nil || !strings.HasPrefix(err.Error(), "migrations: ") || strings.Contains(err.Error(), "hunter2secret") {
		t.Errorf("got %v, want an error without the password", err)
	}
}

// Another installer is at work and does not end. This one waits its turn, and gives up without
// having touched anything when the server tells it to.
func TestAMigrationWaitsForItsTurn(t *testing.T) {
	ctx := context.Background()
	d := empty(t)
	other, err := d.Owner.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	if _, err := other.Exec(ctx, "select pg_advisory_lock(7236412)"); err != nil {
		t.Fatal(err)
	}
	err = migrations.Run(ctx, with(t, d.OwnerURL, "lock_timeout", "200ms"), "")
	if err == nil || !strings.Contains(err.Error(), "lock timeout") {
		t.Errorf("got %v, want the end of the wait", err)
	}
	if tables := list(t, d, "select tablename::text from pg_tables where schemaname = 'public'"); len(tables) != 0 {
		t.Errorf("it made %v without its turn", tables)
	}
	if _, err := other.Exec(ctx, "select pg_advisory_unlock(7236412)"); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Run(ctx, d.OwnerURL, ""); err != nil {
		t.Errorf("once the other is done: %v", err)
	}
}

func TestADatabaseThatMayOnlyBeRead(t *testing.T) {
	d := empty(t)
	err := migrations.Run(context.Background(), with(t, d.OwnerURL, "default_transaction_read_only", "on"), "")
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("got %v", err)
	}
}

// Each step after the files has to end well too: without the queue's tables, or the right to use
// them, no job would ever run. The next run repeats it.
func TestAStepThatFailsIsNamedAndRepeated(t *testing.T) {
	// refuse makes one kind of schema change fail in this database.
	refuse := func(tag string) string {
		return `create function refuse() returns event_trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$;
			create event trigger refuse on ddl_command_start when tag in ('` + tag + `') execute function refuse()`
	}
	for _, c := range []struct{ name, breaks, restores, says string }{
		{"the list of what was applied", "alter table schema_migrations rename column name to out_of_reach", "alter table schema_migrations rename column out_of_reach to name", "migrations: "},
		{"the queue's schema", "drop schema river cascade; " + refuse("CREATE SCHEMA"), "drop event trigger refuse", "migrations: "},
		{"the queue's tables", "drop schema river cascade; " + refuse("CREATE TYPE"), "drop event trigger refuse", "migrations: river: "},
		{"the right to use the queue", "revoke all on all tables in schema river from luxora_app; " + refuse("GRANT"), "drop event trigger refuse", "migrations: river grants: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			d := dbtest.New(t)
			exec(t, d, c.breaks)
			err := migrations.Run(ctx, d.OwnerURL, "")
			if err == nil || !strings.HasPrefix(err.Error(), c.says) {
				t.Errorf("got %v, want an error that begins with %q", err, c.says)
			}
			exec(t, d, c.restores)
			if err := migrations.Run(ctx, d.OwnerURL, ""); err != nil {
				t.Fatalf("the next run: %v", err)
			}
			if got := list(t, d, applied); !slices.Equal(got, files(t)) {
				t.Errorf("applied %v", got)
			}
			if _, err := d.App.Exec(ctx, "insert into river.river_job (kind, args, max_attempts) values ('ping', '{}', 1)"); err != nil {
				t.Errorf("the program cannot use the queue: %v", err)
			}
		})
	}
}

// The installer gives the program's role its password. When that fails the program could not sign in
// to the database, so the installer says so, without the password, and the next run repeats it.
func TestTheProgramsPasswordIsSetOrTheInstallerSaysSo(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	const stored = "select rolpassword from pg_authid where rolname = 'luxora_app'"

	err := migrations.Run(ctx, d.OwnerURL, "hunter2secret\xff")
	if err == nil || !strings.HasPrefix(err.Error(), "migrations: ") || strings.Contains(err.Error(), "hunter2secret") {
		t.Errorf("a password that is no text: %v", err)
	}

	// Someone else changes the role at this moment and does not finish.
	other, err := d.Owner.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Rollback(ctx) //nolint:errcheck
	if _, err := other.Exec(ctx, "alter role luxora_app connection limit -1"); err != nil {
		t.Fatal(err)
	}
	before := list(t, d, stored)[0]
	err = migrations.Run(ctx, with(t, d.OwnerURL, "lock_timeout", "200ms"), dbtest.AppPassword)
	if err == nil || err.Error() != "migrations: setting the application role's password failed" {
		t.Errorf("a role that cannot be changed: %v", err)
	}
	if err := other.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	if err := migrations.Run(ctx, d.OwnerURL, dbtest.AppPassword); err != nil {
		t.Fatalf("the next run: %v", err)
	}
	// The same password is stored with another salt each time, so this shows that it was written.
	if after := list(t, d, stored)[0]; after == before {
		t.Error("the password was not set")
	}
	d.App.Reset()
	if err := d.App.Ping(ctx); err != nil {
		t.Errorf("the program cannot sign in: %v", err)
	}
}
