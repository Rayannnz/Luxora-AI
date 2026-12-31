package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/rules"
)

// The Matters and Tasks screens. They only read Clio: nothing here changes anything there. What a
// person can set for a task is its custom reminder, which is ours (taskreminders.go).
//
// ponytail: every page is read from Clio when it is opened, one request for a list and up to
// five for one matter, out of the about 50 a minute that Clio allows the firm and that the worker
// shares. Keep a copy of the matters and tasks in our database when that hurts.

// matterAnswer is one matter of the firm in Clio. Text and status are Clio's, as Clio sends them.
type matterAnswer struct {
	ID                  string     `json:"id"` // Clio's
	Number              string     `json:"number"`
	Name                string     `json:"name"` // Clio's description of the matter
	Client              string     `json:"client"`
	ResponsibleAttorney string     `json:"responsibleAttorney"`
	Status              string     `json:"status"`
	PracticeArea        string     `json:"practiceArea"`
	OpenedOn            *core.Date `json:"openedOn"`
	PendingOn           *core.Date `json:"pendingOn"`
	ClosedOn            *core.Date `json:"closedOn"`
	ClioURL             string     `json:"clioUrl"`
}

type mattersAnswer struct {
	Matters []matterAnswer `json:"matters"`
	Page    int            `json:"page"`
	HasMore bool           `json:"hasMore"`
}

type matterDetailAnswer struct {
	matterAnswer
	CustomFields []customFieldAnswer   `json:"customFields"`
	Contacts     []matterContactAnswer `json:"contacts"`
	Tasks        []taskAnswer          `json:"tasks"`
	// MoreTasks is true when the matter has more tasks in Clio than are listed.
	MoreTasks bool      `json:"moreTasks"`
	Today     core.Date `json:"today"` // the firm's date
}

type customFieldAnswer struct {
	Name  string `json:"name"`
	Value string `json:"value"` // "" when the field has none
}

type matterContactAnswer struct {
	Name     string `json:"name"`
	Role     string `json:"role"` // "" when Clio has none
	IsClient bool   `json:"isClient"`
	Email    string `json:"email"`
	Phone    string `json:"phone"`
}

// taskAnswer is one task of the firm in Clio.
type taskAnswer struct {
	ID           string     `json:"id"` // Clio's
	Name         string     `json:"name"`
	MatterID     string     `json:"matterId"` // Clio's; "" for a task without a matter
	MatterNumber string     `json:"matterNumber"`
	MatterName   string     `json:"matterName"`
	Assignee     string     `json:"assignee"`
	DueOn        *core.Date `json:"dueOn"`
	CreatedAt    *time.Time `json:"createdAt"`
	// Status is the text Clio sends, unchanged.
	Status string `json:"status"`
	// Overdue is ours: not complete, and due before today in the firm's timezone.
	Overdue bool `json:"overdue"`
	// Lexora is what our follow-up monitor last did with the task. It is not Clio's status.
	// Null when we hold nothing about the task that the person may see.
	Lexora *lexoraNote `json:"lexora"`
	// Reminder is the custom reminder that is set for the task and not written yet, or null.
	Reminder *reminderAnswer `json:"reminder"`
	// CanSetReminder says that Lexora follows the task and the person may see its mailbox.
	CanSetReminder bool `json:"canSetReminder"`
	// ClioURL opens the task's matter in Clio. Null for a task without a matter.
	ClioURL *string `json:"clioUrl"`
}

type lexoraNote struct {
	On   core.Date `json:"on"`
	Text string    `json:"text"` // a sentence of ours
}

type tasksAnswer struct {
	Tasks   []taskAnswer `json:"tasks"`
	Page    int          `json:"page"`
	HasMore bool         `json:"hasMore"`
	Today   core.Date    `json:"today"` // the firm's date
}

