package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/migrations"
)

// The answers to GET requests. Lists are never nil, because the web app expects [] and not null.

func (s *Server) dailyReport(r *http.Request) (any, error) {
	var day *core.Date
	if text := r.URL.Query().Get("date"); text != "" {
		d, err := core.ParseDate(text)
		if err != nil {
			return nil, &apiError{status: http.StatusBadRequest, code: "bad_request", message: "The date must be a day such as 2026-12-23."}
		}
		day = &d
	}
	var saved string
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		// The report of the day so far: the follow-up monitor writes it again whenever it
		// learns something. A day whose first check has not ended has none yet.
		err := tx.QueryRow(ctx, `
			select report::text from daily_runs
			where report <> '{}' and ($1::date is null or run_date = $1)
			order by run_date desc limit 1`, day).Scan(&saved)
		if errors.Is(err, pgx.ErrNoRows) {
			return &apiError{status: http.StatusNotFound, code: "no_report", message: "There is no daily report for this day yet."}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	// A saved report was written by the version that ran on its day. It is read into the
	// report of today, so that it is answered with every field that was added since ("sent"
	// on a reminder, for one) and every list is a list. Passed on as it was saved, an older
	// report lacks what the web app expects, and the screen fails.
	report := core.DailyReport{
		Errors: []core.ReportError{}, Responses: []core.ReportResponse{}, StaffEngaged: []core.ReportEngagement{},
		Reminders: []core.ReportReminder{}, CallTasks: []core.ReportCallTask{}, Exceptions: []core.ReportException{},
	}
	if err := json.Unmarshal([]byte(saved), &report); err != nil {
		return nil, fmt.Errorf("api: a saved daily report cannot be read: %w", err)
	}
	return report, nil
}

type connectionAnswer struct {
	ID            string     `json:"id"`
	Provider      string     `json:"provider"`
	Name          string     `json:"name"`
	Account       *string    `json:"account"`
	Status        string     `json:"status"`
	Note          *string    `json:"note"`
	Permissions   []string   `json:"permissions"`
	LastCheckedAt *time.Time `json:"lastCheckedAt"`
	CheckedEvery  string     `json:"checkedEvery"`
	// SendsReminders marks the one mailbox that follow-up reminders are drafted in.
	SendsReminders bool `json:"sendsReminders"`
	// CanRemove is what DELETE /v1/connections/{id} would answer.
	CanRemove bool `json:"canRemove"`
}

type labelAnswer struct {
	Label   core.GmailLabel `json:"label"`
	Found   bool            `json:"found"`
	Mailbox string          `json:"mailbox"`
}

func (s *Server) connections(r *http.Request) (any, error) {
	answer := struct {
		Connections []connectionAnswer `json:"connections"`
		Labels      []labelAnswer      `json:"labels"`
	}{[]connectionAnswer{}, []labelAnswer{}}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		// The account of a disconnected mailbox stays in the database, because the rules still
		// need it to recognise the firm's own old messages.
		rows, err := tx.Query(ctx, `
			select id::text, provider, name, case when status <> 'not_connected' then nullif(account_reference, '') end,
			       status, status_note, scopes, last_successful_sync_at, sends_reminders, `+removable+`
			from integrations order by provider = 'clio', sends_reminders desc, name, id`)
		if err != nil {
			return err
		}
		var c connectionAnswer
		var note string
		_, err = pgx.ForEachRow(rows, []any{&c.ID, &c.Provider, &c.Name, &c.Account, &c.Status, &note, &c.Permissions,
			&c.LastCheckedAt, &c.SendsReminders, &c.CanRemove}, func() error {
			item := c
			if item.Provider == "clio" {
				item.Provider = "Clio"
				item.CheckedEvery = "Checked every 15 minutes during business hours"
			} else {
				item.Provider = "Gmail"
				item.CheckedEvery = fmt.Sprintf("Checked every %d seconds", firm.GmailPollSeconds)
			}
			if note == "" && item.SendsReminders && item.Status == "connected" {
				note = "Reminders are sent from this mailbox."
			}
			if note != "" {
				text := note
				item.Note = &text
			}
			item.Permissions = append([]string{}, item.Permissions...)
			item.LastCheckedAt = utc(item.LastCheckedAt)
			answer.Connections = append(answer.Connections, item)
			return nil
		})
		if err != nil {
			return err
		}
		// Both labels of the mailbox that reminders are sent from, checked or not, and any other
		// that was checked.
		rows, err = tx.Query(ctx, `
			select n.name, coalesce(l.found, false), i.account_reference
			from integrations i
			cross join unnest($1::text[]) with ordinality as n (name, position)
			left join gmail_labels l on l.integration_id = i.id and l.label_name = n.name
			where i.provider = 'gmail' and i.status <> 'not_connected' and i.account_reference <> ''
			  and (i.sends_reminders or l.integration_id is not null)
			order by i.sends_reminders desc, i.name, i.id, n.position`,
			[]string{string(core.LabelTaskDraft), string(core.LabelEmailReplies)})
		if err != nil {
			return err
		}
		labels, err := pgx.CollectRows(rows, pgx.RowToStructByPos[labelAnswer])
		answer.Labels = append(answer.Labels, labels...)
		return err
	})
	return answer, err
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func (s *Server) users(r *http.Request) (any, error) {
	type answer struct {
		ID           string     `json:"id"`
		Name         string     `json:"name"`
		Email        string     `json:"email"`
		Role         string     `json:"role"`
		LastSignInAt *time.Time `json:"lastSignInAt"`
	}
	out := []answer{}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		rows, err := tx.Query(ctx, "select id::text, name, email, role, last_sign_in_at from users where role <> 'none' order by role, name, email")
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[answer])
		for i := range found {
			found[i].LastSignInAt = utc(found[i].LastSignInAt)
		}
		out = append(out, found...)
		return err
	})
	return out, err
}

