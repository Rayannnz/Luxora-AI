package audit_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
)

func TestWhoTheAuditLogNames(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	alex := d.User(t, firm, "alex@firm.example", "administrator")
	for _, c := range []struct {
		name  string
		event audit.Event
		want  string
	}{
		{"a person", audit.Event{ActorID: alex, ActorName: "Alex Morgan", Type: "approval.approved", ResourceType: "review_item", ResourceID: "R-7", Summary: "Approved."},
			"user|" + alex + "|Alex Morgan|approval.approved|review_item|R-7|Approved.|{}"},
		{"the system", audit.Event{Type: "gmail.create_draft", Metadata: map[string]any{"attempts": 2, "target": "t-1"}},
			`system|-|System|gmail.create_draft||||{"target": "t-1", "attempts": 2}`},
		// A name without a user is nobody we know: it must not look like a person's act.
		{"a name with no user", audit.Event{ActorName: "Alex Morgan", Type: "x.y"}, "system|-|System|x.y||||{}"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error { return audit.Record(ctx, tx, c.event) }); err != nil {
				t.Fatal(err)
			}
			var got string
			if err := d.Owner.QueryRow(ctx, `select concat_ws('|', actor_type, coalesce(actor_id::text, '-'), actor_name, event_type, resource_type, resource_id, summary, metadata_redacted)
				from audit_events where firm_id = $1 and event_type = $2`, firm, c.event.Type).Scan(&got); err != nil || got != c.want {
				t.Errorf("got  %s, %v\nwant %s", got, err, c.want)
			}
		})
	}
}

// A record exists exactly when the change it describes does.
func TestARecordGoesWithItsChange(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	failure := errors.New("the change was refused")
	err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, audit.Event{Type: "x.y"}); err != nil {
			t.Error(err)
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Error(err)
	}
	for name, event := range map[string]audit.Event{
		"no type":                      {Summary: "Something happened."},
		"facts that cannot be written": {Type: "x.y", Metadata: map[string]any{"f": func() {}}},
	} {
		if err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error { return audit.Record(ctx, tx, event) }); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Without a firm there is no log to write to.
	if err := pgx.BeginFunc(ctx, d.App, func(tx pgx.Tx) error { return audit.Record(ctx, tx, audit.Event{Type: "x.y"}) }); err == nil {
		t.Error("a record of no firm was accepted")
	}
	var n int
	if err := d.Owner.QueryRow(ctx, "select count(*) from audit_events").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d records, %v; want none", n, err)
	}
}
