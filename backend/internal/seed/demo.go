package seed

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DemoMailbox is the sample firm's mailbox that sends reminders, as in connections.json.
const DemoMailbox = "closings@example.com"

// Demo adds the sample firm and, until the follow-up monitor first looks at it, sets it up for the stand-in
// servers: open around the clock, so the demo works at any hour, and with its AI provider at
// aiEndpoint. After that the settings belong to whoever uses the demo. It returns the firm's
// id and its timezone.
func Demo(ctx context.Context, owner *pgxpool.Pool, aiEndpoint string) (firmID, timezone string, err error) {
	if firmID, err = Dev(ctx, owner); err != nil {
		return "", "", err
	}
	err = pgx.BeginFunc(ctx, owner, func(tx pgx.Tx) error {
		// 23:59 is the latest closing time there is, so work that falls in the last minute of
		// a day waits for that minute to end.
		changed, err := tx.Exec(ctx, `
			update firms set opens_at = '00:00', closes_at = '23:59', working_days = '{mon,tue,wed,thu,fri,sat,sun}',
				ai_provider = 'local', ai_endpoint = $2, ai_model = 'stand-in', ai_concurrent_jobs = 4
			where id = $1 and last_daily_run_on is null`, firmID, aiEndpoint)
		if err != nil {
			return err
		}
		if changed.RowsAffected() > 0 {
			// The sample's connections say they were checked on a fixed day, and its labels
			// what was found then. Nothing has been checked yet.
			if _, err := tx.Exec(ctx, "update integrations set last_successful_sync_at = null where firm_id = $1 and status = 'connected'", firmID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "delete from gmail_labels where firm_id = $1", firmID); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, "select timezone from firms where id = $1", firmID).Scan(&timezone)
	})
	if err != nil {
		return "", "", fmt.Errorf("seed: demo: %w", err)
	}
	return firmID, timezone, nil
}
