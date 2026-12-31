package clio

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"luxora/backend/internal/core"
)

const (
	pageSize = "200" // the most Clio allows
	// Unconfirmed: Clio does not document how many ids[] one request may carry.
	matterBatch = 50
	// Clio counts requests per minute, so no wait for the next window is longer than this. It
	// also bounds the wait when Clio's clock and ours disagree.
	rateWindow = time.Minute

	taskFields    = "id,etag,name,description,status,priority,due_at,updated_at,assignee{id,name,type},matter{id,display_number,status}"
	contactFields = "id,name,type,is_matter_client,primary_email_address,primary_phone_number,relationship{id,description}"
	noteFields    = "id,subject,detail,date,created_at"
	// The client of a matter, read by itself: see RelatedContacts.
	matterClientFields = "id,client{id,name,primary_email_address,primary_phone_number}"
	// Clio rejects a second nested level, so custom_field and picklist_option are asked for
	// without braces.
	customFieldFields = "custom_field_values{id,field_name,field_type,value,custom_field,picklist_option}"
	matterFields      = "id,etag,display_number,description,status,updated_at," + customFieldFields
)

// BaseURL is the address of a Clio region: "us", "eu", "ca" or "au". Both the API and Clio's
// sign-in pages live under it.
func BaseURL(region string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(region)) {
	case "us":
		return "https://app.clio.com", nil
	case "eu":
		return "https://eu.app.clio.com", nil
	case "ca":
		return "https://ca.app.clio.com", nil
	case "au":
		return "https://au.app.clio.com", nil
	}
	return "", fmt.Errorf("clio: unknown region %q", region)
}

// API is the Client that talks to Clio's API v4. It is safe for concurrent use.
type API struct {
	http  *http.Client
	base  *url.URL
	clock core.Clock
	pace  pacer
}

var _ Client = (*API)(nil)

// New returns a Client for one firm. httpClient must already add the firm's access token to
// each request. baseURL comes from BaseURL, or is the address of a cliofake server.
//
// Keep one API per connection for as long as possible: it remembers how many requests are
// left in the current minute. When none are left it waits, for a minute at most. If clock
// also has a method Sleep(context.Context, time.Duration) error, as cliofake.Clock does, that
// method does the waiting, so tests do not really wait.
func New(httpClient *http.Client, baseURL string, clock core.Clock) (*API, error) {
	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" {
		return nil, errors.New("clio: the base URL is not valid")
	}
	// Following a redirect would hand the access token to whatever host it names.
	hc := *httpClient
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &API{http: &hc, base: base, clock: clock}, nil
}

// Account returns the firm's name in Clio and the user who connected it.
func (a *API) Account(ctx context.Context) (string, error) {
	var out struct {
		Data struct {
			Name    string
			Email   string
			Account struct{ Name string }
		}
	}
	err := a.do(ctx, http.MethodGet, a.url("users/who_am_i.json", url.Values{"fields": {"id,name,email,account{name}"}}), nil, &out)
	if err != nil {
		return "", err
	}
	user := cmp.Or(out.Data.Email, out.Data.Name)
	if out.Data.Account.Name == "" {
		return user, nil
	}
	return fmt.Sprintf("%s (%s)", out.Data.Account.Name, user), nil
}

