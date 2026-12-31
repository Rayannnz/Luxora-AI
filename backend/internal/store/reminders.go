package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
)

// TaskReminder is the custom reminder that a staff member set for one follow-up task.
type TaskReminder struct {
	On    core.Date
	SetBy string // the person's name
	// WrittenOn is the firm's day on which the reminder was written, or nil while it is open.
	WrittenOn *core.Date
}

// Waits says that the task's custom day has not come: it is neither reminded nor called about.
func (r TaskReminder) Waits(today core.Date) bool { return r.WrittenOn == nil && r.On.After(today) }

// DueToday says that today is the task's custom day: its date has come, and the reminder is not
// written yet or was written earlier today.
func (r TaskReminder) DueToday(today core.Date) bool {
	return !r.On.After(today) && (r.WrittenOn == nil || *r.WrittenOn == today)
}

// TaskReminders returns the custom reminders of these tasks, by Clio's id of the task. One that
// was written is among them.
func TaskReminders(ctx context.Context, tx pgx.Tx, taskIDs []string) (map[string]TaskReminder, error) {
	rows, err := tx.Query(ctx, `
		select r.provider_task_id, r.remind_on, coalesce(nullif(u.name, ''), u.email), r.written_on
		from task_reminders r join users u on u.id = r.set_by where r.provider_task_id = any($1)`, taskIDs)
	if err != nil {
		return nil, fmt.Errorf("store: reading custom reminders: %w", err)
	}
	out := map[string]TaskReminder{}
	var id string
	var r TaskReminder
	if _, err = pgx.ForEachRow(rows, []any{&id, &r.On, &r.SetBy, &r.WrittenOn}, func() error {
		out[id] = r
		return nil
	}); err != nil {
		return nil, fmt.Errorf("store: reading custom reminders: %w", err)
	}
	return out, nil
}

// TaskReminderWritten uses up the custom reminders of these tasks whose day has come: today's
// reminder was written for them. One that a person has moved to a later day meanwhile stays.
func TaskReminderWritten(ctx context.Context, tx pgx.Tx, taskIDs []string, today core.Date) error {
	if _, err := tx.Exec(ctx, `update task_reminders set written_on = $2
		where provider_task_id = any($1) and remind_on <= $2 and written_on is null`, taskIDs, today); err != nil {
		return fmt.Errorf("store: a custom reminder was written: %w", err)
	}
	return nil
}