// matterOrders are the orders of the matters list, each with Clio's name of it.
var matterOrders = map[string]string{
	"number": "display_number(asc)", "-number": "display_number(desc)",
	"client": "client.name(asc)", "-client": "client.name(desc)",
	"attorney": "responsible_attorney.name(asc)", "-attorney": "responsible_attorney.name(desc)",
	"practiceArea": "practice_area.name(asc)", "-practiceArea": "practice_area.name(desc)",
	"opened": "open_date(asc)", "-opened": "open_date(desc)",
}

func (s *Server) matters(r *http.Request) (any, error) {
	query := r.URL.Query()
	filter := clio.MatterFilter{Status: query.Get("status"), Order: matterOrders[cmp.Or(query.Get("sort"), "-opened")]}
	if !slices.Contains([]string{"", "open", "pending", "closed"}, filter.Status) || filter.Order == "" {
		return nil, errUnknownView
	}
	var err error
	if filter.Query, filter.Page, err = searchAndPage(query); err != nil {
		return nil, err
	}
	client, err := s.Connectors.Clio(r.Context(), UserFrom(r.Context()).FirmID)
	if err != nil {
		return nil, s.clioFailed(err)
	}
	rows, more, err := client.ListMatters(r.Context(), filter)
	if err != nil {
		return nil, s.clioFailed(err)
	}
	out := mattersAnswer{Matters: []matterAnswer{}, Page: filter.Page, HasMore: more}
	for _, row := range rows {
		out.Matters = append(out.Matters, matterOf(row))
	}
	return out, nil
}

func matterOf(m clio.MatterRow) matterAnswer {
	return matterAnswer{ID: m.ID, Number: oneLine(m.Number), Name: oneLine(m.Description), Client: oneLine(m.Client),
		ResponsibleAttorney: oneLine(m.ResponsibleAttorney), Status: m.Status, PracticeArea: oneLine(m.PracticeArea),
		OpenedOn: m.Opened, PendingOn: m.Pending, ClosedOn: m.Closed, ClioURL: m.WebURL}
}

// clioID is the form of an id in Clio. Another text names nothing.
var clioID = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)

func (s *Server) matter(r *http.Request) (any, error) {
	id := r.PathValue("id")
	if !clioID.MatchString(id) {
		return nil, errNotFound
	}
	ctx := r.Context()
	client, err := s.Connectors.Clio(ctx, UserFrom(ctx).FirmID)
	if err != nil {
		return nil, s.clioFailed(err)
	}
	m, err := client.Matter(ctx, id)
	if err != nil {
		return nil, s.clioFailed(err)
	}
	contacts, err := client.RelatedContacts(ctx, id)
	if err != nil {
		return nil, s.clioFailed(err)
	}
	rows, more, err := client.ListTasks(ctx, clio.TaskFilter{MatterID: id, Order: "due_at(asc)", Page: 1})
	if err != nil {
		return nil, s.clioFailed(err)
	}
	out := matterDetailAnswer{matterAnswer: matterOf(m.MatterRow), CustomFields: []customFieldAnswer{}, Contacts: []matterContactAnswer{}, MoreTasks: more}
	for _, f := range m.CustomFields {
		out.CustomFields = append(out.CustomFields, customFieldAnswer{Name: oneLine(f.Name), Value: f.Value})
	}
	for _, c := range contacts {
		out.Contacts = append(out.Contacts, matterContactAnswer{Name: oneLine(c.Name), Role: oneLine(c.Role), IsClient: c.IsClient,
			Email: oneLine(c.Email), Phone: oneLine(c.Phone)})
	}
	out.Tasks, out.Today, err = s.tasksOf(r, rows)
	return out, err
}