func (a *API) TasksDueBy(ctx context.Context, date core.Date) ([]core.Task, error) {
	q := url.Values{
		"complete":       {"false"},
		"due_at_present": {"true"},
		// Unconfirmed: whether due_at_to includes the date itself. Leaving out every task due
		// today would be silent, so ask for one more day and compare the dates here.
		"due_at_to": {date.AddDays(1).String()},
		"order":     {"id(asc)"},
		"fields":    {taskFields},
	}
	var tasks []core.Task
	err := list(ctx, a, "tasks.json", q, func(w wireTask) bool {
		if t := w.core(); !t.Complete && t.DueDate != nil && !t.DueDate.After(date) {
			tasks = append(tasks, t)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

func (a *API) Task(ctx context.Context, taskID string) (core.Task, error) {
	id, err := parseID("task", taskID)
	if err != nil {
		return core.Task{}, err
	}
	var out struct{ Data wireTask }
	err = a.do(ctx, http.MethodGet, a.url(fmt.Sprintf("tasks/%d.json", id), url.Values{"fields": {taskFields}}), nil, &out)
	if err != nil {
		return core.Task{}, err
	}
	return out.Data.core(), nil
}

// Matters leaves out a matter that does not exist or that the connected user cannot see, as
// Clio does. Compare the result with the ids you asked for.
//
// Unconfirmed: whether changing a custom field also changes the matter's updated_at. Do not
// use UpdatedAt to decide that custom fields are unchanged.
func (a *API) Matters(ctx context.Context, matterIDs []string) ([]core.Matter, error) {
	ids := slices.Compact(slices.Sorted(slices.Values(matterIDs)))
	for _, id := range ids {
		if _, err := parseID("matter", id); err != nil {
			return nil, err
		}
	}
	var wires []wireMatter
	for batch := range slices.Chunk(ids, matterBatch) {
		q := url.Values{"ids[]": batch, "order": {"id(asc)"}, "fields": {matterFields}}
		err := list(ctx, a, "matters.json", q, func(w wireMatter) bool {
			wires = append(wires, w)
			return true
		})
		if err != nil {
			return nil, err
		}
	}

	var labels map[int64]string // picklist option id to label, read only when needed
	matters := make([]core.Matter, 0, len(wires))
	for _, w := range wires {
		m := core.Matter{
			ProviderID: idText(w.ID), DisplayNumber: w.DisplayNumber, Description: w.Description,
			Status: w.Status, ETag: w.ETag, UpdatedAt: w.UpdatedAt,
		}
		var err error
		if m.CustomFields, err = a.customFields(ctx, w, &labels); err != nil {
			return nil, err
		}
		matters = append(matters, m)
	}
	return matters, nil
}

// customFields reads the custom field values of a matter as text. labels holds the picklist
// labels, once they had to be read.
func (a *API) customFields(ctx context.Context, w wireMatter, labels *map[int64]string) ([]core.CustomField, error) {
	var fields []core.CustomField
	for _, f := range w.CustomFieldValues {
		value := valueText(f.Value)
		if f.FieldType == "picklist" && value != "" {
			value = f.PicklistOption.Option
			if value == "" {
				// Clio's documentation shows an association asked for without braces coming
				// back as an id only, so the label may be missing here.
				if *labels == nil {
					read, err := a.picklistLabels(ctx)
					if err != nil {
						return nil, err
					}
					*labels = read
				}
				option, _ := strconv.ParseInt(valueText(f.Value), 10, 64)
				if value = (*labels)[option]; value == "" {
					// Passing on the bare id could hide, for example, that a matter is marked dead.
					return nil, fmt.Errorf("clio: matter %d has a picklist value with no label (custom field %d)", w.ID, f.CustomField.ID)
				}
			}
		}
		fields = append(fields, core.CustomField{FieldID: idText(f.CustomField.ID), Name: f.FieldName, Value: value})
	}
	return fields, nil
}

// MissingPermissions asks Clio for one record of each kind the product reads, and returns the
// kinds that Clio refuses, by the names of Clio's permissions. A Clio application gets only the
// permissions its maker ticked, and Clio says which are missing only by refusing a request.
// The permission to create a task cannot be asked about without creating one.
func (a *API) MissingPermissions(ctx context.Context) ([]string, error) {
	var missing []string
	for _, kind := range []struct {
		permission, path string
		query            url.Values
	}{
		{"Tasks", "tasks.json", url.Values{}},
		{"Matters", "matters.json", url.Values{}},
		{"Contacts", "contacts.json", url.Values{}},
		{"Custom Fields", "custom_fields.json", url.Values{"parent_type": {"matter"}, "field_type": {"picklist"}}},
		{"Notes", "notes.json", url.Values{"type": {"Matter"}, "order": {"date(desc)"}}},
	} {
		kind.query.Set("fields", "id")
		kind.query.Set("limit", "1")
		var out struct{ Data []struct{ ID int64 } }
		err := a.do(ctx, http.MethodGet, a.url(kind.path, kind.query), nil, &out)
		var status *StatusError
		switch {
		case errors.Is(err, ErrForbidden):
			missing = append(missing, kind.permission)
		case errors.Is(err, ErrNotFound), errors.As(err, &status) && status.Code >= 400 && status.Code < 500:
			// Clio knew who asked and did not refuse them. That the question itself was at
			// fault says nothing about a permission.
		case err != nil:
			return nil, err
		}
	}
	return missing, nil
}

func (a *API) picklistLabels(ctx context.Context) (map[int64]string, error) {
	labels := map[int64]string{}
	q := url.Values{
		"parent_type": {"matter"}, "field_type": {"picklist"}, "order": {"id(asc)"},
		"fields": {"id,picklist_options{id,option}"},
	}
	type field struct {
		Options []wireOption `json:"picklist_options"`
	}
	err := list(ctx, a, "custom_fields.json", q, func(f field) bool {
		for _, o := range f.Options {
			labels[o.ID] = o.Option
		}
		return true
	})
	return labels, err
}

func (a *API) RelatedContacts(ctx context.Context, matterID string) ([]core.Contact, error) {
	id, err := parseID("matter", matterID)
	if err != nil {
		return nil, err
	}
	var contacts []core.Contact
	q := url.Values{"order": {"id(asc)"}, "fields": {contactFields}}
	err = list(ctx, a, fmt.Sprintf("matters/%d/related_contacts.json", id), q, func(w wireContact) bool {
		contacts = append(contacts, core.Contact{
			ProviderID: idText(w.ID), Name: w.Name, Role: w.Relationship.Description,
			IsClient: w.IsMatterClient, Email: w.Email, Phone: w.Phone,
		})
		return true
	})
	if err != nil {
		return nil, err
	}

	// The matter's own client is not in that list, unless the firm also related the same
	// contact to the matter. Seen with a real firm on 28 December 2026: 4 of 753 related
	// contacts were marked as the client, and no "follow up with client" found anybody.
	//
	// ponytail: one more request for each matter whose contacts are read. Read the client with
	// the matters themselves, and keep it in our copy, if Clio's rate limit ever shows it.
	q = url.Values{"ids[]": {idText(id)}, "order": {"id(asc)"}, "fields": {matterClientFields}}
	err = list(ctx, a, "matters.json", q, func(m wireMatterClient) bool {
		if m.ID != id || m.Client == nil || m.Client.ID == 0 {
			return true
		}
		related := false
		for i := range contacts {
			if contacts[i].ProviderID == idText(m.Client.ID) {
				contacts[i].IsClient, related = true, true
			}
		}
		if !related {
			contacts = append(contacts, core.Contact{
				ProviderID: idText(m.Client.ID), Name: m.Client.Name, IsClient: true, Email: m.Client.Email, Phone: m.Client.Phone,
			})
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	return contacts, nil
}

func (a *API) MatterNotes(ctx context.Context, matterID string, since core.Date) ([]core.Note, error) {
	id, err := parseID("matter", matterID)
	if err != nil {
		return nil, err
	}
	var notes []core.Note
	q := url.Values{"type": {"Matter"}, "matter_id": {idText(id)}, "order": {"date(desc)"}, "fields": {noteFields}}
	err = list(ctx, a, "notes.json", q, func(w wireNote) bool {
		n := w.core()
		if n.Date.IsZero() {
			return true // no date to compare; it says nothing about the notes after it
		}
		if n.Date.Before(since) {
			return false
		}
		notes = append(notes, n)
		return true
	})
	if err != nil {
		return nil, err
	}
	// Clio orders by date only. Put the notes of one day newest first too.
	slices.SortStableFunc(notes, func(x, y core.Note) int {
		return cmp.Or(strings.Compare(y.Date.String(), x.Date.String()), y.CreatedAt.Compare(x.CreatedAt))
	})
	return notes, nil
}

// OpenTasksNamed reads every open task on the matter and compares the names here. Clio's
// "query" filter is a wildcard search with undocumented rules; if it missed a name with
// punctuation in it, a second call task would be created. A matter has few open tasks.
func (a *API) OpenTasksNamed(ctx context.Context, matterID, name string) ([]core.Task, error) {
	id, err := parseID("matter", matterID)
	if err != nil {
		return nil, err
	}
	var tasks []core.Task
	q := url.Values{"matter_id": {idText(id)}, "complete": {"false"}, "order": {"id(asc)"}, "fields": {taskFields}}
	err = list(ctx, a, "tasks.json", q, func(w wireTask) bool {
		if t := w.core(); !t.Complete && strings.EqualFold(strings.TrimSpace(t.Name), strings.TrimSpace(name)) {
			tasks = append(tasks, t)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

// CreateTask needs a name, a description and an assignee, because Clio does. The assignee is
// always a Clio user. Clio cannot detect a repeated request, so the caller must.
func (a *API) CreateTask(ctx context.Context, task NewTask) (core.Task, error) {
	matter, err := parseID("matter", task.MatterID)
	if err != nil {
		return core.Task{}, err
	}
	assignee, err := parseID("assignee", task.AssigneeID)
	if err != nil {
		return core.Task{}, err
	}
	if strings.TrimSpace(task.Name) == "" || strings.TrimSpace(task.Description) == "" {
		return core.Task{}, errors.New("clio: a new task needs a name and a description")
	}
	data := map[string]any{
		"name": task.Name, "description": task.Description,
		"assignee": map[string]any{"id": assignee, "type": "User"},
		"matter":   map[string]any{"id": matter},
	}
	switch task.Priority {
	case "High", "Normal", "Low":
		data["priority"] = task.Priority
	case "":
	default:
		return core.Task{}, errors.New("clio: a task's priority is High, Normal or Low")
	}
	if !task.DueDate.IsZero() {
		data["due_at"] = task.DueDate
	}
	var out struct{ Data wireTask }
	err = a.do(ctx, http.MethodPost, a.url("tasks.json", url.Values{"fields": {taskFields}}), data, &out)
	if err != nil {
		return core.Task{}, err
	}
	return out.Data.core(), nil
}

func (a *API) CreateMatterNote(ctx context.Context, note NewNote) (core.Note, error) {
	matter, err := parseID("matter", note.MatterID)
	if err != nil {
		return core.Note{}, err
	}
	if note.Date.IsZero() {
		return core.Note{}, errors.New("clio: a new note needs a date")
	}
	data := map[string]any{
		"type": "Matter", "matter": map[string]any{"id": matter},
		"subject": note.Subject, "detail": note.Detail, "date": note.Date,
	}
	var out struct{ Data wireNote }
	err = a.do(ctx, http.MethodPost, a.url("notes.json", url.Values{"fields": {noteFields}}), data, &out)
	if err != nil {
		return core.Note{}, err
	}
	return out.Data.core(), nil
}

// What Clio sends. Only the fields named in the constants above are here.

type wireTask struct {
	ID          int64
	ETag        string
	Name        string
	Description string
	Status      string
	Priority    string
	DueAt       *core.Date `json:"due_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	Assignee    struct {
		ID   int64
		Name string
		Type string
	}
	Matter struct{ ID int64 }
}

func (w wireTask) core() core.Task {
	t := core.Task{
		ProviderID: idText(w.ID), MatterProviderID: idText(w.Matter.ID), Name: w.Name,
		Description: w.Description, DueDate: w.DueAt, Complete: strings.EqualFold(w.Status, "complete"),
		ProviderStatus: w.Status, Priority: w.Priority, AssigneeName: w.Assignee.Name,
		ETag: w.ETag, UpdatedAt: w.UpdatedAt,
	}
	// A task can also be assigned to a contact. A contact's id must not be used as a user's id
	// when a call task is created for "the same assignee", so only a user's id is passed on.
	if w.Assignee.Type == "User" {
		t.AssigneeID = idText(w.Assignee.ID)
	}
	return t
}

type wireOption struct {
	ID     int64
	Option string
}

type wireMatter struct {
	ID                int64
	ETag              string
	DisplayNumber     string `json:"display_number"`
	Description       string
	Status            string
	UpdatedAt         time.Time `json:"updated_at"`
	CustomFieldValues []struct {
		FieldName      string `json:"field_name"`
		FieldType      string `json:"field_type"`
		Value          json.RawMessage
		CustomField    struct{ ID int64 } `json:"custom_field"`
		PicklistOption wireOption         `json:"picklist_option"`
	} `json:"custom_field_values"`
}

type wireMatterClient struct {
	ID     int64
	Client *wireContact
}

type wireContact struct {
	ID             int64
	Name           string
	IsMatterClient bool   `json:"is_matter_client"`
	Email          string `json:"primary_email_address"`
	Phone          string `json:"primary_phone_number"`
	Relationship   struct{ Description string }
}

type wireNote struct {
	ID        int64
	Subject   string
	Detail    string
	Date      core.Date
	CreatedAt time.Time `json:"created_at"`
}

func (w wireNote) core() core.Note {
	return core.Note{ProviderID: idText(w.ID), Subject: w.Subject, Detail: w.Detail, Date: w.Date, CreatedAt: w.CreatedAt}
}

// valueText is a custom field value as text. The documentation calls it a string, but a
// number or a checkbox may arrive as a bare JSON number or boolean.
func valueText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil { // null also lands here, and leaves s empty
		return s
	}
	return string(raw)
}

func idText(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

func parseID(what, id string) (int64, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("clio: the %s id is missing or not a number", what)
	}
	return n, nil
}

func (a *API) url(path string, q url.Values) string {
	u := a.base.JoinPath("api/v4", path)
	u.RawQuery = q.Encode()
	return u.String()
}

// list reads every page and passes each record to each, until each returns false.
func list[T any](ctx context.Context, a *API, path string, q url.Values, each func(T) bool) error {
	q.Set("limit", pageSize)
	next := a.url(path, q)
	for next != "" {
		var page struct {
			Data []T
			Meta struct{ Paging struct{ Next string } }
		}
		if err := a.do(ctx, http.MethodGet, next, nil, &page); err != nil {
			return err
		}
		for _, record := range page.Data {
			if !each(record) {
				return nil
			}
		}
		current := next
		next = page.Meta.Paging.Next
		if next == "" {
			return nil
		}
		// The access token goes wherever this address points.
		u, err := url.Parse(next)
		if err != nil || u.Scheme != a.base.Scheme || u.Host != a.base.Host || next == current {
			return errors.New("clio: the address of the next page is not valid")
		}
	}
	return nil
}

// do makes one request. An error never carries a response body or a request address, because
// both can hold client data.
func (a *API) do(ctx context.Context, method, address string, data, out any) error {
	if err := a.pace.wait(ctx, a.clock); err != nil {
		return fmt.Errorf("clio: %w", err)
	}
	var body bytes.Buffer
	if data != nil {
		if err := json.NewEncoder(&body).Encode(map[string]any{"data": data}); err != nil {
			return errors.New("clio: the request could not be encoded")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, address, &body)
	if err != nil {
		return errors.New("clio: the request address is not valid")
	}
	req.Header.Set("Accept", "application/json")
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.http.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer res.Body.Close()
	a.pace.update(res.Header)

	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return ErrNeedsReconnect
	case res.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case res.StatusCode == http.StatusForbidden:
		return ErrForbidden
	case res.StatusCode == http.StatusTooManyRequests:
		wait := rateWindow
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
			wait = time.Duration(s) * time.Second
		}
		return &RateLimitError{RetryAfter: wait}
	case res.StatusCode < 200 || res.StatusCode > 299:
		return &StatusError{Code: res.StatusCode}
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("clio: %w", ctx.Err())
		}
		return fmt.Errorf("clio: Clio answered with HTTP status %d and an unreadable body", res.StatusCode)
	}
	return nil
}

func transportError(err error) error {
	// The oauth2 client renews the access token inside the request. When Clio refuses, access
	// was revoked. Its error text holds Clio's answer, so it is not passed on.
	var refused *oauth2.RetrieveError
	if errors.As(err, &refused) {
		if refused.ErrorCode == "invalid_grant" {
			return ErrNeedsReconnect
		}
		status := 0
		if refused.Response != nil {
			status = refused.Response.StatusCode
		}
		return fmt.Errorf("clio: renewing access failed with HTTP status %d", status)
	}
	// url.Error prints the whole address.
	var withURL *url.Error
	if errors.As(err, &withURL) {
		err = withURL.Err
	}
	return fmt.Errorf("clio: the request failed: %w", err)
}

// pacer keeps requests under Clio's limit by following the X-RateLimit headers, so it adapts
// to the limit in force and to other programs using the same access token.
type pacer struct {
	mu        sync.Mutex
	known     bool // remaining and reset describe a window Clio told us about
	remaining int
	reset     time.Time
}

func (p *pacer) wait(ctx context.Context, clock core.Clock) error {
	for {
		p.mu.Lock()
		pause := p.reset.Sub(clock.Now())
		if !p.known || p.remaining > 0 || pause <= 0 {
			p.remaining--
			if pause <= 0 {
				p.known = false
			}
			p.mu.Unlock()
			return nil
		}
		full := p.reset
		p.mu.Unlock()

		if err := sleep(ctx, clock, min(pause, rateWindow)); err != nil {
			return err
		}
		p.mu.Lock()
		if p.reset.Equal(full) {
			p.known = false // the window is over, whatever our clock says
		}
		p.mu.Unlock()
	}
}

func (p *pacer) update(h http.Header) {
	remaining, err1 := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
	unix, err2 := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
	if err1 != nil || err2 != nil {
		return
	}
	reset := time.Unix(unix, 0)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.known && reset.Before(p.reset): // a late answer about an earlier window
	case p.known && reset.Equal(p.reset): // answers can arrive out of order
		p.remaining = min(p.remaining, remaining)
	default:
		p.known, p.remaining, p.reset = true, remaining, reset
	}
}

func sleep(ctx context.Context, clock core.Clock, d time.Duration) error {
	if c, ok := clock.(interface {
		Sleep(context.Context, time.Duration) error
	}); ok {
		return c.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
