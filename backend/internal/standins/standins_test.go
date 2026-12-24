package standins_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/app"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/review"
	"luxora/backend/internal/seed"
	"luxora/backend/internal/standins"
	firmsync "luxora/backend/internal/sync"
	"luxora/backend/internal/testkit"
)

// The demo as it runs: the sample firm, the stand-ins over HTTP, the scheduler, the follow-up
// monitor and an approval, on two days in a row and across a restart of the stand-ins.
func TestEveryPartOfTheReportOnAnyDay(t *testing.T) {
	for name, at := range map[string]time.Time{
		"a weekday":               time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC),
		"Saturday night":          time.Date(2027, 2, 27, 8, 30, 0, 0, time.UTC),
		"just after the new year": time.Date(2027, 1, 1, 5, 0, 30, 0, time.UTC),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			w := testkit.New(t, at)
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := w.DB.Owner.Exec(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec("delete from firms") // only the sample firm uses these stand-ins

			loc, err := time.LoadLocation("America/New_York")
			if err != nil {
				t.Fatal(err)
			}
			servers := standins.New(w.Clock, loc)
			var handler atomic.Value
			handler.Store(servers.Handler())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.Load().(http.Handler).ServeHTTP(w, r)
			}))
			defer server.Close()
			firmID, timezone, err := seed.Demo(ctx, w.DB.Owner, server.URL+"/v1")
			if err != nil || timezone != loc.String() {
				t.Fatalf("timezone %q: %v", timezone, err)
			}
			w.FirmID = firmID
			conns, err := connect.StandIns(ctx, connect.Connectors{}, server.URL, server.URL, w.Clock)
			if err != nil {
				t.Fatal(err)
			}
			conns.AI = w.Connectors.AI

			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			// The program's own wiring, so this is the demo as the worker really runs it.
			workers := river.NewWorkers()
			if _, err := app.Workers(workers, app.Deps{Pool: w.DB.App, Connectors: conns, Clock: w.Clock, Log: log}); err != nil {
				t.Fatal(err)
			}
			jobs := w.StartWorkers(t, workers)

			day := func() core.DailyReport {
				t.Helper()
				today := core.On(w.Clock.Now(), loc)
				w.InFirm(t, func(tx pgx.Tx) error {
					_, err := queue.Insert(jobs, tx, firmsync.TickArgs{}, nil)
					return err
				})
				var r core.DailyReport
				for range 30 {
					w.WaitForJobs(t)
					var status string
					var body []byte
					if err := w.DB.Owner.QueryRow(ctx, "select status, report from daily_runs where run_date = $1", today).Scan(&status, &body); err != nil {
						t.Fatal(err)
					}
					if status == "completed" {
						if err := json.Unmarshal(body, &r); err != nil {
							t.Fatal(err)
						}
						break
					}
					w.RunWaitingJobsNow(t)
				}
				kinds := []string{}
				for _, e := range r.Exceptions {
					kinds = append(kinds, e.Kind)
				}
				slices.Sort(kinds)
				if len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 || len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction ||
					len(r.StaffEngaged) != 1 || len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" ||
					!slices.Equal(kinds, []string{"excluded_matter", "person_unclear"}) || len(r.Errors) != 0 ||
					r.Counts != (core.ReportCounts{TasksRetrieved: 7, FollowUpsKept: 5, FollowUpsSkipped: 1}) {
					t.Fatalf("report of %s: %+v", today, r)
				}
				return r
			}

			first := day()
			w.Clock.Advance(24 * time.Hour)
			second := day()
			// One reminder a day. The second day's incoming mail is new to the mailbox check, so
			// the reply workflow drafts an answer to it as well: every draft is in the ledger.
			count := func(query string) (n int) {
				t.Helper()
				if err := w.DB.Owner.QueryRow(ctx, query).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			reminders := count("select count(*) from audit_events where event_type = 'gmail.create_draft' and summary like 'Drafted a follow-up reminder%'")
			drafted := count("select count(*) from action_executions where action_type = 'gmail.create_draft' and execution_status = 'succeeded'")
			if first.CallTasks[0].ReviewID == second.CallTasks[0].ReviewID || reminders != 2 || len(servers.Mailbox.Drafts()) != drafted {
				t.Errorf("the second day: %d reminders, %d drafts in the mailbox, %d in the ledger", reminders, len(servers.Mailbox.Drafts()), drafted)
			}

			// Approve both proposals, yesterday's too, each twice.
			var admin core.User
			if err := w.DB.Owner.QueryRow(ctx, "select id::text, name, email, role from users where email = 'alex.morgan@example.com'").
				Scan(&admin.ID, &admin.Name, &admin.Email, &admin.Role); err != nil {
				t.Fatal(err)
			}
			admin.FirmID = firmID
			rows, err := w.DB.Owner.Query(ctx, "select number from review_items where kind = 'clio_change'")
			if err != nil {
				t.Fatal(err)
			}
			numbers, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil || len(numbers) != 2 {
				t.Fatalf("proposals %v, %v", numbers, err)
			}
			for _, number := range numbers {
				for _, want := range []error{nil, review.ErrAlreadyDecided} {
					err := db.WithFirm(jobs, w.DB.App, firmID, func(tx pgx.Tx) error {
						return review.Decide(jobs, tx, review.Decision{Number: number, User: admin, Action: review.ActionApprove, Now: w.Clock.Now()})
					})
					if !errors.Is(err, want) {
						t.Errorf("approving %d: %v, want %v", number, err, want)
					}
				}
			}
			w.WaitForJobs(t)
			if n := len(servers.Clio.CreatedTasks()); n != 2 {
				t.Errorf("%d tasks in the stand-in Clio, want 2", n)
			}

			// A restart: the mailbox check goes on from the saved position, and the next day is complete.
			w.Clock.Advance(24 * time.Hour)
			servers = standins.New(w.Clock, loc)
			handler.Store(servers.Handler())
			day()
			if n := w.Jobs(t, "gmail_check", "completed"); n < 3 || w.Jobs(t, "gmail_check", "discarded")+w.Jobs(t, "gmail_check", "retryable") != 0 {
				t.Errorf("%d mailbox checks completed", n)
			}

			// The demo's switch: the Harlow attorney answers before staff have sent today's
			// reminder. The mailbox check finds the message, the monitor takes the reminder
			// back and reports the answer, and the reply workflow drafts one.
			before := len(servers.Mailbox.Drafts())
			answer, err := http.Post(server.URL+"/demo/reply", "", nil)
			if err != nil || answer.StatusCode != http.StatusOK {
				t.Fatalf("the demo's reply: %v", err)
			}
			answer.Body.Close()
			w.Clock.Advance(2 * time.Minute)
			w.InFirm(t, func(tx pgx.Tx) error {
				_, err := queue.Insert(jobs, tx, firmsync.TickArgs{}, nil)
				return err
			})
			var r core.DailyReport
			for range 30 {
				w.WaitForJobs(t)
				var body []byte
				if err := w.DB.Owner.QueryRow(ctx, "select report from daily_runs where run_date = $1", core.On(w.Clock.Now(), loc)).Scan(&body); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(body, &r); err != nil {
					t.Fatal(err)
				}
				if len(r.Responses) == 2 && r.Checking == 0 && w.Jobs(t, "email_reply", "completed") > 0 {
					break
				}
				w.RunWaitingJobsNow(t)
			}
			if len(r.Responses) != 2 || len(r.Reminders) != 0 || count("select count(*) from audit_events where event_type = 'gmail.delete_draft'") != 1 {
				t.Errorf("after the reply: %+v", r)
			}
			// One draft went (the reminder) and one came (the answer to the reply).
			if n := len(servers.Mailbox.Drafts()); n != before {
				var said []string
				rows, _ := w.DB.Owner.Query(ctx, "select kind || ': ' || title || ' / ' || reason from review_items order by number desc limit 3")
				said, _ = pgx.CollectRows(rows, pgx.RowTo[string])
				var status string
				_ = w.DB.Owner.QueryRow(ctx, "select processing_status from email_messages order by created_at desc limit 1").Scan(&status)
				t.Errorf("%d drafts after the reply, %d before; the email is %s; last items: %q", n, before, status, said)
			}
		})
	}
}
