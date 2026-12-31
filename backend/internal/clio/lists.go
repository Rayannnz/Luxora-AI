package clio

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"luxora/backend/internal/core"
)

// The lists that a person reads on a screen, one page for each request. Clio does the filtering,
// the search, the sorting and the paging. Everything here only reads.

const (
	// ListPageSize is how many records one page of a list holds.
	ListPageSize = 50
	// MaxListPage is the last page Clio gives: in an order other than by id it skips to a record
	// with "offset", and never past the 10,000th.
	MaxListPage = 10_000 / ListPageSize

	matterRowFields = "id,display_number,description,status,open_date,pending_date,close_date,client{id,name},responsible_attorney{id,name},practice_area{id,name}"
	taskRowFields   = "id,name,status,due_at,created_at,assignee{id,name},matter{id,display_number,description}"
)

// MatterFilter says which page of the firm's matters to read. An empty field filters nothing.
type MatterFilter struct {
	Status string // "open", "pending" or "closed"
	Query  string // Clio looks for it in the number, the description and the client's name
	Order  string // one of Clio's own orders, such as "open_date(desc)"; empty is by id
	Page   int    // from 1 to MaxListPage
}

// MatterRow is a matter as a list shows it. Clio's words are as Clio sends them.
type MatterRow struct {
	ID                  string
	Number              string
	Description         string
	Client              string // the primary client
	ResponsibleAttorney string
	PracticeArea        string
	Status              string
	Opened              *core.Date
	Pending             *core.Date
	Closed              *core.Date
	WebURL              string // opens the matter in Clio's web app
}

// MatterDetail is one matter with the values of its custom fields.
type MatterDetail struct {
	MatterRow
	CustomFields []core.CustomField
}

// TaskFilter says which page of the firm's tasks to read. An empty field filters nothing.
type TaskFilter struct {
	Status string // "pending", "in_progress", "in_review", "complete" or "draft"
	// DueBefore keeps the tasks that are not complete and are due before this date, the oldest
	// first: Order is then not used.
	DueBefore *core.Date
	Query     string // Clio looks for it in the name and the description
	MatterID  string
	Order     string // one of Clio's own orders, such as "due_at(asc)"; empty is by id
	Page      int    // from 1 to MaxListPage
}

// TaskRow is a task as a list shows it. Status is the text Clio sends, unchanged.
type TaskRow struct {
	ID                string
	Name              string
	Status            string
	Complete          bool
	Due               *core.Date
	CreatedAt         *time.Time
	Assignee          string
	MatterID          string // "" for a task without a matter
	MatterNumber      string
	MatterDescription string
	// WebURL opens the task's matter in Clio's web app: Clio documents no address of one task.
	// It is empty for a task without a matter.
	WebURL string
}

// ListMatters reads one page of matters. more is true when Clio has another page.
func (a *API) ListMatters(ctx context.Context, f MatterFilter) (rows []MatterRow, more bool, err error) {
	q := url.Values{"fields": {matterRowFields}}
	set(q, "status", f.Status)
	set(q, "query", f.Query)
	wires, more, err := onePage[wireMatterRow](ctx, a, "matters.json", q, f.Order, f.Page)
	for _, w := range wires {
		rows = append(rows, a.matterRow(w))
	}
	return rows, more, err
}

// Matter reads one matter. It is ErrNotFound when the matter does not exist, or when the
// connected user may not see it.
func (a *API) Matter(ctx context.Context, matterID string) (MatterDetail, error) {
	id, err := parseID("matter", matterID)
	if err != nil {
		return MatterDetail{}, err
	}
	var out struct{ Data wireMatterRow }
	fields := url.Values{"fields": {matterRowFields + "," + customFieldFields}}
	if err := a.do(ctx, http.MethodGet, a.url(fmt.Sprintf("matters/%d.json", id), fields), nil, &out); err != nil {
		return MatterDetail{}, err
	}
	var labels map[int64]string
	values, err := a.customFields(ctx, out.Data.wireMatter, &labels)
	return MatterDetail{MatterRow: a.matterRow(out.Data), CustomFields: values}, err
}

