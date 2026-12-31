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
	"luxora/backend/internal/rules"
	"luxora/backend/migrations"
)

// The answers to GET requests. Lists are never nil, because the web app expects [] and not null.

func (s *Server) dailyReport(r *http.Request) (any, error) {
	var day *core.Date
	if text := r.URL.Query().Get("date"); text != "" {
		d, err := core.ParseDate(text)
		// PostgreSQL has no year 0.
		if err != nil || d.Year < 1 {
			return nil, &apiError{status: http.StatusBadRequest, code: "bad_request", message: "The date must be a day such as 2026-12-23."}
		}
		day = &d
	}
	var saved string
	var mailbox chosen
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) (err error) {
		if mailbox, err = chosenMailbox(ctx, tx, r, user); err != nil {
			return err
		}
		// The report of the day so far: the follow-up monitor writes it again whenever it
		// learns something. A day whose first check has not ended has none yet.
		err = tx.QueryRow(ctx, `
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
		Mailboxes: []core.ReportMailbox{},
	}
	if err := json.Unmarshal([]byte(saved), &report); err != nil {
		return nil, fmt.Errorf("api: a saved daily report cannot be read: %w", err)
	}
	for i := range report.Reminders {
		if report.Reminders[i].Of == 0 {
			report.Reminders[i].Of = rules.DefaultReminderDays // written when it was three for every firm
		}
	}
	if !mailbox.all {
		report = reportOf(report, mailbox)
	}
	return report, nil
}

// chosen is the mailboxes whose work an answer holds: every mailbox, or some of them.
//
// It is what the person may see, narrowed to one mailbox when the request names one. A staff
// member whom an administrator limited to chosen mailboxes never gets more than those, whatever
// the request asks for (PRD section 5; DECISIONS.md 11.6).
type chosen struct {
	all bool     // every mailbox of the firm, and whatever names none
	ids []string // otherwise: our ids of the mailboxes
	// withDefault: what names no mailbox belongs to the default mailbox. That is everything from
	// the time when one mailbox did all the work.
	withDefault bool
}

func (c chosen) has(mailboxID string) bool {
	return c.all || slices.Contains(c.ids, mailboxID) || mailboxID == "" && c.withDefault
}

// mayUse reads which mailboxes the person may see the work of. Administrators see every mailbox,
// and so does a staff member whom nobody limited.
func mayUse(ctx context.Context, tx pgx.Tx, user core.User) (chosen, error) {
	if user.Role == core.RoleAdministrator {
		return chosen{all: true}, nil
	}
	var c chosen
	err := tx.QueryRow(ctx, `
		select u.all_mailboxes,
		       coalesce(array_agg(i.id::text order by i.id) filter (where i.id is not null), '{}'),
		       coalesce(bool_or(i.is_default), false)
		from users u
		left join user_mailboxes m on m.user_id = u.id
		left join integrations i on i.id = m.integration_id and i.provider = 'gmail'
		where u.id = $1 group by u.id`, user.ID).Scan(&c.all, &c.ids, &c.withDefault)
	if c.all {
		c.ids, c.withDefault = nil, false
	}
	return c, err
}

// chosenMailbox reads ?mailbox=<id> and returns the mailboxes the answer is about: the one that
// was asked for, or all that the person may see. The id must be one of the firm's Gmail
// mailboxes, and one that the person may see: anything else finds nothing, as another firm's id
// does everywhere.
func chosenMailbox(ctx context.Context, tx pgx.Tx, r *http.Request, user core.User) (chosen, error) {
	allowed, err := mayUse(ctx, tx, user)
	if err != nil {
		return chosen{}, err
	}
	id := r.URL.Query().Get("mailbox")
	if id == "" {
		return allowed, nil
	}
	if !uuidPattern.MatchString(id) {
		return chosen{}, errNotFound
	}
	c := chosen{}
	err = tx.QueryRow(ctx, "select id::text, is_default from integrations where id = $1 and provider = 'gmail'", id).Scan(&id, &c.withDefault)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !allowed.has(id) {
		return chosen{}, errNotFound
	}
	c.ids = []string{id}
	return c, err
}

// itemAllowed says whether the person may see the review item with this number, by the mailbox
// it belongs to. An item of a mailbox that is not theirs is not there for them: errNotFound. An
// item that does not exist passes, and the caller says so itself.
func itemAllowed(ctx context.Context, tx pgx.Tx, user core.User, number int64) error {
	allowed, err := mayUse(ctx, tx, user)
	if err != nil || allowed.all {
		return err
	}
	var mailboxID string
	err = tx.QueryRow(ctx, "select coalesce(integration_id::text, '') from review_items where number = $1", number).Scan(&mailboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err == nil && !allowed.has(mailboxID) {
		return errNotFound
	}
	return err
}

// keep returns the lines of one mailbox.
func keep[T any](lines []T, mailbox chosen, of func(T) string) []T {
	out := []T{}
	for _, line := range lines {
		if mailbox.has(of(line)) {
			out = append(out, line)
		}
	}
	return out
}

// reportOf narrows a day's report to some mailboxes: their lines, their counts, and the failures
// that concern them. The number of tasks read from Clio stays the whole firm's: tasks are not
// read by mailbox. A failure of Clio or the AI concerns every mailbox.
func reportOf(r core.DailyReport, mailbox chosen) core.DailyReport {
	r.Errors = slices.DeleteFunc(slices.Clone(r.Errors), func(e core.ReportError) bool { return e.MailboxID != "" && !mailbox.has(e.MailboxID) })
	r.Errors = append([]core.ReportError{}, r.Errors...)
	r.Responses = keep(r.Responses, mailbox, func(l core.ReportResponse) string { return l.MailboxID })
	r.StaffEngaged = keep(r.StaffEngaged, mailbox, func(l core.ReportEngagement) string { return l.MailboxID })
	r.Reminders = keep(r.Reminders, mailbox, func(l core.ReportReminder) string { return l.MailboxID })
	r.CallTasks = keep(r.CallTasks, mailbox, func(l core.ReportCallTask) string { return l.MailboxID })
	r.Exceptions = keep(r.Exceptions, mailbox, func(l core.ReportException) string { return l.MailboxID })
	if len(r.Mailboxes) == 0 {
		// Written before mailboxes were told apart: all of it was the default mailbox's work.
		if !mailbox.withDefault {
			r.Checking, r.Counts = 0, core.ReportCounts{TasksRetrieved: r.Counts.TasksRetrieved}
		}
		r.Mailboxes = []core.ReportMailbox{}
		return r
	}
	r.Mailboxes = keep(r.Mailboxes, mailbox, func(m core.ReportMailbox) string { return m.MailboxID })
	r.Checking, r.Counts = 0, core.ReportCounts{TasksRetrieved: r.Counts.TasksRetrieved}
	for _, m := range r.Mailboxes {
		r.Checking += m.Checking
		r.Counts.FollowUpsKept += m.Counts.FollowUpsKept
		r.Counts.FollowUpsSkipped += m.Counts.FollowUpsSkipped
		r.Counts.FollowUpsNotProcessed += m.Counts.FollowUpsNotProcessed
	}
	return r
}

// mailboxes lists the firm's Gmail mailboxes that the person may see the work of: the names that
// the mailbox switcher shows. What an administrator sees of a connection is GET /v1/connections.
func (s *Server) mailboxes(r *http.Request) (any, error) {
	type answer struct {
		ID        string  `json:"id"`
		Name      string  `json:"name"`
		Account   *string `json:"account"`
		Status    string  `json:"status"`
		IsDefault bool    `json:"isDefault"`
	}
	out := []answer{}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		allowed, err := mayUse(ctx, tx, user)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			select id::text, name, case when status <> 'not_connected' then nullif(account_reference, '') end, status, is_default
			from integrations where provider = 'gmail' and ($1 or id::text = any($2))
			order by is_default desc, name, id`, allowed.all, allowed.ids)
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[answer])
		out = append(out, found...)
		return err
	})
	return out, err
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
	// IsDefault marks the one mailbox that follow-up reminders are drafted in for every matter
	// that no other mailbox handles.
	IsDefault bool `json:"isDefault"`
	// HandlesFields are the Clio matter fields this mailbox handles: a matter with Yes in one of
	// them is followed up from here. Always empty for Clio.
	HandlesFields []string `json:"handlesFields"`
	// SendReminders and SendAnswers are the mailbox's two switches of automatic sending (PRD
	// FR-09). Always false for Clio.
	SendReminders bool `json:"sendReminders"`
	SendAnswers   bool `json:"sendAnswers"`
	// CanRemove is what DELETE /v1/connections/{id} would answer.
	CanRemove bool `json:"canRemove"`
	// CanRemoveOnceDisconnected is what DELETE would answer after this mailbox has been
	// disconnected. Always false for a mailbox that is not connected, and for Clio.
	CanRemoveOnceDisconnected bool `json:"canRemoveOnceDisconnected"`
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
			       status, status_note, scopes, last_successful_sync_at, is_default, handles_fields,
			       send_reminders, send_answers, `+removable+`, `+removableOnceDisconnected+`
			from integrations order by provider = 'clio', is_default desc, name, id`)
		if err != nil {
			return err
		}
		var c connectionAnswer
		var note string
		_, err = pgx.ForEachRow(rows, []any{&c.ID, &c.Provider, &c.Name, &c.Account, &c.Status, &note, &c.Permissions,
			&c.LastCheckedAt, &c.IsDefault, &c.HandlesFields, &c.SendReminders, &c.SendAnswers, &c.CanRemove, &c.CanRemoveOnceDisconnected}, func() error {
			item := c
			if item.Provider == "clio" {
				item.Provider = "Clio"
				item.CheckedEvery = "Checked every 15 minutes during business hours"
			} else {
				item.Provider = "Gmail"
				item.CheckedEvery = fmt.Sprintf("Checked every %d seconds", firm.GmailPollSeconds)
			}
			if note == "" && item.IsDefault && item.Status == "connected" {
				note = "Reminders are sent from this mailbox."
			}
			if note != "" {
				text := note
				item.Note = &text
			}
			item.Permissions = append([]string{}, item.Permissions...)
			item.HandlesFields = append([]string{}, item.HandlesFields...)
			item.LastCheckedAt = utc(item.LastCheckedAt)
			answer.Connections = append(answer.Connections, item)
			return nil
		})
		if err != nil {
			return err
		}
		// Both labels of every mailbox that reminders are written in, checked or not, and any
		// other that was checked.
		rows, err = tx.Query(ctx, `
			select n.name, coalesce(l.found, false), i.account_reference
			from integrations i
			cross join unnest($1::text[]) with ordinality as n (name, position)
			left join gmail_labels l on l.integration_id = i.id and l.label_name = n.name
			where i.provider = 'gmail' and i.status <> 'not_connected' and i.account_reference <> ''
			  and (i.is_default or i.handles_fields <> '{}' or l.integration_id is not null)
			order by i.is_default desc, i.name, i.id, n.position`,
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
		// AllMailboxes is false for a staff member whom an administrator limited to Mailboxes,
		// our ids of the mailboxes they see the work of. An administrator always sees every
		// mailbox, whatever is saved here.
		AllMailboxes bool     `json:"allMailboxes"`
		Mailboxes    []string `json:"mailboxes"`
		// HasPassword is whether the person can sign in with a password too. Nobody can read it.
		HasPassword bool `json:"hasPassword"`
	}
	out := []answer{}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		rows, err := tx.Query(ctx, `
			select u.id::text, u.name, u.email, u.role, u.last_sign_in_at, u.all_mailboxes or u.role = 'administrator',
			       coalesce((select array_agg(m.integration_id::text order by i.name, i.id)
			                 from user_mailboxes m join integrations i on i.id = m.integration_id
			                 where m.user_id = u.id and not u.all_mailboxes and u.role <> 'administrator'), '{}'),
			       u.password_hash is not null
			from users u where u.role <> 'none' order by u.role, u.name, u.email`)
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[answer])
		for i := range found {
			found[i].LastSignInAt = utc(found[i].LastSignInAt)
			found[i].Mailboxes = append([]string{}, found[i].Mailboxes...)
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
