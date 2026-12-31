package app_test

import (
	"context"
	"log/slog"
	"reflect"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/app"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	firmsync "luxora/backend/internal/sync"
	"luxora/backend/internal/testkit"
)

var now = time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC) // Wednesday, 10:00 AM in New York

func wired(t *testing.T, w *testkit.World) (*river.Workers, []*river.PeriodicJob) {
	t.Helper()
	workers := river.NewWorkers()
	periodic, err := app.Workers(workers, app.Deps{Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock, Log: slog.New(slog.DiscardHandler), Box: w.Box})
	if err != nil {
		t.Fatal(err)
	}
	return workers, periodic
}

// Nothing else starts these three: without the tick no mailbox is checked, without the check no
// alert is ever raised, and without the sweep a sent new conversation is never seen. River makes
// the last two only minutes after the start, so the test asks each periodic job for its work itself.
func TestWhatRunsByItselfHasAWorker(t *testing.T) {
	w := testkit.New(t, now)
	workers, periodic := wired(t, w)
	client, err := queue.New(w.DB.App, queue.Options{Workers: workers})
	if err != nil {
		t.Fatal(err)
	}
	ctx := queue.WithClient(context.Background(), client) // not started: the jobs stay in the queue
	var kinds []string
	for _, p := range periodic {
		field := reflect.ValueOf(p).Elem().FieldByName("constructorFunc")
		args, opts := (*(*river.PeriodicJobConstructor)(unsafe.Pointer(field.UnsafeAddr())))()
		w.InFirm(t, func(tx pgx.Tx) error { // refuses a kind that no worker takes
			_, err := queue.Insert(ctx, tx, args, opts)
			return err
		})
		kinds = append(kinds, args.Kind())
	}
	if want := []string{"sync_tick", "alerts_check", "conversations_sweep"}; !slices.Equal(kinds, want) {
		t.Errorf("by themselves run %v, want %v", kinds, want)
	}
}

// An email that arrives is recorded together with the job that answers it. When that job cannot be
// queued, the email is not recorded either, and the next check of the mailbox finds it again.
func TestAnEmailWhoseJobCannotBeQueuedIsFoundAgain(t *testing.T) {
	w := testkit.New(t, now)
	workers, _ := wired(t, w)
	ctx := w.StartWorkers(t, workers)
	count := func(query string) (n int) {
		t.Helper()
		if err := w.DB.Owner.QueryRow(ctx, "select count(*) from "+query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec := func(statement string) {
		t.Helper()
		if _, err := w.DB.Owner.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	check := func() {
		t.Helper()
		w.InFirm(t, func(tx pgx.Tx) error {
			_, err := queue.Insert(ctx, tx, firmsync.MailboxArgs{FirmID: w.FirmID, IntegrationID: w.MailboxID}, nil)
			return err
		})
		w.WaitForJobs(t)
	}
	check() // the first check only saves the position

	exec(`create function refuse() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$`)
	exec("create trigger refuse before insert on river.river_job for each row when (new.kind = 'email_reply') execute function refuse()")
	w.Mailbox.AddMessage(w.Mailbox.AddThread(), gmailfake.Message{From: core.Address{Email: "marcus@harlow.example"},
		To: []core.Address{{Email: testkit.MailboxAddress}}, Subject: "Closing", Text: "When do we close?"})
	check()
	if n := count("email_messages"); n != 0 || count("river.river_job where kind = 'gmail_check' and state = 'retryable' and errors::text like '%injected fault%'") != 1 {
		t.Errorf("%d emails are recorded without their job, or the check did not say what failed", n)
	}

	exec("drop trigger refuse on river.river_job")
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	if emails, jobs := count("email_messages"), count("river.river_job where kind = 'email_reply'"); emails != 1 || jobs != 1 {
		t.Errorf("afterwards: %d emails and %d jobs, want one of each", emails, jobs)
	}
}
