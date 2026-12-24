package alerts_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/alerts"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/testkit"
)

// Saturday, 3:00 AM in New York: alerts do not wait for business hours.
var night = time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)

const private = "PRIVATE subject line and token ya29.secret"

type site struct {
	*testkit.World
	ctx context.Context

	mu     sync.Mutex
	log    bytes.Buffer
	bodies []string
	fail   int // how many webhook calls get an error first
}

func (s *site) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.Write(p)
}

func (s *site) posted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

// newSite is a firm with a webhook that answers, with none, or with one at the address given.
func newSite(t *testing.T, webhook bool, address ...string) *site {
	t.Parallel()
	s := &site{World: testkit.New(t, night)}
	s.exec(t, "update integrations set created_at = $1, updated_at = $1, last_successful_sync_at = $1", night.Add(-time.Minute))
	deps := alerts.Deps{Pool: s.DB.App, Clock: s.Clock, Log: slog.New(slog.NewTextHandler(s, nil))}
	if webhook {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.bodies = append(s.bodies, string(body))
			if len(s.bodies) <= s.fail {
				w.WriteHeader(http.StatusBadGateway)
			}
		}))
		t.Cleanup(server.Close)
		deps.WebhookURL = server.URL + "/hook-secret"
	}
	if len(address) > 0 {
		deps.WebhookURL = address[0]
	}
	workers := river.NewWorkers()
	if err := alerts.Register(workers, deps); err != nil {
		t.Fatal(err)
	}
	s.ctx = s.StartWorkers(t, workers)
	return s
}

