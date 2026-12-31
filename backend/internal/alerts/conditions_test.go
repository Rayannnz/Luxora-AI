package alerts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"luxora/backend/internal/alerts"
)

// kinds lists the firm's alerts as "type resource", without the common prefix.
func (s *site) kinds(t *testing.T) string {
	t.Helper()
	var out string
	if err := s.DB.Owner.QueryRow(context.Background(), `select coalesce(string_agg(substr(event_type, 7) ||
		case when resource_type = 'integration' then '' else ' ' || resource_id end, ', ' order by event_type, resource_id), '')
		from audit_events where firm_id = $1`, s.FirmID).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// The limits of the package comment, each from both sides: a warning that comes too early is
// soon ignored, and one that never comes is no use.
func TestWhereEachAlertBegins(t *testing.T) {
	job := func(kind, state string, failures int, scheduled, finalized string) func(*testing.T, *site) {
		return func(t *testing.T, s *site) {
			s.job(t, kind, `{"firm_id":"`+s.FirmID+`"}`, state, scheduled, failures)
			if finalized != "" {
				s.exec(t, "update river.river_job set finalized_at = now() + $1::interval where finalized_at is not null", finalized)
			}
		}
	}
	checked := func(ago time.Duration, poll int, provider string) func(*testing.T, *site) {
		return func(t *testing.T, s *site) {
			s.exec(t, "update firms set gmail_poll_seconds = $1", poll)
			s.exec(t, "update integrations set last_successful_sync_at = $1, updated_at = $1 where provider = $2", night.Add(-ago), provider)
		}
	}
	for _, c := range []struct {
		name    string
		arrange func(*testing.T, *site)
		want    string
	}{
		{"a mailbox checked 29 minutes ago", checked(29*time.Minute, 60, "gmail"), ""},
		{"a mailbox checked 30 minutes ago", checked(30*time.Minute, 60, "gmail"), "mailbox_not_checked"},
		// A firm that has its mailbox checked once an hour misses three checks first.
		{"an hourly mailbox, just under three hours", checked(179*time.Minute, 3600, "gmail"), ""},
		{"an hourly mailbox, three hours", checked(180*time.Minute, 3600, "gmail"), "mailbox_not_checked"},
		// Clio is not read at night or at the weekend.
		{"Clio read on Friday evening", checked(30*time.Hour, 60, "clio"), ""},
		{"jobs that wait 14 minutes", job("email_reply", "available", 0, "-14 minutes", ""), ""},
		{"jobs that wait 16 minutes", job("email_reply", "available", 0, "-16 minutes", ""), "queue_backlog elsewhere"},
		// Work put off on purpose, for the firm's opening for example, is no backlog. The queue makes
		// such a job available within seconds of its time, so here it is held as it is.
		{"a job put off long ago", func(t *testing.T, s *site) {
			s.exec(t, `create function hold() returns trigger language plpgsql as $$ begin return null; end $$`)
			s.exec(t, "create trigger hold before update on river.river_job for each row when (old.queue = 'elsewhere') execute function hold()")
			job("email_reply", "scheduled", 0, "-16 minutes", "")(t, s)
		}, ""},
		{"a job that gave up 59 minutes ago", job("email_reply", "discarded", 1, "0", "-59 minutes"), "jobs_failing email_reply"},
		{"a job that gave up 61 minutes ago", job("email_reply", "discarded", 1, "0", "-61 minutes"), ""},
		{"a job that was cancelled after an error", job("email_reply", "cancelled", 1, "0", ""), "jobs_failing email_reply"},
		{"a job that a person cancelled", job("email_reply", "cancelled", 0, "0", ""), ""},
		{"a job that failed and then worked", job("email_reply", "completed", 6, "0", ""), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSite(t, false)
			c.arrange(t, s)
			s.checkWithBacklog(t)
			if got := s.kinds(t); got != c.want {
				t.Errorf("alerts %q, want %q", got, c.want)
			}
		})
	}
}

