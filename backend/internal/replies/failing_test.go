package replies_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/testkit"
)

// failing is the program's database, going away in the middle of the work. In one run it fails at
// the first statement that has not failed before, and is back right after. The same statement
// for the second time in a run counts as another one.
type failing struct {
	mu     sync.Mutex
	before map[string]bool // what failed in earlier runs
	run    map[string]int  // how often each statement came in this run
	at     string          // the statement that failed in this run
}

func (f *failing) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.run[q.SQL]++
	key := fmt.Sprint(q.SQL, " #", f.run[q.SQL])
	if f.at != "" || q.SQL == "rollback" || f.before[key] {
		return ctx
	}
	f.before[key], f.at = true, strings.Join(strings.Fields(key), " ")
	ctx, cancel := context.WithCancel(ctx) // pgx then refuses to send the statement
	cancel()
	return ctx
}

func (*failing) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// atEachStatement runs work again and again, each time with the database failing at a statement
// that did not fail before, until a run meets no failure. That run must succeed. after is told
// of each failure. A worker that died holds its claim in the ledger for ten minutes: they pass
// between two runs.
func atEachStatement(t *testing.T, w *testkit.World, work func(*pgxpool.Pool, connect.Connectors) error, after func(statement string, err error)) {
	t.Helper()
	config, err := pgxpool.ParseConfig(w.DB.AppURL)
	if err != nil {
		t.Fatal(err)
	}
	f := &failing{before: map[string]bool{}}
	config.ConnConfig.Tracer = f
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	connectors := w.Connectors
	connectors.AI = connect.AIFromSettings(pool, w.Box, ai.Options{AllowPrivateAddresses: true})
	for range 200 {
		f.at, f.run = "", map[string]int{}
		err := work(pool, connectors)
		if f.at == "" {
			if err != nil {
				t.Errorf("with the database back: %v", err)
			}
			return
		}
		after(f.at, err)
		if _, err := w.DB.Owner.Exec(context.Background(),
			"update action_executions set started_at = now() - interval '11 minutes' where execution_status = 'running'"); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("the work never got through")
}
