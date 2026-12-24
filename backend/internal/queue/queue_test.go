package queue_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/queue"
)

func TestAJobIsSavedWithItsDataAndThenWorked(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")

	done := make(chan string, 4)
	workers := river.NewWorkers()
	river.AddWorker(workers, &queue.PingWorker{Done: done})
	client, err := queue.New(d.App, queue.Options{Workers: workers})
	if err != nil {
		t.Fatal(err)
	}

	// A job inserted in a transaction that rolls back never exists.
	failure := errors.New("the data could not be saved")
	err = db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error {
		if _, err := client.InsertTx(ctx, tx, queue.PingArgs{FirmID: "rolled-back"}, nil); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}

	// A job inserted in a transaction that commits is saved with its data.
	err = db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error {
		_, err := client.InsertTx(ctx, tx, queue.PingArgs{FirmID: firm}, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = client.Stop(stop)
	})

	select {
	case got := <-done:
		if got != firm {
			t.Errorf("worked a job for %q, want the committed one for %q", got, firm)
		}
	case <-ctx.Done():
		t.Fatal("the job was never worked")
	}
	select {
	case got := <-done:
		t.Errorf("a second job was worked (%q); the rolled-back one must not exist", got)
	case <-time.After(2 * time.Second):
	}
}
