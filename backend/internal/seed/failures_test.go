package seed_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/seed"
)

type fault struct{ name, breaks, restores string }

func refusing(name, events, table string) fault {
	return fault{name, `create or replace function refuse() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$;
		create trigger refuse before ` + events + " on " + table + " for each statement execute function refuse()", "drop trigger refuse on " + table}
}

const seeded = `select concat_ws(' ', (select count(*) from firms), (select count(*) from users), (select count(*) from integrations),
	(select count(*) from instruction_versions), (select count(*) from gmail_labels))`

// A sample firm that cannot be added whole is not added: the next start would take the half of it
// that is there for the firm. And a demo that could not be set up says so.
func TestASampleFirmIsAddedWholeOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	add := func(t *testing.T, f fault, says string, run func() error) {
		t.Helper()
		exec(t, d, f.breaks)
		err := run()
		exec(t, d, f.restores)
		var refused *pgconn.PgError
		if !errors.As(err, &refused) || refused.Code == "25P02" || !strings.HasPrefix(err.Error(), says) {
			t.Errorf("%s: %v, want the database's error after %q", f.name, err, says)
		}
	}
	dev := func() error { _, err := seed.Dev(ctx, d.Owner); return err }
	demo := func() error { _, _, err := seed.Demo(ctx, d.Owner, "http://standins.example/v1"); return err }

	missing := fault{"looking for the firm", "alter table firms rename column name to out_of_reach", "alter table firms rename column out_of_reach to name"}
	for _, f := range []fault{missing, refusing("the firm", "insert", "firms"), refusing("a user", "insert", "users"), refusing("the instructions", "insert", "instruction_versions"),
		refusing("a connection", "insert", "integrations"), refusing("a label", "insert", "gmail_labels")} {
		for _, run := range []func() error{dev, demo} {
			add(t, f, "seed: ", run)
			if got := one(t, d, seeded); got != "0 0 0 0 0" {
				t.Fatalf("%s: half a firm was left: %s", f.name, got)
			}
		}
	}

	if err := dev(); err != nil {
		t.Fatal(err)
	}
	before := one(t, d, hours)
	for _, f := range []fault{refusing("the demo's settings", "update", "firms"), refusing("the last checks", "update", "integrations"), refusing("the labels", "delete", "gmail_labels"),
		refusing("the contact lists", "insert", "watched_contacts")} {
		add(t, f, "seed: demo: ", demo)
		if got := one(t, d, hours); got != before {
			t.Errorf("%s: half of the demo was set up: %s", f.name, got)
		}
	}
	if err := demo(); err != nil {
		t.Fatal(err)
	}
	if got := one(t, d, hours); got != "00:00 23:59 7 local http://standins.example/v1 stand-in" {
		t.Errorf("the next start: %s", got)
	}
}

// The trial's firm is added first and set up afterwards. A start that fails in between leaves a
// firm that the next start finishes.
func TestATrialThatFailsIsFinishedByTheNextStart(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	start := func() error {
		_, _, err := seed.Trial(ctx, d.Owner, "owner@example.com", "http://standins.example/v1")
		return err
	}
	const connected = "select count(*) from integrations where status = 'connected'"
	for _, f := range []fault{
		refusing("the instructions", "insert", "instruction_versions"),
		refusing("the settings", "update", "firms"),
		refusing("the stand-in Clio", "update", "integrations"),
		{"the administrator", "alter table users rename column email to out_of_reach", "alter table users rename column out_of_reach to email"},
	} {
		exec(t, d, f.breaks)
		err := start()
		exec(t, d, f.restores)
		var refused *pgconn.PgError
		if !errors.As(err, &refused) || !strings.HasPrefix(err.Error(), "seed: trial: ") {
			t.Errorf("%s: %v, want the database's error", f.name, err)
		}
		if got := one(t, d, "select concat_ws(' ', (select count(*) from firms), (select count(*) from instruction_versions), ("+connected+"))"); got != "1 0 0" {
			t.Errorf("%s: firms, instructions and connections %s, want 1 0 0", f.name, got)
		}
	}
	if err := start(); err != nil {
		t.Fatal(err)
	}
	if got := one(t, d, hours) + " " + one(t, d, users) + " " + one(t, d, connected); got != "00:00 23:59 7 local http://standins.example/v1 stand-in owner@example.com administrator 1" {
		t.Errorf("the next start: %s", got)
	}
}