// Once per condition per day means the firm's day, and each connection is a condition of its own.
func TestTheDayOfAnAlertIsTheFirms(t *testing.T) {
	s := newSite(t, true)
	s.exec(t, "update integrations set status = 'needs_reconnecting'")
	at := func(moment string) {
		t.Helper()
		to, err := time.Parse(time.RFC3339, moment)
		if err != nil {
			t.Fatal(err)
		}
		s.Clock.Advance(to.Sub(s.Clock.Now()))
		s.check(t)
	}
	wantDays := func(when string, want ...string) {
		t.Helper()
		days := map[string]int{}
		for _, body := range s.posted() {
			var post struct{ Day string }
			if err := json.Unmarshal([]byte(body), &post); err != nil {
				t.Fatal(err)
			}
			days[post.Day]++
		}
		expected := map[string]int{}
		for _, day := range want {
			expected[day] = 2 // Gmail and Clio
		}
		if fmt.Sprint(days) != fmt.Sprint(expected) {
			t.Errorf("%s: calls by day %v, want %v", when, days, expected)
		}
	}
	at("2026-12-26T23:50:00Z")
	wantDays("Saturday, 6:50 PM", "2026-12-26")
	at("2026-12-27T00:10:00Z")
	wantDays("Sunday in UTC, still Saturday at the firm", "2026-12-26")
	at("2026-12-27T04:59:00Z")
	wantDays("a minute before the firm's midnight", "2026-12-26")
	at("2026-12-27T05:00:00Z")
	wantDays("the firm's midnight", "2026-12-26", "2026-12-27")

	// Both work again: the next day is quiet.
	s.exec(t, "update integrations set status = 'connected', updated_at = $1, last_successful_sync_at = $1", s.Clock.Now().Add(24*time.Hour))
	at("2026-12-28T05:00:00Z")
	wantDays("after both were connected again", "2026-12-26", "2026-12-27")
}

// What the administrator reads says which connection it is and what to do.
func TestWhatAnAlertSays(t *testing.T) {
	s := newSite(t, true)
	s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", s.ClioID)
	s.exec(t, "update integrations set last_successful_sync_at = $2, updated_at = $2 where id = $1", s.MailboxID, night.Add(-3*time.Hour))
	s.job(t, "email_reply", `{"firm_id":"`+s.FirmID+`"}`, "discarded", "0", 1)
	s.job(t, "email_reply", `{"firm_id":"`+s.FirmID+`"}`, "retryable", "1 hour", 5)
	s.check(t)
	for kind, parts := range map[string][]string{
		alerts.NeedsReconnecting: {`Clio connection "Clio"`, "Connections page"},
		alerts.MailboxNotChecked: {`"Closings mailbox"`, "3 hours"},
		alerts.JobsFailing:       {`"email_reply"`, "2 now", "Failed jobs page"},
	} {
		var summary, resource string
		if err := s.DB.Owner.QueryRow(context.Background(), "select summary, resource_type || ' ' || actor_type from audit_events where event_type = $1", kind).Scan(&summary, &resource); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		for _, part := range parts {
			if !strings.Contains(summary, part) {
				t.Errorf("%s says %q, without %q", kind, summary, part)
			}
		}
		// The same words go to the webhook, with the fields that .env.example names.
		found := false
		for _, body := range s.posted() {
			var post map[string]string
			if err := json.Unmarshal([]byte(body), &post); err != nil {
				t.Fatal(err)
			}
			if post["type"] == kind {
				found = post["text"] == summary && post["firm_id"] == s.FirmID && post["day"] == "2026-12-26" && len(post) == 4
			}
		}
		if !found {
			t.Errorf("%s: no webhook call with its text, firm and day in %v", kind, s.posted())
		}
	}
}

// A firm whose timezone is wrong needs its alerts more than most, and does not keep the others'
// from them.
func TestAFirmWithBadSettingsStillGetsAlerts(t *testing.T) {
	s := newSite(t, false)
	other := s.DB.Firm(t, "Other")
	s.exec(t, "update firms set timezone = 'Nowhere/Land' where id = $1", s.FirmID)
	s.exec(t, "insert into integrations (firm_id, provider, name, status) values ($1, 'clio', 'Clio', 'needs_reconnecting')", other)
	s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", s.ClioID)
	s.check(t)
	if n := s.count(t, "select count(distinct firm_id) from audit_events where event_type = $1", alerts.NeedsReconnecting); n != 2 {
		t.Errorf("%d firms were told, want 2", n)
	}
}

// Following a redirect would turn the alert into a request that says nothing.
func TestAWebhookThatHasMovedIsAFailure(t *testing.T) {
	var followed atomic.Bool
	moved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/new" {
			followed.Store(true)
			return
		}
		http.Redirect(w, r, "/new", http.StatusFound)
	}))
	defer moved.Close()
	s := newSite(t, false, moved.URL+"/old")
	s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", s.ClioID)
	s.check(t)
	if followed.Load() || s.Jobs(t, "alert_webhook", "retryable") != 1 {
		t.Errorf("followed: %t; want the call to fail and be tried again", followed.Load())
	}
	// The alert itself is safe in the audit log.
	if got := s.kinds(t); got != "needs_reconnecting" {
		t.Errorf("audit log: %q", got)
	}
}
