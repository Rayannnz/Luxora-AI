package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
)

// The acceptance criterion "one firm cannot read another firm's records" (PRD section 13).
func TestOneFirmCannotReachAnotherFirmsRows(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firmA, firmB := d.Firm(t, "Firm A"), d.Firm(t, "Firm B")
	d.User(t, firmA, "a@example.com", "administrator")
	userB := d.User(t, firmB, "b@example.com", "staff")

	// Firm A sees its own user and firm, and nothing of firm B.
	err := db.WithFirm(ctx, d.App, firmA, func(tx pgx.Tx) error {
		var emails []string
		rows, err := tx.Query(ctx, "select email from users order by email")
		if err != nil {
			return err
		}
		if emails, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		if len(emails) != 1 || emails[0] != "a@example.com" {
			t.Errorf("firm A sees users %v, want only its own", emails)
		}

		var firms int
		if err := tx.QueryRow(ctx, "select count(*) from firms").Scan(&firms); err != nil {
			return err
		}
		if firms != 1 {
			t.Errorf("firm A sees %d firms, want 1", firms)
		}

		// It cannot change firm B's rows: the update matches nothing.
		tag, err := tx.Exec(ctx, "update users set name = 'changed' where email = 'b@example.com'")
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 0 {
			t.Errorf("firm A changed %d of firm B's users", tag.RowsAffected())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// It cannot write a row into firm B.
	err = db.WithFirm(ctx, d.App, firmA, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "insert into users (firm_id, email, role) values ($1, 'x@example.com', 'staff')", firmB)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "row-level security") {
		t.Errorf("writing into another firm: got %v, want a row-level security error", err)
	}

	// It cannot point one of its own rows at firm B's user.
	err = db.WithFirm(ctx, d.App, firmA, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `insert into sessions (firm_id, user_id, token_hash, expires_at)
			values ($1, $2, 'x', now() + interval '1 hour')`, firmA, userB)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "foreign key") {
		t.Errorf("pointing at another firm's user: got %v, want a foreign key error", err)
	}

	// With no firm named, the application role sees nothing at all.
	var visible int
	if err := d.App.QueryRow(ctx, "select (select count(*) from users) + (select count(*) from firms)").Scan(&visible); err != nil {
		t.Fatal(err)
	}
	if visible != 0 {
		t.Errorf("with no firm set the application sees %d rows, want 0", visible)
	}

	// The firm id does not leak into the next use of a pooled connection.
	for range 20 {
		if err := d.App.QueryRow(ctx, "select count(*) from users").Scan(&visible); err != nil {
			t.Fatal(err)
		}
		if visible != 0 {
			t.Fatal("a pooled connection kept a firm id after its transaction ended")
		}
	}
}

// A new firm table that forgets row-level security would silently be readable by every firm.
func TestEveryFirmTableIsProtected(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	rows, err := d.Owner.Query(ctx, `
		select c.relname::text,
		       c.relrowsecurity,
		       exists (select from pg_policy p where p.polrelid = c.oid),
		       pg_get_userbyid(c.relowner) = 'luxora_app'
		from pg_class c
		join pg_namespace n on n.oid = c.relnamespace
		where n.nspname = 'public' and c.relkind = 'r'
		  and (c.relname = 'firms' or exists (
		        select from pg_attribute a
		        where a.attrelid = c.oid and a.attname = 'firm_id' and not a.attisdropped))
		order by 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var table string
		var secured, hasPolicy, ownedByApp bool
		if err := rows.Scan(&table, &secured, &hasPolicy, &ownedByApp); err != nil {
			t.Fatal(err)
		}
		count++
		if !secured || !hasPolicy {
			t.Errorf("table %s holds firm data without row-level security: call secure_firm_table('%s') in its migration", table, table)
		}
		if ownedByApp {
			t.Errorf("table %s is owned by luxora_app, so row-level security would not apply to it", table)
		}
	}
	if count < 15 {
		t.Errorf("only %d firm tables found; the check itself looks broken", count)
	}
}

func TestProgramRefusesARoleThatBypassesSeparation(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	if err := db.CheckApplicationRole(ctx, d.App); err != nil {
		t.Errorf("the application role was refused: %v", err)
	}
	if err := db.CheckApplicationRole(ctx, d.Owner); err == nil {
		t.Error("a role that bypasses row-level security was accepted")
	}
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")

	err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error {
		return audit.Record(ctx, tx, audit.Event{
			Type: "followup.first_check", ResourceType: "daily_report", ResourceID: "2026-12-23",
			Summary: "Checked the follow-up tasks for the first time that day.",
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"update audit_events set summary = 'x'", "delete from audit_events"} {
		err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, change)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("%q: got %v, want permission denied", change, err)
		}
	}
	var actor, summary string
	if err := d.Owner.QueryRow(ctx, "select actor_type, summary from audit_events").Scan(&actor, &summary); err != nil {
		t.Fatal(err)
	}
	if actor != "system" || summary != "Checked the follow-up tasks for the first time that day." {
		t.Errorf("audit row = %q, %q", actor, summary)
	}
}

func TestLookupsBeforeAFirmIsKnown(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firmA, firmB := d.Firm(t, "Firm A"), d.Firm(t, "Firm B")
	d.User(t, firmB, "Sam@Example.com", "staff")

	firms, err := db.SystemFirms(ctx, d.App)
	if err != nil {
		t.Fatal(err)
	}
	if len(firms) != 2 {
		t.Fatalf("the scheduler sees %d firms, want 2", len(firms))
	}
	for _, f := range firms {
		if f.Timezone != "America/New_York" || f.OpensAt != "09:00" || f.ClosesAt != "19:00" || f.LastDailyRunOn != nil {
			t.Errorf("firm schedule = %+v", f)
		}
	}

	user, found, err := db.FindUserByEmail(ctx, d.App, "sam@example.com")
	if err != nil || !found || user.FirmID != firmB || user.Role != "staff" {
		t.Errorf("FindUserByEmail = %+v, %t, %v", user, found, err)
	}
	if _, found, _ := db.FindUserByEmail(ctx, d.App, "nobody@example.com"); found {
		t.Error("found a user who does not exist")
	}

	err = db.WithFirm(ctx, d.App, firmA, func(tx pgx.Tx) error {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		if firm.ID != firmA || firm.Name != "Firm A" || firm.AI.Provider != "local" || firm.AI.HasKey {
			t.Errorf("LoadFirm = %+v", firm)
		}
		if _, err := firm.Location(); err != nil {
			t.Error(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