func (s *Server) tasks(r *http.Request) (any, error) {
	query := r.URL.Query()
	view := query.Get("view")
	filter := clio.TaskFilter{Order: "due_at(asc)"}
	switch view {
	case "", "all":
		filter.Order = "id(desc)" // the newest first
	case "pending", "in_progress":
		filter.Status = view
	case "completed":
		filter.Status, filter.Order = "complete", "completed_at(desc)"
	case "overdue":
		today, err := s.firmToday(r)
		if err != nil {
			return nil, err
		}
		filter.DueBefore = &today
	default:
		return nil, errUnknownView
	}
	var err error
	if filter.Query, filter.Page, err = searchAndPage(query); err != nil {
		return nil, err
	}
	client, err := s.Connectors.Clio(r.Context(), UserFrom(r.Context()).FirmID)
	if err != nil {
		return nil, s.clioFailed(err)
	}
	rows, more, err := client.ListTasks(r.Context(), filter)
	var status *clio.StatusError
	if view == "in_progress" && errors.As(err, &status) && status.Code >= 400 && status.Code < 500 {
		// Clio's documentation: "Users without advanced tasks enabled may only specify 'complete'
		// or 'pending'."
		return nil, &apiError{status: http.StatusConflict, code: "view_not_available",
			message: "Clio did not accept this view. A Clio account without advanced tasks has only pending and complete tasks. Choose another tab."}
	}
	if err != nil {
		return nil, s.clioFailed(err)
	}
	tasks, today, err := s.tasksOf(r, rows)
	return tasksAnswer{Tasks: tasks, Page: filter.Page, HasMore: more, Today: today}, err
}

func (s *Server) firmToday(r *http.Request) (today core.Date, err error) {
	err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		today, err = s.todayIn(ctx, tx)
		return err
	})
	return today, err
}

func (s *Server) todayIn(ctx context.Context, tx pgx.Tx) (core.Date, error) {
	firm, err := db.LoadFirm(ctx, tx)
	if err != nil {
		return core.Date{}, err
	}
	return s.dayOf(firm)
}

// dayOf is today at the firm.
func (s *Server) dayOf(firm core.Firm) (core.Date, error) {
	loc, err := firm.Location()
	if err != nil {
		return core.Date{}, err
	}
	return core.On(s.Clock.Now(), loc), nil
}

// tasksOf adds to Clio's tasks what is ours: whether each is overdue, what the follow-up monitor
// did with it, and its custom reminder. today is the firm's date.
func (s *Server) tasksOf(r *http.Request, rows []clio.TaskRow) (out []taskAnswer, today core.Date, err error) {
	out = []taskAnswer{}
	err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		if today, err = s.dayOf(firm); err != nil {
			return err
		}
		allowed, err := mayUse(ctx, tx, user)
		if err != nil {
			return err
		}
		notes, err := lexoraNotes(ctx, tx, allowed, today, rows)
		if err != nil {
			return err
		}
		ids := make([]string, len(rows))
		for i, row := range rows {
			ids[i] = row.ID
		}
		ours, err := followedTasks(ctx, tx, ids)
		if err != nil {
			return err
		}
		for _, row := range rows {
			t := taskAnswer{ID: row.ID, Name: oneLine(row.Name), MatterID: row.MatterID, MatterNumber: oneLine(row.MatterNumber),
				MatterName: oneLine(row.MatterDescription), Assignee: oneLine(row.Assignee), DueOn: row.Due, CreatedAt: utc(row.CreatedAt),
				Status: row.Status, Overdue: !row.Complete && row.Due != nil && row.Due.Before(today)}
			if note, ok := notes[row.ID]; ok {
				t.Lexora = &note
			}
			if f, known := ours.tasks[row.ID]; known && !row.Complete && allowed.has(ours.mailbox(firm, f)) {
				// Our copy can be some minutes old, and Clio's answer is not.
				f.task.Name, f.task.DueDate = row.Name, row.Due
				t.CanSetReminder = ours.whyNot(firm, f, today) == ""
				if f.reminder != nil && f.reminder.WrittenOn == nil {
					t.Reminder = &reminderAnswer{On: f.reminder.On, SetBy: f.reminder.SetBy}
				}
			}
			if row.WebURL != "" {
				t.ClioURL = &row.WebURL
			}
			out = append(out, t)
		}
		return nil
	})
	return out, today, err
}

