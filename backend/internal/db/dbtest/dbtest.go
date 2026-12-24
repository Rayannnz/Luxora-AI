// Package dbtest gives each test its own fresh, fully migrated database.
//
//	func TestSomething(t *testing.T) {
//		d := dbtest.New(t)
//		firm := d.Firm(t, "Firm A")
//		err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error { ... })
//	}
//
// Run tests through scripts/go, which points them at the dev database container.
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/migrations"
)

// AppPassword is the application role's password on the test server.
const AppPassword = "luxora_app"

// DB is one test's database.
type DB struct {
	// Owner connects as the role that owns the tables. Row-level security does not apply to
	// it. Use it only to set a test up or to look at what the code under test wrote.
	Owner *pgxpool.Pool
	// App connects as luxora_app, exactly as the running program does.
	App      *pgxpool.Pool
	OwnerURL string
	AppURL   string
}

// New creates a database for this test and removes it when the test ends.
func New(t testing.TB) *DB {
	t.Helper()
	admin := os.Getenv("LUXORA_TEST_DATABASE_URL")
	if admin == "" {
		t.Fatal("LUXORA_TEST_DATABASE_URL is not set. Run tests with scripts/go test ./...")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("dbtest: cannot reach the test server: %v", err)
	}
	defer conn.Close(context.Background())

	template := "luxora_tpl_" + migrations.Fingerprint()
	if err := ensureTemplate(ctx, conn, admin, template); err != nil {
		t.Fatalf("dbtest: %v", err)
	}

	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	name := "luxora_t_" + hex.EncodeToString(suffix)
	if _, err := conn.Exec(ctx, fmt.Sprintf("create database %s template %s", name, template)); err != nil {
		t.Fatalf("dbtest: %v", err)
	}

	d := &DB{OwnerURL: withDatabase(admin, name, ""), AppURL: withDatabase(admin, name, "luxora_app:"+AppPassword)}
	if d.Owner, err = pgxpool.New(ctx, d.OwnerURL); err != nil {
		t.Fatalf("dbtest: %v", err)
	}
	if d.App, err = pgxpool.New(ctx, d.AppURL); err != nil {
		t.Fatalf("dbtest: %v", err)
	}

	t.Cleanup(func() {
		d.App.Close()
		d.Owner.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c, err := pgx.Connect(ctx, admin)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(ctx, fmt.Sprintf("drop database if exists %s with (force)", name))
	})
	return d
}

// Firm adds a firm and returns its id.
func (d *DB) Firm(t testing.TB, name string) string {
	t.Helper()
	var id string
	err := d.Owner.QueryRow(context.Background(),
		"insert into firms (name) values ($1) returning id::text", name).Scan(&id)
	if err != nil {
		t.Fatalf("dbtest: adding a firm: %v", err)
	}
	return id
}

// User adds a user to a firm and returns the user's id. role is "administrator" or "staff".
func (d *DB) User(t testing.TB, firmID, email, role string) string {
	t.Helper()
	var id string
	err := d.Owner.QueryRow(context.Background(),
		"insert into users (firm_id, email, name, role) values ($1, $2, $2, $3) returning id::text",
		firmID, email, role).Scan(&id)
	if err != nil {
		t.Fatalf("dbtest: adding a user: %v", err)
	}
	return id
}

// ensureTemplate builds the migrated template database once per set of migration files.
// Every test database is then a fast copy of it.
func ensureTemplate(ctx context.Context, conn *pgx.Conn, admin, template string) error {
	// Tests in different packages and checkouts run at the same time; only one builds it.
	if _, err := conn.Exec(ctx, "select pg_advisory_lock(7236413)"); err != nil {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), "select pg_advisory_unlock(7236413)") //nolint:errcheck

	var exists bool
	if err := conn.QueryRow(ctx, "select exists (select from pg_database where datname = $1)", template).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	building := template + "_building"
	if _, err := conn.Exec(ctx, fmt.Sprintf("drop database if exists %s with (force)", building)); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "create database "+building); err != nil {
		return err
	}
	if err := migrations.Run(ctx, withDatabase(admin, building, ""), AppPassword); err != nil {
		return err
	}
	// Renamed only when complete, so a half-built template is never copied.
	_, err := conn.Exec(ctx, fmt.Sprintf("alter database %s rename to %s", building, template))
	return err
}

// withDatabase returns the URL pointed at another database, and at another user when
// userinfo ("name:password") is given.
func withDatabase(raw, database, userinfo string) string {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	u.Path = "/" + database
	if userinfo != "" {
		name, password, _ := cutString(userinfo, ":")
		u.User = url.UserPassword(name, password)
	}
	return u.String()
}

func cutString(s, sep string) (string, string, bool) {
	for i := 0; i+len(sep) <= len(s); i++ {
		if s[i:i+len(sep)] == sep {
			return s[:i], s[i+len(sep):], true
		}
	}
	return s, "", false
}
