package followup

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
	"luxora/backend/internal/rules"
)

// run is one row of daily_runs: one day of one firm, and its report.
type run struct {
	id        string
	date      core.Date
	status    string
	startedAt time.Time
	queuedAt  time.Time
	collected []byte // the last check's part of the report; nil until the first check has ended
}

// lockRun reads the day and holds it, so that the jobs of one day write their results in turn
// and each sees what the others wrote.
func lockRun(ctx context.Context, tx pgx.Tx, id string) (run, error) {
	r := run{id: id}
	err := tx.QueryRow(ctx, `
		select run_date, status, started_at, queued_at, collected
		from daily_runs where id = $1 for update`, id).
		Scan(&r.date, &r.status, &r.startedAt, &r.queuedAt, &r.collected)
	return r, err
}

// newReport returns a report without a nil list: an empty list is stored as [].
func newReport() core.DailyReport {
	return core.DailyReport{
		Errors: []core.ReportError{}, Responses: []core.ReportResponse{}, StaffEngaged: []core.ReportEngagement{},
		Reminders: []core.ReportReminder{}, CallTasks: []core.ReportCallTask{}, Exceptions: []core.ReportException{},
	}
}

// add appends a part to the report. The same failure met by many groups is listed once; each
// group has its own exception.
func add(report *core.DailyReport, part core.DailyReport) {
	report.Counts.TasksRetrieved += part.Counts.TasksRetrieved
	report.Counts.FollowUpsKept += part.Counts.FollowUpsKept
	report.Counts.FollowUpsSkipped += part.Counts.FollowUpsSkipped
	report.Counts.FollowUpsNotProcessed += part.Counts.FollowUpsNotProcessed
	for _, e := range part.Errors {
		if !slices.Contains(report.Errors, e) {
			report.Errors = append(report.Errors, e)
		}
	}
	report.Responses = append(report.Responses, part.Responses...)
	report.StaffEngaged = append(report.StaffEngaged, part.StaffEngaged...)
	report.Reminders = append(report.Reminders, part.Reminders...)
	report.CallTasks = append(report.CallTasks, part.CallTasks...)
	report.Exceptions = append(report.Exceptions, part.Exceptions...)
}

// refresh writes the day's report from what every part says now: the last check's, and each
// group's last look. It is called whenever one of them changes, so the report is the state of
// the day so far. r must come from lockRun in the same transaction.
func (d Deps) refresh(ctx context.Context, tx pgx.Tx, r run) error {
	if r.collected == nil {
		return nil // the first check of the day has not ended yet
	}
	rows, err := tx.Query(ctx, "select status, outcome from follow_up_groups where daily_run_id = $1 order by position", r.id)
	if err != nil {
		return err
	}
	type part struct {
		Status  string
		Outcome []byte
	}
	groups, err := pgx.CollectRows(rows, pgx.RowToStructByPos[part])
	if err != nil {
		return err
	}
	report := newReport()
	report.Date, report.StartedAt, report.CheckedAt = r.date, r.startedAt.UTC(), d.Clock.Now().UTC()
	bodies := [][]byte{r.collected}
	for _, g := range groups {
		if g.Status == "waiting" {
			report.Checking++
		}
		if g.Outcome != nil {
			bodies = append(bodies, g.Outcome)
		}
	}
	for _, body := range bodies {
		var p core.DailyReport
		if err := json.Unmarshal(body, &p); err != nil {
			return err
		}
		add(&report, p)
	}
	for i := range report.Responses {
		report.Responses[i].ID = fmt.Sprintf("resp-%d", i+1)
	}
	for i := range report.StaffEngaged {
		report.StaffEngaged[i].ID = fmt.Sprintf("eng-%d", i+1)
	}
	for i := range report.Reminders {
		report.Reminders[i].ID = fmt.Sprintf("rem-%d", i+1)
	}
	for i := range report.CallTasks {
		report.CallTasks[i].ID = fmt.Sprintf("call-%d", i+1)
	}
	for i := range report.Exceptions {
		report.Exceptions[i].ID = fmt.Sprintf("exc-%d", i+1)
	}
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	// "running" also tells our copy of Clio to stand aside (internal/sync).
	status := "completed"
	if report.Checking > 0 {
		status = "running"
	}
	if _, err := tx.Exec(ctx, "update daily_runs set status = $2, finished_at = $3, report = $4 where id = $1",
		r.id, status, report.CheckedAt, body); err != nil {
		return err
	}
	if status != "completed" {
		return nil
	}
	// Once a day: that the monitor has been through every follow-up that was due. What it did
	// about each one has its own record.
	var told bool
	if err := tx.QueryRow(ctx, "select exists (select from audit_events where event_type = $1 and resource_id = $2)",
		firstCheck, r.id).Scan(&told); err != nil || told {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{
		Type: firstCheck, ResourceType: "daily_report", ResourceID: r.id,
		Summary: fmt.Sprintf("Checked the follow-up tasks of %s for the first time that day.", r.date),
		Metadata: map[string]any{"reminders": len(report.Reminders), "call_tasks": len(report.CallTasks),
			"responses": len(report.Responses), "exceptions": len(report.Exceptions), "errors": len(report.Errors)},
	})
}

// firstCheck is the audit event of the first complete check of a day.
const firstCheck = "followup.first_check"

// savedNames returns the matter and the task names of a group as last saved.
func savedNames(ctx context.Context, tx pgx.Tx, groupID string) (matter, tasks string, err error) {
	var m core.Matter
	err = tx.QueryRow(ctx, `
		select coalesce(m.provider_matter_id, ''), coalesce(m.display_reference, ''), coalesce(m.description, ''),
		       coalesce((select string_agg(t.name, '; ' order by t.provider_task_id) from clio_tasks t
		                 where t.provider_task_id = any(g.provider_task_ids)), '')
		from follow_up_groups g left join matters m on m.provider_matter_id = g.provider_matter_id
		where g.id = $1`, groupID).Scan(&m.ProviderID, &m.DisplayNumber, &m.Description, &tasks)
	return matterLabel(m), tasks, err
}

func matterLabel(m core.Matter) string {
	number, description := oneLine(m.DisplayNumber), oneLine(m.Description)
	switch {
	case number == "" && description == "":
		return "Unknown matter"
	case number == "" || description == "":
		return number + description
	}
	return number + " · " + description
}

func personLabel(p rules.Person) string {
	switch {
	case p.Kind == rules.PersonClient:
		return p.Name + " (client)"
	case p.Role != "":
		return p.Name + " (" + p.Role + ")"
	}
	return p.Name
}

func taskNames(tasks []core.Task) string {
	return joined(tasks, func(t core.Task) string { return t.Name })
}

// joined lists one text per task, each once.
func joined(tasks []core.Task, text func(core.Task) string) string {
	var out []string
	for _, t := range tasks {
		if s := oneLine(text(t)); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return strings.Join(out, "; ")
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// shortDates writes "Dec 18, Dec 21 and Dec 22".
func shortDates(dates []core.Date) string {
	var out []string
	for _, d := range dates {
		out = append(out, shortDate(d))
	}
	if len(out) > 1 {
		return strings.Join(out[:len(out)-1], ", ") + " and " + out[len(out)-1]
	}
	return strings.Join(out, "")
}

func shortDate(d core.Date) string { return d.At(0, 0, time.UTC).Format("Jan 2") }
