package ai

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
)

// Slot is the right to run one AI task for a firm. Release it when the task ends.
type Slot struct {
	pool   *pgxpool.Pool
	firmID string
	number int
	holder string
}

// slotLife outlasts the longest task: every attempt running into the timeout, plus a margin.
func slotLife(settings core.AISettings) time.Duration {
	return time.Duration(maxAttempts*settings.TimeoutSeconds)*time.Second + time.Minute
}

// AcquireSlot takes one of the firm's ConcurrentJobs slots (PRD FR-14). Pass the settings that
// Connectors.AI returned: they hold the installation's own cap, and the firm's record does not. When all are taken
// it returns false and no error: snooze the job and try again. Take one slot for each call of
// AnalyzeFollowUp or DraftReply, because the slot expires after the time one such call can
// need. That is also how the slot of a crashed job becomes free.
//
// It uses its own short transaction, so nothing stays locked while the model works. Expiry
// is decided by the database's clock, the one clock that all workers share.
func AcquireSlot(ctx context.Context, pool *pgxpool.Pool, firmID string, settings core.AISettings) (*Slot, bool, error) {
	slot := &Slot{pool: pool, firmID: firmID, holder: rand.Text()}
	err := db.WithFirm(ctx, pool, firmID, func(tx pgx.Tx) error {
		// One at a time per firm, so two jobs never pick the same free slot.
		if _, err := tx.Exec(ctx, "select pg_advisory_xact_lock(hashtextextended('ai_leases:' || $1::text, 0))", firmID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "delete from ai_leases where expires_at <= clock_timestamp()"); err != nil {
			return err
		}
		// Counting every slot in use also holds when an administrator has just lowered the limit.
		return tx.QueryRow(ctx, `
			insert into ai_leases (firm_id, slot, holder, expires_at)
			select current_firm(), s, $2, clock_timestamp() + $3::bigint * interval '1 millisecond'
			from generate_series(1, $1::int) s
			where s not in (select slot from ai_leases) and (select count(*) from ai_leases) < $1::int
			order by s limit 1
			returning slot`,
			settings.ConcurrentJobs, slot.holder, slotLife(settings).Milliseconds()).Scan(&slot.number)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("ai: taking a slot: %w", err)
	}
	return slot, true, nil
}

// Release frees the slot. It works when ctx is already cancelled, so a job that is being
// stopped still frees its slot. It does nothing when the slot has expired and is another job's.
func (s *Slot) Release(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := db.WithFirm(ctx, s.pool, s.firmID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "delete from ai_leases where slot = $1 and holder = $2", s.number, s.holder)
		return err
	})
	if err != nil {
		return fmt.Errorf("ai: freeing a slot: %w", err)
	}
	return nil
}
