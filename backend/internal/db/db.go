// Package db connects to PostgreSQL and keeps each firm's rows apart.
//
// Rule for the whole backend: firm data is read and written only inside WithFirm. The
// database then lets the transaction see that one firm's rows and nothing else (PRD FR-13).
package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/core"
)

// Open connects to PostgreSQL and checks the connection works.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("db: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: cannot reach the database: %w", err)
	}
	return pool, nil
}

// WithFirm runs fn in one transaction that can see and write only this firm's rows.
// It commits when fn returns nil and rolls back otherwise.
func WithFirm(ctx context.Context, pool *pgxpool.Pool, firmID string, fn func(tx pgx.Tx) error) error {
	if firmID == "" {
		return errors.New("db: WithFirm needs a firm id")
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// The third argument makes the setting last only until this transaction ends, so a
		// pooled connection never carries one firm's id into another request.
		if _, err := tx.Exec(ctx, "select set_config('app.firm_id', $1, true)", firmID); err != nil {
			return fmt.Errorf("db: %w", err)
		}
		return fn(tx)
	})
}

// CheckApplicationRole refuses a database role that row-level security does not apply to:
// a superuser, a role with BYPASSRLS, or the role that owns the tables. The API and the
// worker call it at startup and do not start if it fails.
func CheckApplicationRole(ctx context.Context, pool *pgxpool.Pool) error {
	var role string
	var super, bypass, owner bool
	err := pool.QueryRow(ctx, `
		select current_user::text, r.rolsuper, r.rolbypassrls,
		       exists (select from pg_tables t where t.schemaname = 'public' and t.tableowner = current_user)
		from pg_roles r where r.rolname = current_user`).Scan(&role, &super, &bypass, &owner)
	if err != nil {
		return fmt.Errorf("db: cannot check the database role: %w", err)
	}
	if super || bypass || owner {
		return fmt.Errorf("db: role %q can bypass firm separation (superuser=%t bypassrls=%t owns tables=%t); connect as luxora_app",
			role, super, bypass, owner)
	}
	return nil
}

// LoadFirm returns the settings of the firm the transaction belongs to.
func LoadFirm(ctx context.Context, tx pgx.Tx) (core.Firm, error) {
	var f core.Firm
	err := tx.QueryRow(ctx, `
		select id::text, name, timezone, to_char(opens_at, 'HH24:MI'), to_char(closes_at, 'HH24:MI'),
		       working_days, sign_off_line, footer, follow_up_task_rule, attorney_roles, custom_field_names,
		       ai_provider, ai_endpoint, ai_model, ai_key_encrypted is not null,
		       ai_timeout_seconds, ai_context_tokens, ai_concurrent_jobs, gmail_poll_seconds,
		       send_reminders, send_answers
		from firms where id = current_firm()`).Scan(
		&f.ID, &f.Name, &f.Timezone, &f.OpensAt, &f.ClosesAt,
		&f.WorkingDays, &f.SignOffLine, &f.Footer, &f.FollowUpTaskRule, &f.AttorneyRoles, &f.CustomFieldNames,
		&f.AI.Provider, &f.AI.Endpoint, &f.AI.Model, &f.AI.HasKey,
		&f.AI.TimeoutSeconds, &f.AI.ContextTokens, &f.AI.ConcurrentJobs, &f.GmailPollSeconds,
		&f.SendReminders, &f.SendAnswers)
	if err != nil {
		return core.Firm{}, fmt.Errorf("db: loading the firm: %w", err)
	}
	return f, nil
}

// FirmSchedule is what the scheduler needs to know about a firm, and nothing more.
type FirmSchedule struct {
	ID               string
	Timezone         string
	OpensAt          string // "HH:MM"
	ClosesAt         string // "HH:MM"
	WorkingDays      []string
	GmailPollSeconds int
	LastDailyRunOn   *core.Date
}

// SystemFirms lists every firm for the scheduler. It is one of the few lookups that cross
// firms, and it goes through a database function that returns only these columns.
func SystemFirms(ctx context.Context, pool *pgxpool.Pool) ([]FirmSchedule, error) {
	rows, err := pool.Query(ctx, `
		select id::text, timezone, to_char(opens_at, 'HH24:MI'), to_char(closes_at, 'HH24:MI'),
		       working_days, gmail_poll_seconds, last_daily_run_on
		from system_firms()`)
	if err != nil {
		return nil, fmt.Errorf("db: %w", err)
	}
	defer rows.Close()

	var out []FirmSchedule
	for rows.Next() {
		var f FirmSchedule
		var last core.Date
		if err := rows.Scan(&f.ID, &f.Timezone, &f.OpensAt, &f.ClosesAt, &f.WorkingDays, &f.GmailPollSeconds, &last); err != nil {
			return nil, fmt.Errorf("db: %w", err)
		}
		if !last.IsZero() {
			f.LastDailyRunOn = &last
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// FindUserByEmail looks a user up before any firm is known, as sign-in must.
// The second result is false when no user has this address.
func FindUserByEmail(ctx context.Context, pool *pgxpool.Pool, email string) (core.User, bool, error) {
	var u core.User
	err := pool.QueryRow(ctx,
		"select id::text, firm_id::text, email, name, role from auth_find_user($1)", email).
		Scan(&u.ID, &u.FirmID, &u.Email, &u.Name, &u.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return core.User{}, false, nil
	}
	if err != nil {
		return core.User{}, false, fmt.Errorf("db: %w", err)
	}
	return u, true, nil
}
