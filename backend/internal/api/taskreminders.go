package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// The custom reminder of one follow-up task (DECISIONS.md 2.17). Until its day the follow-up
// monitor neither reminds nor proposes a call for the task. It changes nothing in Clio.

type reminderAnswer struct {
	On    core.Date `json:"on"`
	SetBy string    `json:"setBy"` // a person of the firm
}

// followedTask is our copy of a task that the monitor may follow, with its matter.
type followedTask struct {
	task     core.Task
	gone     bool        // Clio no longer has it
	matter   core.Matter // the zero Matter for a task without one
	reminder *store.TaskReminder
}

// followedAll answers for several tasks which of them the monitor follows. It asks the rules the
// monitor asks (IsFollowUpTask, FollowUpMailbox), about our copy of Clio: no request to Clio.
type followedAll struct {
	tasks     map[string]followedTask // by Clio's id
	mailboxes []rules.Mailbox
}

func followedTasks(ctx context.Context, tx pgx.Tx, ids []string) (all followedAll, err error) {
	all.tasks = map[string]followedTask{}
	rows, err := tx.Query(ctx, "select id::text, name, is_default, handles_fields from integrations where provider = 'gmail' order by name, id")
	if err != nil {
		return all, err
	}
	if all.mailboxes, err = pgx.CollectRows(rows, pgx.RowToStructByPos[rules.Mailbox]); err != nil {
		return all, err
	}
	reminders, err := store.TaskReminders(ctx, tx, ids)
	if err != nil {
		return all, err
	}
	rows, err = tx.Query(ctx, `
		select t.provider_task_id, t.name, t.due_date, t.complete, t.provider_status, t.due_status = 'inactive',
		       coalesce(m.provider_matter_id, ''), coalesce(m.status, ''),
		       array(select f.field_name from matter_custom_fields f where f.matter_id = m.id order by f.field_id),
		       array(select f.field_value from matter_custom_fields f where f.matter_id = m.id order by f.field_id)
		from clio_tasks t left join matters m on m.id = t.matter_id where t.provider_task_id = any($1)`, ids)
	if err != nil {
		return all, err
	}
	_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (none struct{}, err error) {
		var f followedTask
		var names, values []string
		if err = row.Scan(&f.task.ProviderID, &f.task.Name, &f.task.DueDate, &f.task.Complete, &f.task.ProviderStatus, &f.gone,
			&f.matter.ProviderID, &f.matter.Status, &names, &values); err != nil {
			return none, err
		}
		for i, name := range names {
			f.matter.CustomFields = append(f.matter.CustomFields, core.CustomField{Name: name, Value: values[i]})
		}
		if r, ok := reminders[f.task.ProviderID]; ok {
			f.reminder = &r
		}
		all.tasks[f.task.ProviderID] = f
		return none, nil
	})
	return all, err
}

// mailbox is our id of the mailbox the task's matter is followed up from, or "" when none is clear.
func (a followedAll) mailbox(firm core.Firm, f followedTask) string {
	id, _, _ := rules.FollowUpMailbox(firm, f.matter, a.mailboxes) // whyNot says what is unclear
	return id
}

// whyNot says in a sentence why the monitor does not follow the task today. It is "" when it does.
func (a followedAll) whyNot(firm core.Firm, f followedTask, today core.Date) string {
	follows, err := rules.IsFollowUpTask(firm, f.task, today)
	_, why, unclear := rules.FollowUpMailbox(firm, f.matter, a.mailboxes)
	status := rules.Classify(f.task, today)
	switch {
	case err != nil:
		return "The firm has not set how its follow-up tasks are named. An administrator sets that in Settings."
	case f.gone || status == core.Completed || status == core.Inactive:
		return "This task is not open in Clio any more, so Lexora does not follow it."
	case status == core.Upcoming:
		return "This task is not due yet. Lexora follows a task from its due date on, so a reminder can be set from that day."
	case !follows:
		return "Lexora does not follow this task: its name does not say that it is a follow-up task, or its due date is missing."
	case why != rules.NotExcluded:
		return "Lexora does not follow this task: its matter is left out of the follow-ups. The daily report says why."
	case unclear != nil:
		return "Lexora does not follow this task: it is unclear which mailbox handles its matter. The daily report says why."
	}
	return ""
}

// errNoSuchTask answers for a task that we hold nothing about, or whose mailbox is not the
// person's. The two must look alike (DECISIONS.md 11.6).
var errNoSuchTask = &apiError{status: http.StatusNotFound, code: "not_found",
	message: "Lexora does not follow this task, or it belongs to a mailbox that you may not see. A new task is known within 15 minutes."}