func (s *site) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := s.DB.Owner.Exec(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (s *site) count(t *testing.T, query string, args ...any) (n int) {
	t.Helper()
	if err := s.DB.Owner.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (s *site) check(t *testing.T) {
	t.Helper()
	s.InFirm(t, func(tx pgx.Tx) error {
		_, err := queue.Insert(s.ctx, tx, alerts.CheckArgs{}, nil)
		return err
	})
	s.WaitForJobs(t)
	if n := s.Jobs(t, "alerts_check", "discarded"); n != 0 {
		t.Fatalf("%d checks failed", n)
	}
}

// job puts a job of a feature in the queue, on a queue name no worker here serves.
func (s *site) job(t *testing.T, kind, args, state, scheduledAt string, failures int) {
	t.Helper()
	s.exec(t, `insert into river.river_job (kind, args, state, queue, max_attempts, attempt, scheduled_at, finalized_at, errors)
		values ($1, $2::jsonb, $3::river.river_job_state, 'elsewhere', 25, 1, now() + $4::interval,
			case when $3 in ('discarded', 'cancelled', 'completed') then now() end,
			array_fill(jsonb_build_object('error', $6::text), array[$5::int]))`,
		kind, args, state, scheduledAt, failures, private)
}

func TestEachConditionIsReportedOncePerDay(t *testing.T) {
	for name, c := range map[string]struct {
		kind, resource string
		arrange        func(t *testing.T, s *site)
	}{
		"needs reconnecting": {alerts.NeedsReconnecting, "", func(t *testing.T, s *site) {
			s.exec(t, "update integrations set status = 'needs_reconnecting', status_note = $2 where id = $1", s.ClioID, private)
		}},
		"mailbox not checked": {alerts.MailboxNotChecked, "", func(t *testing.T, s *site) {
			s.exec(t, "update integrations set last_successful_sync_at = $2, updated_at = $2 where id = $1", s.MailboxID, night.Add(-31*time.Minute))
		}},
		"queue backlog": {alerts.QueueBacklog, "elsewhere", func(t *testing.T, s *site) {
			s.job(t, "gmail_check", `{"firm_id":"`+s.FirmID+`","note":"`+private+`"}`, "available", "-16 minutes", 0)
		}},
		"a job gave up": {alerts.JobsFailing, "followup_group", func(t *testing.T, s *site) {
			s.job(t, "followup_group", `{"firm_id":"`+s.FirmID+`"}`, "discarded", "0", 5)
		}},
		"a job keeps trying": {alerts.JobsFailing, "gmail_check", func(t *testing.T, s *site) {
			s.job(t, "gmail_check", `{"firm_id":"`+s.FirmID+`"}`, "retryable", "1 hour", 4)
		}},
		"the scheduler fails": {alerts.ProgramJobsFailing, "sync_tick", func(t *testing.T, s *site) {
			s.job(t, "sync_tick", `{}`, "retryable", "1 hour", 4)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, true)
			c.arrange(t, s)
			alerted := func(want int) {
				t.Helper()
				if n := s.count(t, "select count(*) from audit_events where event_type = $1 and ($2 = '' or resource_id = $2)", c.kind, c.resource); n != want {
					t.Errorf("%d audit records, want %d", n, want)
				}
				if n := s.count(t, "select count(*) from audit_events"); n != want {
					t.Errorf("%d audit records of any kind, want %d", n, want)
				}
				if posts := s.posted(); len(posts) != want {
					t.Errorf("%d webhook calls, want %d: %v", len(posts), want, posts)
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				if n := strings.Count(s.log.String(), "level=ERROR msg=alert"); n != want {
					t.Errorf("%d error lines, want %d", n, want)
				}
			}
			// WaitForJobs would wait for the job that is stuck on purpose.
			settle := func() {
				t.Helper()
				if name != "queue backlog" {
					s.check(t)
					return
				}
				s.checkWithBacklog(t)
			}
			settle()
			alerted(1)
			s.Clock.Advance(5 * time.Minute)
			settle()
			alerted(1)
			s.Clock.Advance(24 * time.Hour)
			s.exec(t, "update integrations set last_successful_sync_at = $1 where last_successful_sync_at = $2", s.Clock.Now(), night.Add(-time.Minute))
			settle()
			alerted(2)

			for _, text := range append(s.posted(), s.log.String()) {
				for _, secret := range []string{"PRIVATE", "ya29", "hook-secret"} {
					if strings.Contains(text, secret) {
						t.Errorf("%q is in %s", secret, text)
					}
				}
			}
			body := s.posted()[0]
			if !strings.Contains(body, `"type":"`+c.kind+`"`) || !strings.Contains(body, `"text":"`) ||
				strings.Contains(body, s.FirmID) != (c.kind != alerts.ProgramJobsFailing) {
				t.Errorf("webhook body: %s", body)
			}
		})
	}
}

// checkWithBacklog waits for the check and its webhook call, but not for the stuck job.
func (s *site) checkWithBacklog(t *testing.T) {
	t.Helper()
	before := s.Jobs(t, "alerts_check", "completed")
	s.InFirm(t, func(tx pgx.Tx) error {
		_, err := queue.Insert(s.ctx, tx, alerts.CheckArgs{}, nil)
		return err
	})
	deadline := time.Now().Add(30 * time.Second)
	for s.Jobs(t, "alerts_check", "completed") == before ||
		s.count(t, "select count(*) from river.river_job where kind = 'alert_webhook' and state <> 'completed'") > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the check did not finish")
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestAHealthyFirmGetsNoAlert(t *testing.T) {
	s := newSite(t, true)
	// Late, but connected again a minute ago.
	s.exec(t, "update integrations set last_successful_sync_at = $1", night.Add(-48*time.Hour))
	// Not connected, so nothing is expected of it.
	s.exec(t, "insert into integrations (firm_id, provider, name, created_at, updated_at) values ($1, 'gmail', 'General', $2, $2)", s.FirmID, night.Add(-48*time.Hour))
	s.job(t, "gmail_check", `{"firm_id":"`+s.FirmID+`"}`, "retryable", "1 minute", 3)
	s.job(t, "gmail_check", `{"firm_id":"`+s.FirmID+`"}`, "scheduled", "1 hour", 0)
	// Another firm's trouble is not this firm's.
	other := s.DB.Firm(t, "Other")
	s.job(t, "gmail_check", `{"firm_id":"`+other+`"}`, "discarded", "0", 5)
	s.check(t)
	if n := s.count(t, "select count(*) from audit_events where firm_id = $1", s.FirmID); n != 0 {
		t.Errorf("%d alerts", n)
	}
	if n := s.count(t, "select count(*) from audit_events where firm_id = $1", other); n != 1 {
		t.Errorf("%d alerts for the other firm", n)
	}
}

func TestProgramAlertIsPostedOnceForAllFirms(t *testing.T) {
	s := newSite(t, true)
	s.DB.Firm(t, "Other")
	s.job(t, "sync_tick", `{}`, "discarded", "0", 5)
	s.check(t)
	if n := s.count(t, "select count(*) from audit_events"); n != 2 || len(s.posted()) != 1 {
		t.Errorf("%d audit records, %d webhook calls", n, len(s.posted()))
	}
}

func TestAlertWithoutAWebhook(t *testing.T) {
	s := newSite(t, false)
	s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", s.ClioID)
	s.check(t)
	if n := s.count(t, "select count(*) from audit_events"); n != 1 || s.count(t, "select count(*) from river.river_job where kind = 'alert_webhook'") != 0 {
		t.Errorf("%d audit records, or a webhook job", n)
	}
}

func TestWebhookThatFailsIsTriedAgain(t *testing.T) {
	s := newSite(t, true)
	s.fail = 1
	s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", s.ClioID)
	s.check(t)
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
	if n := len(s.posted()); n != 2 || s.Jobs(t, "alert_webhook", "completed") != 1 {
		t.Errorf("%d calls", n)
	}
	if n := s.count(t, "select count(*) from river.river_job where errors::text like '%hook-secret%'"); n != 0 {
		t.Error("the webhook address is in a job's error")
	}
}

// A firm's administrator reads the errors of failed jobs. The address is not theirs to know.
func TestAFailedWebhookDoesNotSayWhereItIs(t *testing.T) {
	answersOddly := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://[bad"+r.URL.RequestURI())
		w.WriteHeader(http.StatusFound)
	}))
	defer answersOddly.Close()
	for name, base := range map[string]string{"nothing listens": "http://127.0.0.1:1", "no such host": "http://hooks.invalid", "a strange answer": answersOddly.URL} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, false, base+"/hook-secret?key=query-secret")
			s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", s.ClioID)
			s.check(t)
			var text string
			if err := s.DB.Owner.QueryRow(context.Background(),
				"select errors::text from river.river_job where kind = 'alert_webhook' and cardinality(errors) > 0").Scan(&text); err != nil {
				t.Fatal(err)
			}
			for _, part := range []string{"127.0.0.1", "hooks", "invalid", "dial", "secret"} {
				if strings.Contains(text, part) {
					t.Errorf("%q is in the job's error: %s", part, text)
				}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if log := s.log.String(); !strings.Contains(log, "the webhook call failed") || strings.Contains(log, "secret") {
				t.Errorf("the log must have the reason and no secret: %s", log)
			}
		})
	}
}

func TestWebhookAddressIsChecked(t *testing.T) {
	for _, address := range []string{"example.com/hook", "ftp://example.com", "https://"} {
		if err := alerts.Register(river.NewWorkers(), alerts.Deps{WebhookURL: address}); err == nil || strings.Contains(err.Error(), "example.com") {
			t.Errorf("%q: %v", address, err)
		}
	}
}