// lexoraNotes says for each task what the follow-up monitor last did with it, from the record of
// each follow-up (follow_up_groups) and from the last check of the tasks (daily_runs.collected).
// A follow-up is the work of a mailbox: a person who may not see that mailbox gets no note
// (DECISIONS.md 11.6).
//
// ponytail: it reads every follow-up of the firm to find these tasks. An index on
// provider_task_ids (gin) helps when a firm has years of them.
func lexoraNotes(ctx context.Context, tx pgx.Tx, allowed chosen, today core.Date, tasks []clio.TaskRow) (map[string]lexoraNote, error) {
	notes := map[string]lexoraNote{}
	complete := map[string]bool{}
	ids := []string{}
	for _, t := range tasks {
		ids = append(ids, t.ID)
		complete[t.ID] = t.Complete
	}
	rows, err := tx.Query(ctx, `
		select t.id, r.run_date, g.status, g.outcome, coalesce(g.integration_id::text, '')
		from follow_up_groups g join daily_runs r on r.id = g.daily_run_id, unnest(g.provider_task_ids) t (id)
		where t.id = any($1)
		order by r.run_date desc, g.looked_at desc nulls first, g.position desc`, ids)
	if err != nil {
		return nil, err
	}
	var id, status, mailbox string
	var day core.Date
	var outcome []byte
	if _, err := pgx.ForEachRow(rows, []any{&id, &day, &status, &outcome, &mailbox}, func() error {
		if _, have := notes[id]; have || !allowed.has(mailbox) {
			return nil
		}
		var did *core.DailyReport
		if outcome != nil {
			if err := json.Unmarshal(outcome, &did); err != nil {
				return fmt.Errorf("api: the record of a follow-up cannot be read: %w", err)
			}
		}
		if text := whatLexoraDid(did, complete[id], day == today); text != "" {
			notes[id] = lexoraNote{On: day, Text: text}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// A task that the check itself left out has no follow-up. The report names it by its name
	// and its matter: enough, because the reason is the same for every such task of the matter.
	var saved []byte
	err = tx.QueryRow(ctx, "select run_date, collected from daily_runs where collected is not null order by run_date desc limit 1").Scan(&day, &saved)
	if errors.Is(err, pgx.ErrNoRows) {
		return notes, nil
	}
	if err != nil {
		return nil, err
	}
	var check core.DailyReport
	if err := json.Unmarshal(saved, &check); err != nil {
		return nil, fmt.Errorf("api: the last check of the tasks cannot be read: %w", err)
	}
	for _, t := range tasks {
		if t.MatterID == "" || notes[t.ID].On.After(day) {
			continue
		}
		label := matterLabel(core.Matter{DisplayNumber: t.MatterNumber, Description: t.MatterDescription})
		for _, e := range check.Exceptions {
			// A custom reminder is one task's own, and a line names a task by its words only: the
			// answer has the reminder itself. The check looks only at open tasks that are due.
			if e.Kind != "custom_reminder" && e.Matter == label && e.Task == oneLine(t.Name) && allowed.has(e.MailboxID) && !t.Complete && t.Due != nil && !t.Due.After(day) {
				notes[t.ID] = lexoraNote{On: day, Text: leftOut(e)}
				break
			}
		}
	}
	return notes, nil
}

// whatLexoraDid is one follow-up's record in a sentence. did is nil until it was looked at.
func whatLexoraDid(did *core.DailyReport, taskComplete, isToday bool) string {
	if did == nil {
		if isToday {
			return "Waiting for today's check."
		}
		return "Not processed: the day ended before the check."
	}
	c := did.Counts
	switch {
	case c.FollowUpsSkipped > 0 && c.FollowUpsNotProcessed == 0 && len(did.Exceptions) == 0 && (c.FollowUpsKept == 0 || taskComplete):
		// One follow-up can be about several tasks. What was done for the others is not this one's.
		return "Skipped: the task was completed, moved or changed in Clio."
	case len(did.Responses) > 0 && did.Responses[0].NeedsStaffAction:
		return "An email came in that staff must look at."
	case len(did.Responses) > 0:
		return "The person has replied."
	case len(did.CallTasks) > 0:
		switch did.CallTasks[0].State {
		case "created":
			return "A call task was created in Clio."
		case "already_open":
			return "A call task was already open in Clio."
		}
		return "A call task was proposed in Review."
	case len(did.Reminders) > 0:
		verb, rem := "drafted in Gmail", did.Reminders[0]
		if rem.Sent {
			verb = "sent"
		}
		return fmt.Sprintf("Reminder %d of %d %s.", rem.ReminderDay, cmp.Or(rem.Of, rules.DefaultReminderDays), verb)
	case len(did.Exceptions) > 0:
		return leftOut(did.Exceptions[0])
	case len(did.StaffEngaged) > 0:
		return "No reminder: staff were already in touch."
	}
	return ""
}

// leftOut says why nothing was done, in our words. The detail of an excluded matter and of a
// failure is a sentence of our code; that of the others can quote Clio, so it is not used.
func leftOut(e core.ReportException) string {
	switch e.Kind {
	case "excluded_matter":
		return e.Detail
	case "integration_error":
		if strings.HasPrefix(e.Detail, "Not processed: ") {
			return e.Detail
		}
		return "Not processed: the AI could not judge the conversation. A person must look at it."
	case "no_thread":
		return "Not processed: no email conversation could be used. A person must look at it."
	case "person_unclear":
		return "Not processed: it is unclear who the task is about. A person must look at it."
	}
	return "Not processed: something in Clio is missing or unclear. A person must look at it."
}

var errUnknownView = &apiError{status: http.StatusBadRequest, code: "bad_request", message: "This view does not exist. Open the page again from the menu."}

// searchAndPage reads ?q= and ?page=.
func searchAndPage(query url.Values) (search string, page int, err error) {
	search = oneLine(query.Get("q"))
	if utf8.RuneCountInString(search) > 100 || !utf8.ValidString(search) {
		return "", 0, &apiError{status: http.StatusBadRequest, code: "bad_request", message: "The search is too long. Use at most 100 characters."}
	}
	page, err = strconv.Atoi(cmp.Or(query.Get("page"), "1"))
	if err != nil || page < 1 || page > clio.MaxListPage {
		return "", 0, &apiError{status: http.StatusBadRequest, code: "bad_request",
			message: fmt.Sprintf("Clio lists at most %d pages. Use the search or a filter to find the rest.", clio.MaxListPage)}
	}
	return search, page, nil
}

// clioFailed is the answer when Clio could not be read: 404 for a record that Clio does not have
// or does not show, and otherwise a 503 that says what to do.
func (s *Server) clioFailed(err error) error {
	if errors.Is(err, clio.ErrNotFound) {
		return errNotFound
	}
	var limit *clio.RateLimitError
	message := "Clio could not be reached. Try again in a moment."
	switch {
	case errors.Is(err, connect.ErrNotConnected), errors.Is(err, clio.ErrNeedsReconnect):
		message = "Clio is not connected. An administrator can connect it on the Connections page."
	case errors.Is(err, clio.ErrForbidden):
		message = "Clio refused to show this. The Clio application lacks a permission, or the connected Clio user may not see it. An administrator can correct that in Clio and connect it again on the Connections page."
	case errors.As(err, &limit), errors.Is(err, context.DeadlineExceeded):
		message = "Clio is busy: it answers only so many requests a minute. Try again in a minute."
	default:
		s.Log.Warn("Clio could not be read for a screen", "error", err.Error())
	}
	return &apiError{status: http.StatusServiceUnavailable, code: "clio_unavailable", message: message}
}
