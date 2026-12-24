package queue_test

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/queue"
)

// slowArgs is a job that reports when it starts and ends when it is told to.
type slowArgs struct {
	FirmID string `json:"firm_id"`
	Name   string `json:"name"`
}

func (slowArgs) Kind() string                 { return "test_slow" }
func (slowArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{Queue: queue.AI} }

type slowWorker struct {
	river.WorkerDefaults[slowArgs]
	started chan slowArgs
	release chan struct{}
	left    atomic.Int64 // seconds the job was given
}

func (w *slowWorker) Work(ctx context.Context, job *river.Job[slowArgs]) error {
	if deadline, ok := ctx.Deadline(); ok {
		w.left.Store(int64(time.Until(deadline).Round(time.Minute) / time.Second))
	}
	w.started <- job.Args
	select {
	case <-w.release:
	case <-ctx.Done():
	}
	return nil
}

func start(t *testing.T, d *dbtest.DB, o queue.Options) *queue.Client {
	t.Helper()
	o.PollInterval = 20 * time.Millisecond
	client, err := queue.New(d.App, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = client.Stop(stop)
	})
	return client
}

func receive[T any](t *testing.T, from <-chan T, what string) (got T) {
	t.Helper()
	select {
	case got = <-from:
	case <-time.After(30 * time.Second):
		t.Fatalf("%s: nothing came in 30 seconds", what)
	}
	return got
}

func insert(t *testing.T, ctx context.Context, d *dbtest.DB, firm string, args river.JobArgs) {
	t.Helper()
	if err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error {
		_, err := queue.Insert(ctx, tx, args, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// A slow AI model takes the AI workers and no more: the Gmail checks go on (ARCHITECTURE,
// section 5). The number of AI jobs at once is a setting. Each has the five minutes that a
// firm's longest usual AI timeout needs, and not River's one minute.
func TestASlowModelDoesNotHoldUpTheRest(t *testing.T) {
	for _, c := range []struct {
		name          string
		setting, want int
	}{{"two workers", 2, 2}, {"not set", 0, 4}} {
		t.Run(c.name, func(t *testing.T) {
			d := dbtest.New(t)
			firm := d.Firm(t, "Firm A")
			slow := &slowWorker{started: make(chan slowArgs, 10), release: make(chan struct{})}
			pinged := make(chan string, 1)
			workers := river.NewWorkers()
			river.AddWorker(workers, slow)
			river.AddWorker(workers, &queue.PingWorker{Done: pinged})
			client := start(t, d, queue.Options{Workers: workers, AIWorkers: c.setting})
			ctx := queue.WithClient(context.Background(), client)

			for range c.want + 1 {
				insert(t, ctx, d, firm, slowArgs{FirmID: firm})
			}
			for range c.want {
				receive(t, slow.started, "an AI job")
			}
			insert(t, ctx, d, firm, queue.PingArgs{FirmID: firm})
			if got := receive(t, pinged, "a job of the other queue"); got != firm {
				t.Errorf("worked for firm %q", got)
			}
			if n := len(slow.started); n != 0 {
				t.Errorf("%d AI jobs more than %d ran at once", n, c.want)
			}
			if got := slow.left.Load(); got != 300 {
				t.Errorf("a job has %d seconds, want 300", got)
			}
			slow.release <- struct{}{} // one ends, and the one that waited gets its turn
			receive(t, slow.started, "the AI job that waited")
			close(slow.release)
		})
	}
}

// The API inserts jobs and works none. The job is there with the data, or neither is.
func TestInsertNeedsAClientAndATransaction(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	client, err := queue.New(d.App, queue.Options{})
	if err != nil {
		t.Fatal(err)
	}
	withClient := queue.WithClient(ctx, client)
	if _, err := queue.Insert(withClient, nil, queue.PingArgs{FirmID: firm}, nil); err == nil {
		t.Error("a job without the transaction of its data was accepted")
	}
	insert(t, withClient, d, firm, queue.PingArgs{FirmID: firm})
	if err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error {
		_, err := queue.Insert(ctx, tx, queue.PingArgs{FirmID: firm}, nil)
		return err
	}); err == nil {
		t.Error("a context with no client was accepted")
	}
	// What the failed jobs screen reads: the firm, in the job's arguments under this name.
	rows, err := d.Owner.Query(ctx, "select kind || ' ' || queue || ' ' || state || ' ' || (args ->> 'firm_id' = $1) from river.river_job", firm)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || !slices.Equal(got, []string{"ping default available true"}) {
		t.Errorf("the queue holds %v, %v; want the one job", got, err)
	}
}

// DECISIONS 9.4: a job that failed stays on the list for 30 days, so that it can be replayed.
func TestFailedJobsAreKeptForThirtyDays(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	for _, state := range []string{"discarded", "cancelled"} {
		for _, days := range []int{8, 29, 31} {
			if _, err := d.Owner.Exec(ctx, `insert into river.river_job (kind, args, state, max_attempts, finalized_at, metadata)
				values ('gmail_check', '{}', $1::text::river.river_job_state, 25, now() - make_interval(days => $2), jsonb_build_object('name', $1::text || ' ' || $2::int))`, state, days); err != nil {
				t.Fatal(err)
			}
		}
	}
	workers := river.NewWorkers()
	river.AddWorker(workers, &queue.PingWorker{})
	start(t, d, queue.Options{Workers: workers})
	left := func() (names []string) {
		rows, err := d.Owner.Query(ctx, "select metadata ->> 'name' from river.river_job where kind = 'gmail_check' order by 1")
		if err != nil {
			t.Fatal(err)
		}
		if names, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			t.Fatal(err)
		}
		return names
	}
	deadline := time.Now().Add(90 * time.Second)
	for len(left()) == 6 || slices.Contains(left(), "cancelled 31") || slices.Contains(left(), "discarded 31") {
		if time.Now().After(deadline) {
			t.Fatalf("after 90 seconds the queue still holds %v", left())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := left(); !slices.Equal(got, []string{"cancelled 29", "cancelled 8", "discarded 29", "discarded 8"}) {
		t.Errorf("kept %v", got)
	}
}
