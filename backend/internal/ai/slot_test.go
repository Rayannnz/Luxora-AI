package ai

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
)

func TestSlotsHoldUnderConcurrency(t *testing.T) {
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	settings := core.AISettings{ConcurrentJobs: 3, TimeoutSeconds: 5}

	// 24 jobs compete, each until it has had a slot once.
	var running, most, done atomic.Int32
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for range 24 {
		wg.Go(func() {
			for ctx.Err() == nil {
				slot, ok, err := AcquireSlot(ctx, d.App, firm, settings)
				if err != nil {
					t.Error(err)
					return
				}
				if !ok {
					time.Sleep(2 * time.Millisecond)
					continue
				}
				now := running.Add(1)
				for old := most.Load(); now > old && !most.CompareAndSwap(old, now); old = most.Load() {
				}
				time.Sleep(10 * time.Millisecond)
				running.Add(-1)
				if err := slot.Release(ctx); err != nil {
					t.Error(err)
				}
				done.Add(1)
				return
			}
		})
	}
	wg.Wait()
	if done.Load() != 24 || most.Load() > 3 {
		t.Fatalf("%d jobs ran, at most %d at once", done.Load(), most.Load())
	}

	// With no releases, exactly N of many simultaneous tries succeed.
	var taken atomic.Int32
	for range 12 {
		wg.Go(func() {
			if _, ok, err := AcquireSlot(ctx, d.App, firm, settings); err != nil {
				t.Error(err)
			} else if ok {
				taken.Add(1)
			}
		})
	}
	wg.Wait()
	if taken.Load() != 3 {
		t.Fatalf("%d slots were taken", taken.Load())
	}
}

func TestSlotExpiryReleaseAndFirms(t *testing.T) {
	d := dbtest.New(t)
	firmA, firmB := d.Firm(t, "Firm A"), d.Firm(t, "Firm B")
	settings := core.AISettings{ConcurrentJobs: 1, TimeoutSeconds: 5}
	acquire := func(firm string, want bool) *Slot {
		t.Helper()
		slot, ok, err := AcquireSlot(t.Context(), d.App, firm, settings)
		if err != nil || ok != want {
			t.Fatalf("got %t, %v; want %t", ok, err, want)
		}
		return slot
	}

	crashed := acquire(firmA, true)
	acquire(firmA, false)
	acquire(firmB, true) // another firm has its own slots

	// The crashed job never releases. Its slot is free once it expires.
	if _, err := d.Owner.Exec(t.Context(), "update ai_leases set expires_at = now() - interval '1 second' where firm_id = $1", firmA); err != nil {
		t.Fatal(err)
	}
	current := acquire(firmA, true)
	// Coming back late, it must not free the slot that now belongs to another job.
	if err := crashed.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	acquire(firmA, false)

	// A stopped job still frees its slot.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := current.Release(ctx); err != nil {
		t.Fatal(err)
	}
	acquire(firmA, true)

	// Lowering the limit counts the slots already in use, whatever their numbers.
	settings.ConcurrentJobs = 2
	acquire(firmA, true)
	if _, err := d.Owner.Exec(t.Context(), "delete from ai_leases where firm_id = $1 and slot = 1", firmA); err != nil {
		t.Fatal(err)
	}
	settings.ConcurrentJobs = 1
	acquire(firmA, false)
}

func TestRecordCalls(t *testing.T) {
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	settings := core.AISettings{Provider: core.AILocal, Model: "test-model"}
	var attempts []Attempt
	// Every outcome the code can produce must be one the table accepts.
	for i, outcome := range []string{"ok", "invalid_output", "refused", "truncated", "timeout", "error"} {
		attempts = append(attempts, Attempt{Purpose: "follow_up", Number: i + 1, Outcome: outcome, Latency: 1500 * time.Millisecond})
	}
	attempts[0].PromptTokens, attempts[0].CompletionTokens = 100, 20
	err := db.WithFirm(t.Context(), d.App, firm, func(tx pgx.Tx) error {
		return RecordCalls(t.Context(), tx, settings, attempts, "")
	})
	if err != nil {
		t.Fatal(err)
	}
	var rows, tokens, unknown, latency int
	err = d.Owner.QueryRow(t.Context(), `
		select count(*), sum(prompt_tokens + completion_tokens), count(*) filter (where prompt_tokens is null), min(latency_ms)
		from ai_calls where firm_id = $1 and provider = 'local' and model = 'test-model'`, firm).Scan(&rows, &tokens, &unknown, &latency)
	if err != nil || rows != 6 || tokens != 120 || unknown != 5 || latency != 1500 {
		t.Fatalf("got %d %d %d %d, %v", rows, tokens, unknown, latency, err)
	}
}
