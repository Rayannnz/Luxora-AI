package testkit_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"luxora/backend/internal/db"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/testkit"
)

type laterArgs struct {
	FirmID string `json:"firm_id"`
}

func (laterArgs) Kind() string { return "test_later" }

// laterWorker says "not yet" the first time it runs, as a job outside business hours does.
type laterWorker struct {
	river.WorkerDefaults[laterArgs]
	pool *pgxpool.Pool
	runs chan int
}

func (w *laterWorker) Work(ctx context.Context, job *river.Job[laterArgs]) error {
	w.runs <- job.Attempt
	if len(w.runs) > 1 {
		return nil
	}
	// A job adds another job with queue.Insert: no client is passed around.
	err := db.WithFirm(ctx, w.pool, job.Args.FirmID, func(tx pgx.Tx) error {
		_, err := queue.Insert(ctx, tx, queue.PingArgs{FirmID: job.Args.FirmID}, nil)
		return err
	})
	if err != nil {
		return err
	}
	return river.JobSnooze(time.Hour)
}

func TestJobsInAWorld(t *testing.T) {
	w := testkit.New(t, time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC))
	later := &laterWorker{pool: w.DB.App, runs: make(chan int, 4)}
	workers := river.NewWorkers()
	river.AddWorker(workers, later)
	river.AddWorker(workers, &queue.PingWorker{})
	ctx := w.StartWorkers(t, workers)

	w.InFirm(t, func(tx pgx.Tx) error {
		if _, err := queue.Insert(ctx, tx, laterArgs{FirmID: w.FirmID}, nil); err != nil {
			return err
		}
		_, err := queue.Insert(ctx, tx, queue.PingArgs{FirmID: w.FirmID}, nil)
		return err
	})
	if _, err := queue.Insert(ctx, nil, queue.PingArgs{}, nil); err == nil {
		t.Error("Insert worked without a transaction")
	}
	err := db.WithFirm(context.Background(), w.DB.App, w.FirmID, func(tx pgx.Tx) error {
		_, err := queue.Insert(context.Background(), tx, queue.PingArgs{}, nil)
		return err
	})
	if err == nil {
		t.Error("Insert worked with no client in the context")
	}

	w.WaitForJobs(t)
	if w.Jobs(t, "ping", "completed") != 2 || w.Jobs(t, "test_later", "scheduled") != 1 || len(later.runs) != 1 {
		t.Fatalf("after the first wait: ping completed %d, later scheduled %d, later ran %d times",
			w.Jobs(t, "ping", "completed"), w.Jobs(t, "test_later", "scheduled"), len(later.runs))
	}

	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	if w.Jobs(t, "test_later", "completed") != 1 || len(later.runs) != 2 {
		t.Errorf("after time passed: later completed %d, ran %d times", w.Jobs(t, "test_later", "completed"), len(later.runs))
	}
}
