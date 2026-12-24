// Package migrations holds the database schema as numbered SQL files and applies them.
package migrations

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

//go:embed *.sql
var files embed.FS

// QueueSchema is the PostgreSQL schema that holds River's own tables.
const QueueSchema = "river"

func names() ([]string, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out, nil
}

// Fingerprint changes whenever any migration file changes. Tests use it to know when the
// template database is out of date.
func Fingerprint() string {
	h := sha256.New()
	list, _ := names()
	for _, name := range list {
		body, _ := files.ReadFile(name)
		h.Write([]byte(name))
		h.Write(body)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Run brings the database up to date. ownerURL connects as the role that owns the tables.
// When appPassword is not empty, it becomes the password of the application role luxora_app.
//
// ponytail: forward-only, one transaction per file, no "down" files. Switch to a migration
// tool if a release ever needs to be rolled back in the database.
func Run(ctx context.Context, ownerURL, appPassword string) error {
	pool, err := pgxpool.New(ctx, ownerURL)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	defer pool.Close()

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	defer conn.Release()

	// One migrator at a time, even when the API and the worker start together.
	if _, err := conn.Exec(ctx, "select pg_advisory_lock(7236412)"); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	defer conn.Exec(context.WithoutCancel(ctx), "select pg_advisory_unlock(7236412)") //nolint:errcheck

	if _, err := conn.Exec(ctx, `create table if not exists schema_migrations (
		name text primary key, applied_at timestamptz not null default now())`); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}

	list, err := names()
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	for _, name := range list {
		var done bool
		if err := conn.QueryRow(ctx, "select exists (select from schema_migrations where name = $1)", name).Scan(&done); err != nil {
			return fmt.Errorf("migrations: %w", err)
		}
		if done {
			continue
		}
		body, err := files.ReadFile(name)
		if err != nil {
			return fmt.Errorf("migrations: %w", err)
		}
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			// No arguments, so pgx sends the whole file at once and it may hold many statements.
			if _, err := tx.Exec(ctx, string(body)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "insert into schema_migrations (name) values ($1)", name)
			return err
		})
		if err != nil {
			return fmt.Errorf("migrations: %s: %w", name, err)
		}
	}

	// River keeps its tables in their own schema. The application role works the queue but
	// does not own it.
	if _, err := conn.Exec(ctx, "create schema if not exists "+QueueSchema); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	migrator, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{Schema: QueueSchema})
	if err != nil {
		return fmt.Errorf("migrations: river: %w", err)
	}
	if _, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("migrations: river: %w", err)
	}
	if _, err := conn.Exec(ctx, fmt.Sprintf(`
		grant usage on schema %[1]s to luxora_app;
		grant select, insert, update, delete on all tables in schema %[1]s to luxora_app;
		grant usage, select, update on all sequences in schema %[1]s to luxora_app;
		grant execute on all functions in schema %[1]s to luxora_app;`, QueueSchema)); err != nil {
		return fmt.Errorf("migrations: river grants: %w", err)
	}

	if appPassword != "" {
		var statement string
		if err := conn.QueryRow(ctx, "select format('alter role luxora_app password %L', $1::text)", appPassword).Scan(&statement); err != nil {
			return fmt.Errorf("migrations: %w", err)
		}
		if _, err := conn.Exec(ctx, statement); err != nil {
			return fmt.Errorf("migrations: setting the application role's password failed")
		}
	}
	return nil
}
