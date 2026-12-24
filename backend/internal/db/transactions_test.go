package db_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
)

// What WithFirm did is kept whole or not at all, and a firm's id is never optional.
func TestWithFirmKeepsAllOrNothing(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Before")
	rename := func(tx pgx.Tx, name string) {
		if _, err := tx.Exec(ctx, "update firms set name = $1", name); err != nil {
			t.Error(err)
		}
	}
	name := func() string { return text(t, d, "select name from firms")[0] }

	failure := errors.New("the rest failed")
	if err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error { rename(tx, "Half"); return failure }); !errors.Is(err, failure) || name() != "Before" {
		t.Errorf("after a failure: %v, the name is %q", err, name())
	}
	func() {
		defer func() { _ = recover() }()
		_ = db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error { rename(tx, "Half"); panic("a mistake") })
	}()
	if name() != "Before" {
		t.Errorf("after a panic the name is %q", name())
	}
	if err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error { rename(tx, "After"); return nil }); err != nil || name() != "After" {
		t.Errorf("after success: %v, the name is %q", err, name())
	}

	called := false
	if err := db.WithFirm(ctx, d.App, "", func(pgx.Tx) error { called = true; return nil }); err == nil || called {
		t.Errorf("without a firm id: %v, called %t; want an error before any work", err, called)
	}
	// Whichever way a transaction ended, the connection carries no firm afterwards.
	for range 10 {
		var set string
		if err := d.App.QueryRow(ctx, "select coalesce(current_setting('app.firm_id', true), '')").Scan(&set); err != nil || set != "" {
			t.Fatalf("a connection still has the firm %q, %v", set, err)
		}
	}
}

// SECURITY.md: a password never reaches a log, and what stops the program is logged.
func TestAFailedConnectionDoesNotShowThePassword(t *testing.T) {
	for name, url := range map[string]string{
		"nothing listens":                    "postgres://luxora_app:hunter2secret@127.0.0.1:1/luxora?connect_timeout=2",
		"a port that is not a number":        "postgres://luxora_app:hunter2secret@127.0.0.1:port/luxora",
		"a password that was not escaped":    "postgres://luxora_app:hunter2secret%zz@127.0.0.1:1/luxora",
		"settings written as words":          "host=127.0.0.1 port=x user=luxora_app password=hunter2secret",
		"an option that PostgreSQL knows no": "postgres://luxora_app:hunter2secret@127.0.0.1:1/luxora?sslmode=maybe",
	} {
		t.Run(name, func(t *testing.T) {
			pool, err := db.Open(context.Background(), url)
			if err == nil {
				pool.Close()
				t.Fatal("connected")
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("the message shows the password: %v", err)
			}
		})
	}
}

// Everything an administrator can set reaches the code that acts on it, and the AI key does not.
func TestLoadFirmReadsEverySetting(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	d.Firm(t, "Another firm")
	firm := d.Firm(t, "Example Law")
	if _, err := d.Owner.Exec(ctx, `update firms set timezone = 'America/Chicago', opens_at = '08:30', closes_at = '17:05', working_days = '{mon,sat}',
		sign_off_line = 'Example Closing', footer = 'Confidential.', follow_up_task_rule = 'chase', attorney_roles = '{Counsel}', custom_field_names = '{"dead":"GONE"}',
		ai_provider = 'bedrock', ai_endpoint = 'https://ai.example/v1', ai_model = 'm1', ai_key_encrypted = 'sealed', ai_timeout_seconds = 45,
		ai_context_tokens = 9000, ai_concurrent_jobs = 3, gmail_poll_seconds = 90 where id = $1`, firm); err != nil {
		t.Fatal(err)
	}
	var got core.Firm
	if err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) (err error) { got, err = db.LoadFirm(ctx, tx); return err }); err != nil {
		t.Fatal(err)
	}
	if got.ID != firm || got.Name != "Example Law" || got.Timezone != "America/Chicago" || got.OpensAt != "08:30" || got.ClosesAt != "17:05" ||
		!slices.Equal(got.WorkingDays, []string{"mon", "sat"}) || got.SignOffLine != "Example Closing" || got.Footer != "Confidential." ||
		got.FollowUpTaskRule != "chase" || !slices.Equal(got.AttorneyRoles, []string{"Counsel"}) || got.CustomFieldNames["dead"] != "GONE" || got.GmailPollSeconds != 90 ||
		got.AI != (core.AISettings{Provider: core.AIBedrock, Endpoint: "https://ai.example/v1", Model: "m1", HasKey: true, TimeoutSeconds: 45, ContextTokens: 9000, ConcurrentJobs: 3}) {
		t.Errorf("got %+v", got)
	}
}

func TestTheSchedulerSeesEachFirmsOwnHours(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	d.Firm(t, "New York")
	west := d.Firm(t, "West")
	if _, err := d.Owner.Exec(ctx, `update firms set timezone = 'America/Los_Angeles', opens_at = '08:00', closes_at = '16:30', working_days = '{tue}',
		gmail_poll_seconds = 300, last_daily_run_on = '2026-12-22' where id = $1`, west); err != nil {
		t.Fatal(err)
	}
	firms, err := db.SystemFirms(ctx, d.App)
	if err != nil || len(firms) != 2 {
		t.Fatalf("%+v, %v", firms, err)
	}
	for _, f := range firms {
		if f.ID != west {
			if f.LastDailyRunOn != nil || f.Timezone != "America/New_York" || f.GmailPollSeconds != 60 {
				t.Errorf("the other firm: %+v", f)
			}
		} else if f.Timezone != "America/Los_Angeles" || f.OpensAt != "08:00" || f.ClosesAt != "16:30" || !slices.Equal(f.WorkingDays, []string{"tue"}) ||
			f.GmailPollSeconds != 300 || f.LastDailyRunOn == nil || *f.LastDailyRunOn != core.MustDate("2026-12-22") {
			t.Errorf("got %+v, last %v", f, f.LastDailyRunOn)
		}
	}
}

// A person who left cannot be found for sign-in, and their address is free for another firm.
func TestFindingAUserWhoWasRemoved(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	first, second := d.Firm(t, "First"), d.Firm(t, "Second")
	d.User(t, first, "kim@example.com", "none")
	if user, found, err := db.FindUserByEmail(ctx, d.App, "kim@example.com"); found || err != nil {
		t.Errorf("a removed user was found: %+v, %v", user, err)
	}
	id := d.User(t, second, "Kim@example.com", "administrator")
	user, found, err := db.FindUserByEmail(ctx, d.App, "KIM@EXAMPLE.COM")
	if err != nil || !found || user.ID != id || user.FirmID != second || user.Role != core.RoleAdministrator {
		t.Errorf("got %+v, %t, %v; want the user of the second firm", user, found, err)
	}
	// While someone has the address, nobody else can be given it, in any firm.
	if _, err := d.Owner.Exec(ctx, "insert into users (firm_id, email, role) values ($1, 'kim@example.com', 'staff')", first); err == nil {
		t.Error("one address belongs to two people")
	}
}