// oneFollowed is the task that a request names, when the person may see its mailbox.
func oneFollowed(ctx context.Context, tx pgx.Tx, user core.User, firm core.Firm, id string) (all followedAll, f followedTask, err error) {
	if !clioID.MatchString(id) {
		return all, f, errNoSuchTask
	}
	allowed, err := mayUse(ctx, tx, user)
	if err != nil {
		return all, f, err
	}
	// Two people who change the same reminder take turns.
	if _, err := tx.Exec(ctx, "select from clio_tasks where provider_task_id = $1 for update", id); err != nil {
		return all, f, err
	}
	if all, err = followedTasks(ctx, tx, []string{id}); err != nil {
		return all, f, err
	}
	f, known := all.tasks[id]
	if !known || !allowed.has(all.mailbox(firm, f)) {
		return all, f, errNoSuchTask
	}
	return all, f, nil
}

func (s *Server) setTaskReminder(r *http.Request) error {
	var body struct {
		On string `json:"on"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		today, err := s.dayOf(firm)
		if err != nil {
			return err
		}
		all, f, err := oneFollowed(ctx, tx, user, firm, r.PathValue("id"))
		if err != nil {
			return err
		}
		if why := all.whyNot(firm, f, today); why != "" {
			return &apiError{status: http.StatusConflict, code: "not_followed", message: why}
		}
		// ParseDate also takes a longer text.
		on, err := core.ParseDate(body.On)
		last := core.On(today.At(0, 0, time.UTC).AddDate(1, 0, 0), time.UTC)
		switch {
		case err != nil || len(body.On) != len(time.DateOnly):
			return invalid(map[string]string{"on": "Enter a date, such as " + today.String() + "."})
		case on.Before(today):
			return invalid(map[string]string{"on": "Choose today or a later day."})
		case on.After(last):
			return invalid(map[string]string{"on": "Choose a day within a year from today."})
		}
		event, summary := "task_reminder.set", "Set the custom reminder of the task “"+oneLine(f.task.Name)+"” for "+longDate(on)+"."
		if open := f.reminder; open != nil && open.WrittenOn == nil {
			if open.On == on {
				return nil
			}
			event = "task_reminder.changed"
			summary = fmt.Sprintf("Moved the custom reminder of the task “%s” from %s to %s.", oneLine(f.task.Name), longDate(open.On), longDate(on))
		}
		if _, err := tx.Exec(ctx, `
			insert into task_reminders (firm_id, provider_task_id, remind_on, set_by, set_at) values (current_firm(), $1, $2, $3, $4)
			on conflict (firm_id, provider_task_id) do update set
				remind_on = excluded.remind_on, set_by = excluded.set_by, set_at = excluded.set_at, written_on = null`,
			f.task.ProviderID, on, user.ID, s.Clock.Now()); err != nil {
			return err
		}
		return reminderChanged(ctx, tx, user, event, f.task.ProviderID, summary)
	})
}

func (s *Server) removeTaskReminder(r *http.Request) error {
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		// Also for a task that is not followed any more: its reminder must not be left behind.
		_, f, err := oneFollowed(ctx, tx, user, firm, r.PathValue("id"))
		if err != nil {
			return err
		}
		if f.reminder == nil || f.reminder.WrittenOn != nil {
			return &apiError{status: http.StatusNotFound, code: "not_found", message: "This task has no custom reminder any more. Its day may have come."}
		}
		if _, err := tx.Exec(ctx, "delete from task_reminders where provider_task_id = $1", f.task.ProviderID); err != nil {
			return err
		}
		return reminderChanged(ctx, tx, user, "task_reminder.removed", f.task.ProviderID,
			"Removed the custom reminder of the task “"+oneLine(f.task.Name)+"” for "+longDate(f.reminder.On)+".")
	})
}

// reminderChanged writes the audit line, and has the monitor compare the tasks at its next tick
// and look at this task's follow-up again. Without a fingerprint a follow-up counts as changed.
func reminderChanged(ctx context.Context, tx pgx.Tx, user core.User, event, taskID, summary string) error {
	if err := lookSoon(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update follow_up_groups set fingerprint = null
		where daily_run_id = (select id from daily_runs order by run_date desc limit 1) and $1 = any(provider_task_ids)`, taskID); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: event,
		ResourceType: "clio_task", ResourceID: taskID, Summary: summary})
}

func longDate(d core.Date) string { return d.At(0, 0, time.UTC).Format("Jan 2, 2006") }
