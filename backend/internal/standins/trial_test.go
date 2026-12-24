package standins_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/app"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/seed"
	"luxora/backend/internal/standins"
	firmsync "luxora/backend/internal/sync"
	"luxora/backend/internal/testkit"
)

// A trial as it runs: the trial firm, the stand-in Clio and AI over HTTP, and the test's mailbox
// in the place of the real one. The firm asked two days ago, so the monitor drafts a reminder in
// that conversation. Then the person answers: the reminder is taken back and an answer drafted.
func TestTrialWithARealMailbox(t *testing.T) {
	ctx := context.Background()
	w := testkit.New(t, time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC))
	one := func(into any, query string, args ...any) {
		t.Helper()
		if err := w.DB.Owner.QueryRow(ctx, query, args...).Scan(into); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.DB.Owner.Exec(ctx, "delete from firms"); err != nil { // only the trial firm uses these stand-ins
		t.Fatal(err)
	}
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	dana := core.Address{Name: "Dana Reyes", Email: "dana.reyes@reyes-law.example"}
	server := httptest.NewServer(standins.Trial(w.Clock, loc, dana.Email))
	defer server.Close()

	firmID, timezone, err := seed.Trial(ctx, w.DB.Owner, "first.owner@example.com", server.URL+"/v1")
	if err != nil || timezone != loc.String() {
		t.Fatalf("timezone %q: %v", timezone, err)
	}
	// Started again with a corrected address: the same firm, and that person can sign in too.
	again, _, err := seed.Trial(ctx, w.DB.Owner, "owner@example.com", server.URL+"/v1")
	var admins, connected int
	one(&admins, "select count(*) from users where firm_id = $1 and role = 'administrator' and joined_at is null", firmID)
	one(&connected, "select count(*) from integrations where firm_id = $1 and status = 'connected'", firmID)
	if err != nil || again != firmID || admins != 2 || connected != 1 {
		t.Fatalf("the trial firm: %v, %d administrators, %d connections connected (Clio only)", err, admins, connected)
	}

	// What the administrator does on the Connections page: connect the mailbox and create the labels.
	w.FirmID = firmID
	one(&w.MailboxID, `update integrations set status = 'connected', account_reference = $2
		where firm_id = $1 and provider = 'gmail' and status = 'not_connected' returning id::text`, firmID, testkit.MailboxAddress)
	w.Mailbox.AddLabel(string(core.LabelTaskDraft))
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	office := core.Address{Email: testkit.MailboxAddress}
	thread := w.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Signed contract",
		Text:   "Dear Counsel,\n\nWould you please send us the signed contract?\n\nRegards,\nBaksh Law Closing",
		Labels: []string{"SENT"}, SentAt: w.Clock.Now().Add(-48 * time.Hour)})

	// The program's own wiring, with the real mailbox's place taken by the test's.
	conns, err := connect.StandIns(ctx, w.Connectors, "", server.URL, w.Clock)
	if err != nil {
		t.Fatal(err)
	}
	workers := river.NewWorkers()
	if _, err := app.Workers(workers, app.Deps{Pool: w.DB.App, Connectors: conns, Clock: w.Clock, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}); err != nil {
		t.Fatal(err)
	}
	jobs := w.StartWorkers(t, workers)
	report := func(done func(core.DailyReport) bool) (r core.DailyReport) {
		t.Helper()
		w.InFirm(t, func(tx pgx.Tx) error {
			_, err := queue.Insert(jobs, tx, firmsync.TickArgs{}, nil)
			return err
		})
		for range 30 {
			w.WaitForJobs(t)
			var status string
			var body []byte
			if err := w.DB.Owner.QueryRow(ctx, "select status, report from daily_runs where run_date = $1", core.On(w.Clock.Now(), loc)).
				Scan(&status, &body); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(body, &r); err != nil {
				t.Fatal(err)
			}
			if status == "completed" && done(r) {
				break
			}
			w.RunWaitingJobsNow(t)
		}
		return r
	}

	r := report(func(core.DailyReport) bool { return true })
	drafts := w.Mailbox.Drafts()
	if len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 1 || len(r.Errors)+len(r.Exceptions) != 0 || r.Counts.TasksRetrieved != 1 ||
		len(drafts) != 1 || drafts[0].ThreadID != thread {
		t.Fatalf("the first look: %d drafts, report %+v", len(drafts), r)
	}

	// Real mail carries Gmail's own record of who sent it.
	w.Clock.Advance(3 * time.Minute)
	w.Mailbox.AddMessage(thread, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Re: Signed contract",
		Text: "Good afternoon, the signed contract is attached.\n\nDana Reyes", Headers: testkit.Verified(dana)})
	r = report(func(r core.DailyReport) bool {
		return len(r.Responses) == 1 && w.Jobs(t, "email_reply", "completed") > 0
	})
	drafts = w.Mailbox.Drafts()
	if len(r.Responses) != 1 || len(r.Reminders) != 0 || len(drafts) != 1 || drafts[0].ThreadID != thread || len(drafts[0].To) != 1 ||
		drafts[0].To[0].Email != dana.Email {
		t.Errorf("after the answer: drafts %+v, report %+v", drafts, r)
	}
}
