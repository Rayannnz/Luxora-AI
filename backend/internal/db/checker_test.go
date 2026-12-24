package db_test

import (
	"context"
	"testing"

	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
)

// SECURITY: row-level security does not apply to the owner of a table. A role that owns one is
// refused, also when it is no superuser and has no BYPASSRLS.
func TestProgramRefusesARoleThatOwnsATable(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	if _, err := d.Owner.Exec(ctx, "alter table review_items owner to luxora_app"); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckApplicationRole(ctx, d.App); err == nil {
		t.Error("a role that owns a firm table was accepted")
	}
}
