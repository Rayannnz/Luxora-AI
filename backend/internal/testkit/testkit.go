// Package testkit builds a whole firm for a test: its own database, and stand-ins for its
// Gmail mailbox, its Clio account and its AI provider, all reached through the real adapters.
//
//	w := testkit.New(t, time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)) // 10:00 AM in New York
//	thread := w.Mailbox.AddThread()
//	w.Mailbox.AddMessage(thread, gmailfake.Message{From: firm, To: ..., Labels: []string{"SENT"}})
//	w.Mailbox.AddMessage(thread, gmailfake.Message{From: dana, Headers: testkit.Verified(dana)})
//	w.Clio.AddTask(...)
//	deps := Deps{Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock}
//
// Nothing here contacts a real service. All names and addresses are invented.
package testkit

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"golang.org/x/oauth2"
	"google.golang.org/api/option"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/secrets"
)

// The firm's own addresses in a World.
const (
	MailboxAddress = "closings@firm.example"
	AdminEmail     = "alex.morgan@firm.example"
	StaffEmail     = "sam.lee@firm.example"
)

// World is one firm with everything around it replaced by stand-ins.
type World struct {
	DB *dbtest.DB
	// Clock is the time everywhere in the world: the code under test, Gmail and Clio.
	// Advance it to move to another moment.
	Clock *cliofake.Clock

	FirmID  string
	AdminID string
	StaffID string

	// Mailbox is the firm's Gmail mailbox, the one reminders are sent from. MailboxID is our
	// id of it (integrations.id).
	Mailbox   *gmailfake.Server
	MailboxID string
	// Clio is the firm's Clio account. ClioID is our id of the connection.
	Clio   *cliofake.Server
	ClioID string
	// AI is the firm's AI provider. With no script it always gives a valid, plausible answer.
	AI *aifake.Server

	Box        *secrets.Box
	Connectors connect.Connectors

	// mailboxes are the stand-in mailboxes of AddMailbox, by our id.
	mailboxes sync.Map
}

// New builds a world in which the time is now. The firm is in New York, open 9:00 AM to
// 7:00 PM on weekdays, with the first firm's Clio field names and one active instruction.
func New(t testing.TB, now time.Time) *World {
	t.Helper()
	ctx := context.Background()
	w := &World{DB: dbtest.New(t), Clock: cliofake.NewClock(now)}

	w.Mailbox = gmailfake.New(MailboxAddress, w.Clock)
	w.Clio = cliofake.New(w.Clock)
	w.AI = aifake.New()
	mailServer, clioServer, aiServer := httptest.NewServer(w.Mailbox), httptest.NewServer(w.Clio), httptest.NewServer(w.AI)
	t.Cleanup(func() { mailServer.Close(); clioServer.Close(); aiServer.Close() })

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("testkit: %v", err)
		}
	}
	owner := w.DB.Owner
	must(owner.QueryRow(ctx, `
		insert into firms (name, sign_off_line, footer, follow_up_task_rule, attorney_roles, custom_field_names,
			ai_provider, ai_endpoint, ai_model, ai_timeout_seconds)
		values ('Example Law', 'Example Law Closing',
			'This email is confidential and intended only for the named recipient.',
			'follow up', '{Seller Attorney,Buyer Attorney}', $1::jsonb, 'local', $2, 'stand-in', 30)
		returning id::text`,
		`{"law_firm_name":"LAW FIRM NAME","law_firm_email":"LAW FIRM EMAIL ADDRESS",
		  "law_firm_telephone":"LAW FIRM TELEPHONE","title_company":"TITLE COMPANY",
		  "lender_attorney":"LENDER ATTORNEY","special_instructions":"SPECIAL INSTRUCTIONS",
		  "dead":"DEAD","bank_closing":"BANK CLOSING"}`,
		aiServer.URL+"/v1").Scan(&w.FirmID))
	w.AdminID = w.DB.User(t, w.FirmID, AdminEmail, "administrator")
	w.StaffID = w.DB.User(t, w.FirmID, StaffEmail, "staff")
	must(owner.QueryRow(ctx, `
		insert into integrations (firm_id, provider, name, account_reference, status, is_default)
		values ($1, 'gmail', 'Closings mailbox', $2, 'connected', true) returning id::text`,
		w.FirmID, MailboxAddress).Scan(&w.MailboxID))
	must(owner.QueryRow(ctx, `
		insert into integrations (firm_id, provider, name, status)
		values ($1, 'clio', 'Clio', 'connected') returning id::text`, w.FirmID).Scan(&w.ClioID))
	_, err := owner.Exec(ctx, `
		insert into instruction_versions (firm_id, version, body, created_by_name, active)
		values ($1, 1, 'Write a short, polite reminder.', 'Alex Morgan', true)`, w.FirmID)
	must(err)

	w.Box, err = secrets.New([]byte("0123456789abcdef0123456789abcdef"))
	must(err)
	mailbox, err := gmail.New(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "stand-in"}), option.WithEndpoint(mailServer.URL))
	must(err)
	clioClient, err := clio.New(clioServer.Client(), clioServer.URL, w.Clock)
	must(err)
	w.Connectors = connect.Connectors{
		Gmail: func(_ context.Context, firmID, integrationID string) (gmail.Client, error) {
			// MailboxID is read at each call: a test may give the first mailbox another row.
			if firmID == w.FirmID && integrationID == w.MailboxID {
				return mailbox, nil
			}
			if client, known := w.mailboxes.Load(integrationID); known && firmID == w.FirmID {
				return client.(gmail.Client), nil
			}
			return nil, connect.ErrNotConnected
		},
		Clio: func(_ context.Context, firmID string) (clio.Client, error) {
			if firmID != w.FirmID {
				return nil, connect.ErrNotConnected
			}
			return clioClient, nil
		},
		// The real path: the firm's saved settings, which point at the stand-in.
		AI: connect.AIFromSettings(w.DB.App, w.Box, ai.Options{AllowPrivateAddresses: true}),
	}
	return w
}

