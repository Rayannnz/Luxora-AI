package seed_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/seed"
)

func TestDevSeedsOneFirmOnce(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)

	firmID, err := seed.Dev(ctx, d.Owner)
	if err != nil {
		t.Fatal(err)
	}
	again, err := seed.Dev(ctx, d.Owner)
	if err != nil || again != firmID {
		t.Fatalf("seeding twice: %q then %q, %v", firmID, again, err)
	}

	// Read it back the way the program does: as the application role, inside the firm.
	err = db.WithFirm(ctx, d.App, firmID, func(tx pgx.Tx) error {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		if firm.SignOffLine == "" || firm.OpensAt != "09:00" || firm.ClosesAt != "19:00" || len(firm.WorkingDays) != 5 {
			t.Errorf("firm settings = %+v", firm)
		}
		if firm.CustomFieldNames["dead"] != "DEAD" || len(firm.AttorneyRoles) != 2 {
			t.Errorf("Clio names = %v, %v", firm.CustomFieldNames, firm.AttorneyRoles)
		}

		counts := map[string]int{}
		for table, want := range map[string]int{"users": 5, "integrations": 4, "gmail_labels": 2, "instruction_versions": 3} {
			var n int
			if err := tx.QueryRow(ctx, "select count(*) from "+table).Scan(&n); err != nil {
				return err
			}
			counts[table] = n
			if n != want {
				t.Errorf("%s: %d rows, want %d", table, n, want)
			}
		}

		var active, reminderMailboxes int
		if err := tx.QueryRow(ctx, "select count(*) from instruction_versions where active").Scan(&active); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "select count(*) from integrations where sends_reminders").Scan(&reminderMailboxes); err != nil {
			return err
		}
		var asked int
		if err := tx.QueryRow(ctx, "select count(*) from users where joined_at is null").Scan(&asked); err != nil || asked != 0 {
			t.Errorf("%d sample users must confirm the firm first, %v", asked, err)
		}
		if active != 1 || reminderMailboxes != 1 {
			t.Errorf("active instruction versions = %d, reminder mailboxes = %d; want 1 and 1", active, reminderMailboxes)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
