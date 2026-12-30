package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
)

// The program starts only when it knows that its role is a safe one.
func TestARoleThatCannotBeCheckedIsRefused(t *testing.T) {
	d := dbtest.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := db.CheckApplicationRole(ctx, d.App); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "db: cannot check the database role") {
		t.Errorf("got %v", err)
	}
	if err := db.CheckApplicationRole(context.Background(), d.App); err != nil {
		t.Errorf("the program's own role: %v", err)
	}
}

// One firm's row that cannot be read fails the whole list: a scheduler that got the others only
// would leave that firm without its checks, and nobody would know.
func TestAFirmThatCannotBeReadIsNotLeftOut(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	d.Firm(t, "Firm A")
	broken := d.Firm(t, "Firm B")
	if _, err := d.Owner.Exec(ctx, "alter table firms alter timezone drop not null"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Owner.Exec(ctx, "update firms set timezone = null where id = $1", broken); err != nil {
		t.Fatal(err)
	}
	if firms, err := db.SystemFirms(ctx, d.App); err == nil || firms != nil {
		t.Errorf("got %d firms, %v; want an error", len(firms), err)
	}
}