// InFirm runs fn as the program does: in a transaction that sees only this firm's rows.
func (w *World) InFirm(t testing.TB, fn func(tx pgx.Tx) error) {
	t.Helper()
	if err := db.WithFirm(context.Background(), w.DB.App, w.FirmID, fn); err != nil {
		t.Fatalf("testkit: %v", err)
	}
}

// Firm returns the firm's settings as saved now.
func (w *World) Firm(t testing.TB) core.Firm {
	t.Helper()
	var firm core.Firm
	w.InFirm(t, func(tx pgx.Tx) (err error) {
		firm, err = db.LoadFirm(context.Background(), tx)
		return err
	})
	return firm
}

// Verified returns the extra header that makes a stand-in message count as coming from a
// verified sender: Gmail's own record that the From domain passed its checks. Without it a
// message from outside is "not verified", and the rules hold it for a person.
//
//	w.Mailbox.AddMessage(thread, gmailfake.Message{From: dana, Text: "Sent today.", Headers: testkit.Verified(dana)})
//
// A message the firm itself sent needs no header: give it the label "SENT".
func Verified(from core.Address) map[string]string {
	return map[string]string{"Authentication-Results": "mx.google.com; dkim=pass header.i=@" + from.Domain() +
		"; dmarc=pass (p=REJECT) header.from=" + from.Domain()}
}

// StartWorkers runs the workers against the world's database until the test ends. A job is
// picked up within a few milliseconds of becoming due. The returned context carries the
// client, so that queue.Insert works outside a worker.
func (w *World) StartWorkers(t testing.TB, workers *river.Workers, periodic ...*river.PeriodicJob) context.Context {
	t.Helper()
	client, err := queue.New(w.DB.App, queue.Options{Workers: workers, PeriodicJobs: periodic, PollInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("testkit: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := client.Start(ctx); err != nil {
		t.Fatalf("testkit: %v", err)
	}
	t.Cleanup(func() {
		stop, stopCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer stopCancel()
		_ = client.Stop(stop)
		cancel()
	})
	return queue.WithClient(ctx, client)
}

// WaitForJobs waits until no job is running or waiting to run now. A job set for later
// (snoozed, or waiting to be tried again) stays where it is. It fails the test after 30 seconds.
func (w *World) WaitForJobs(t testing.TB) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for quiet := 0; quiet < 2; {
		var busy int
		err := w.DB.Owner.QueryRow(context.Background(), `
			select count(*) from river.river_job
			where state in ('available', 'running', 'pending')
			   or (state in ('scheduled', 'retryable') and scheduled_at <= now())`).Scan(&busy)
		if err != nil {
			t.Fatalf("testkit: %v", err)
		}
		if busy == 0 {
			quiet++ // seen quiet twice, so a job that was just finishing has been counted
		} else if quiet = 0; time.Now().After(deadline) {
			t.Fatalf("testkit: %d jobs were still running or waiting after 30 seconds", busy)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// RunWaitingJobsNow makes every job that is set for later due now. The queue keeps time by
// the database's clock, not by the World's, so this is how a test lets time pass for it: after
// moving w.Clock past the opening time, for example.
func (w *World) RunWaitingJobsNow(t testing.TB) {
	t.Helper()
	_, err := w.DB.Owner.Exec(context.Background(), `
		update river.river_job set state = 'available', scheduled_at = now()
		where state in ('scheduled', 'retryable')`)
	if err != nil {
		t.Fatalf("testkit: %v", err)
	}
}

// Jobs counts the jobs of one kind in one state: "completed", "discarded", "scheduled" and
// so on.
func (w *World) Jobs(t testing.TB, kind, state string) int {
	t.Helper()
	var count int
	err := w.DB.Owner.QueryRow(context.Background(),
		"select count(*) from river.river_job where kind = $1 and state = $2::river.river_job_state", kind, state).Scan(&count)
	if err != nil {
		t.Fatalf("testkit: %v", err)
	}
	return count
}