// ListTasks reads one page of tasks. more is true when Clio has another page.
func (a *API) ListTasks(ctx context.Context, f TaskFilter) (rows []TaskRow, more bool, err error) {
	q := url.Values{"fields": {taskRowFields}}
	set(q, "status", f.Status)
	set(q, "query", f.Query)
	if f.MatterID != "" {
		id, err := parseID("matter", f.MatterID)
		if err != nil {
			return nil, false, err
		}
		q.Set("matter_id", idText(id))
	}
	if f.DueBefore != nil {
		q.Set("complete", "false")
		// Unconfirmed: whether due_at_to includes the date itself, see TasksDueBy. Ask up to the
		// date, and leave out what is due on it here.
		q.Set("due_at_to", f.DueBefore.String())
		f.Order = "due_at(asc)"
	}
	wires, more, err := onePage[wireTaskRow](ctx, a, "tasks.json", q, f.Order, f.Page)
	for _, w := range wires {
		row := a.taskRow(w)
		if f.DueBefore != nil && (row.Complete || row.Due == nil || !row.Due.Before(*f.DueBefore)) {
			more = false // the order is by date, so nothing later is due before it either
			continue
		}
		rows = append(rows, row)
	}
	return rows, more, err
}

func set(q url.Values, name, value string) {
	if value != "" {
		q.Set(name, value)
	}
}

// onePage reads one page of a list. Clio's paging by "offset" is the one that works in every
// order, and that lets a person go back a page.
func onePage[T any](ctx context.Context, a *API, path string, q url.Values, order string, page int) ([]T, bool, error) {
	if page < 1 || page > MaxListPage {
		return nil, false, fmt.Errorf("clio: a list has the pages 1 to %d", MaxListPage)
	}
	if order == "" {
		order = "id(asc)"
	}
	q.Set("order", order)
	q.Set("limit", strconv.Itoa(ListPageSize))
	q.Set("offset", strconv.Itoa((page-1)*ListPageSize))
	var out struct {
		Data []T
		Meta struct{ Paging struct{ Next string } }
	}
	if err := a.do(ctx, http.MethodGet, a.url(path, q), nil, &out); err != nil {
		return nil, false, err
	}
	return out.Data, out.Meta.Paging.Next != "" && page < MaxListPage, nil
}

type wireNamed struct{ Name string }

type wireMatterRow struct {
	wireMatter
	OpenDate            *core.Date `json:"open_date"`
	PendingDate         *core.Date `json:"pending_date"`
	CloseDate           *core.Date `json:"close_date"`
	Client              wireNamed
	ResponsibleAttorney wireNamed `json:"responsible_attorney"`
	PracticeArea        wireNamed `json:"practice_area"`
}

func (a *API) matterRow(w wireMatterRow) MatterRow {
	return MatterRow{
		ID: idText(w.ID), Number: w.DisplayNumber, Description: w.Description, Status: w.Status,
		Client: w.Client.Name, ResponsibleAttorney: w.ResponsibleAttorney.Name, PracticeArea: w.PracticeArea.Name,
		Opened: w.OpenDate, Pending: w.PendingDate, Closed: w.CloseDate, WebURL: a.matterURL(w.ID),
	}
}

type wireTaskRow struct {
	ID        int64
	Name      string
	Status    string
	DueAt     *core.Date `json:"due_at"`
	CreatedAt *time.Time `json:"created_at"`
	Assignee  wireNamed
	Matter    struct {
		ID            int64
		DisplayNumber string `json:"display_number"`
		Description   string
	}
}

func (a *API) taskRow(w wireTaskRow) TaskRow {
	return TaskRow{
		ID: idText(w.ID), Name: w.Name, Status: w.Status, Complete: strings.EqualFold(w.Status, "complete"),
		Due: w.DueAt, CreatedAt: w.CreatedAt, Assignee: w.Assignee.Name, MatterID: idText(w.Matter.ID),
		MatterNumber: w.Matter.DisplayNumber, MatterDescription: w.Matter.Description, WebURL: a.matterURL(w.Matter.ID),
	}
}

// matterURL is where a person opens a matter in Clio's web app.
//
// Unconfirmed: Clio's documentation gives no address of its web app's pages.
func (a *API) matterURL(id int64) string {
	if id == 0 {
		return ""
	}
	return a.base.Scheme + "://" + a.base.Host + "/nc/#/matters/" + idText(id)
}