func (s *Server) auditEvents(r *http.Request) (any, error) {
	type answer struct {
		ID        string    `json:"id"`
		CreatedAt time.Time `json:"createdAt"`
		ActorType string    `json:"actorType"`
		Actor     string    `json:"actor"`
		Event     string    `json:"event"`
		Resource  string    `json:"resource"`
		Details   string    `json:"details"`
	}
	out := []answer{}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		rows, err := tx.Query(ctx, `
			select id::text, created_at, actor_type, actor_name, event_type, resource_type, resource_id, summary
			from audit_events order by created_at desc, id limit 500`)
		if err != nil {
			return err
		}
		var a answer
		var kind, id string
		_, err = pgx.ForEachRow(rows, []any{&a.ID, &a.CreatedAt, &a.ActorType, &a.Actor, &a.Event, &kind, &id, &a.Details}, func() error {
			item := a
			item.CreatedAt = item.CreatedAt.UTC()
			item.Resource = resourceText(kind, id)
			out = append(out, item)
			return nil
		})
		return err
	})
	return out, err
}

// resourceText names what an audit event is about, such as "Review R-1042".
func resourceText(kind, id string) string {
	switch kind {
	case "review_item":
		kind = "review"
	case "settings":
		return "Firm settings"
	}
	// Our own long ids mean nothing to a person. The event's details name the record.
	if uuidPattern.MatchString(id) {
		id = ""
	}
	return strings.TrimSpace(sentence(kind) + " " + id)
}

// sentence turns a name such as "apply_gmail_label" into "Apply gmail label".
func sentence(name string) string {
	name = strings.ReplaceAll(name, "_", " ")
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

var riverJobs = pgx.Identifier{migrations.QueueSchema, "river_job"}.Sanitize()

func (s *Server) failedJobs(r *http.Request) (any, error) {
	type answer struct {
		ID          string    `json:"id"`
		Kind        string    `json:"kind"`
		Target      string    `json:"target"`
		Attempts    int       `json:"attempts"`
		MaxAttempts int       `json:"maxAttempts"`
		LastError   string    `json:"lastError"`
		FailedAt    time.Time `json:"failedAt"`
	}
	out := []answer{}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		// River's tables have no row-level security: the firm_id condition is the separation.
		rows, err := tx.Query(ctx, `
			select id, kind, args, attempt, max_attempts,
			       left(coalesce(errors[array_upper(errors, 1)]->>'error', ''), 300), coalesce(finalized_at, created_at)
			from `+riverJobs+`
			where state in ('discarded', 'cancelled') and args->>'firm_id' = $1
			order by finalized_at desc, id desc limit 500`, user.FirmID)
		if err != nil {
			return err
		}
		var a answer
		var id int64
		var args map[string]any
		_, err = pgx.ForEachRow(rows, []any{&id, &a.Kind, &args, &a.Attempts, &a.MaxAttempts, &a.LastError, &a.FailedAt}, func() error {
			item := a
			item.ID, item.Kind, item.Target = fmt.Sprintf("J-%d", id), sentence(a.Kind), targetText(args)
			item.FailedAt = item.FailedAt.UTC()
			out = append(out, item)
			args = nil
			return nil
		})
		return err
	})
	return out, err
}

// targetText says what a failed job was about, from its arguments, which by our convention hold
// ids only.
func targetText(args map[string]any) string {
	if id, ok := args["review_id"].(string); ok {
		return "Review " + id
	}
	var parts []string
	for name, value := range args {
		if name == "firm_id" {
			continue
		}
		switch value.(type) {
		case string, float64, bool:
			parts = append(parts, fmt.Sprintf("%s %v", sentence(strings.TrimSuffix(name, "_id")), value))
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, ", ")
}
