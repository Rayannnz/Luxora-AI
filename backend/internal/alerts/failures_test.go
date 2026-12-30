package alerts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/riverqueue/river"

	"luxora/backend/internal/queue"
	"luxora/backend/internal/testkit"
)

// These tests call the workers themselves: a fault in the queue's own tables would stop River
// before it reached them.

type bench struct {
	*testkit.World
	ctx    context.Context // jobs inserted with it are queued and not worked
	deps   Deps
	log    bytes.Buffer
	posted atomic.Int32
}

func newBench(t *testing.T) *bench {
	t.Parallel()
	now := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	b := &bench{World: testkit.New(t, now)}
	b.exec(t, "update integrations set created_at = $1, updated_at = $1, last_successful_sync_at = $1", now)
	client, err := queue.New(b.DB.App, queue.Options{})
	if err != nil {
		t.Fatal(err)
	}
	b.ctx = queue.WithClient(context.Background(), client)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		b.posted.Add(1)
	}))
	t.Cleanup(server.Close)
	b.deps = Deps{Pool: b.DB.App, Clock: b.Clock, Log: slog.New(slog.NewTextHandler(&b.log, nil)), WebhookURL: server.URL + "/hook-secret"}
	return b
}

func (b *bench) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	if _, err := b.DB.Owner.Exec(context.Background(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) one(t *testing.T, query string, args ...any) (out string) {
	t.Helper()
	if err := b.DB.Owner.QueryRow(context.Background(), "select coalesce(("+query+")::text, 'null')", args...).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (b *bench) check() error {
	return (&checkWorker{Deps: b.deps}).Work(b.ctx, &river.Job[CheckArgs]{})
}

// A check that cannot look, or cannot write down what it found, fails. It never passes for a
// check that found nothing. The alert and its webhook call come together with the next one.
func TestACheckThatCannotBeMadeIsNotAQuietOne(t *testing.T) {
	refusing := func(when, table string) [2]string {
		return [2]string{`create function refuse() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$;
			create trigger refuse before ` + when + " execute function refuse()", "drop trigger refuse on " + table}
	}
	without := func(table, column string) [2]string {
		return [2]string{"alter table " + table + " rename column " + column + " to out_of_reach", "alter table " + table + " rename column out_of_reach to " + column}
	}
	for _, c := range []struct {
		name  string
		fault [2]string // what breaks it, and what restores it
	}{
		{"the firms", [2]string{"alter function system_firms() rename to out_of_reach", "alter function out_of_reach() rename to system_firms"}},
		{"the turn of two at once", [2]string{"revoke update on firms from luxora_app", "grant update on firms to luxora_app"}},
		{"the connections", without("integrations", "last_successful_sync_at")},
		{"the waiting jobs", without("river.river_job", "scheduled_at")},
		{"the failing jobs", without("river.river_job", "finalized_at")},
		{"what was reported today", without("audit_events", "metadata_redacted")},
		{"the alert", refusing("insert on audit_events for each statement", "audit_events")},
		{"the id of the alert", without("audit_events", "id")},
		{"the webhook call", refusing("insert on river.river_job for each statement", "river.river_job")},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBench(t)
			const found = "select concat_ws(' ', (select count(*) from audit_events), (select count(*) from river.river_job))"
			if err := b.check(); err != nil || b.one(t, found) != "0 0" {
				t.Fatalf("a healthy firm: %v, alerts and calls %s", err, b.one(t, found))
			}
			b.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", b.ClioID)
			b.exec(t, c.fault[0])
			for range 2 {
				var refused *pgconn.PgError
				if err := b.check(); !errors.As(err, &refused) || !strings.HasPrefix(err.Error(), "alerts: ") {
					t.Errorf("got %v, want the database's error", err)
				}
			}
			if b.log.Len() > 0 {
				t.Errorf("an alert that was not saved is in the log: %s", b.log.String())
			}
			b.exec(t, c.fault[1])
			if got := b.one(t, found); got != "0 0" {
				t.Errorf("alerts and calls after the failure: %s, want none", got)
			}
			if err := b.check(); err != nil || b.one(t, found) != "1 1" || !strings.Contains(b.log.String(), NeedsReconnecting) {
				t.Errorf("the next check: %v, alerts and calls %s, log %s", err, b.one(t, found), b.log.String())
			}
		})
	}
}

// Nothing is posted for an alert that cannot be read, and the call is tried again.
func TestAnAlertThatCannotBeReadIsNotPosted(t *testing.T) {
	b := newBench(t)
	b.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", b.ClioID)
	if err := b.check(); err != nil {
		t.Fatal(err)
	}
	b.log.Reset()
	job := &river.Job[WebhookArgs]{Args: WebhookArgs{FirmID: b.FirmID, EventID: b.one(t, "select id from audit_events")}}
	call := func() error { return (&webhookWorker{Deps: b.deps}).Work(b.ctx, job) }

	b.exec(t, "alter table audit_events rename column summary to out_of_reach")
	if err := call(); !errors.Is(err, errWebhook) || b.posted.Load() != 0 {
		t.Errorf("got %v after %d calls, want an error and none", err, b.posted.Load())
	}
	if log := b.log.String(); !strings.Contains(log, "the webhook call failed") || strings.Contains(log, "hook-secret") {
		t.Errorf("the log says %q", log)
	}
	b.exec(t, "alter table audit_events rename column out_of_reach to summary")
	if err := call(); err != nil || b.posted.Load() != 1 {
		t.Errorf("the next try: %v, %d calls", err, b.posted.Load())
	}

	// The webhook was taken out of the settings while a call still waited. The job ends quietly.
	b.deps.WebhookURL = ""
	if err := call(); err != nil || b.posted.Load() != 1 {
		t.Errorf("without a webhook: %v, %d calls, want no other", err, b.posted.Load())
	}
}
