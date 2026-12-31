// Package cliofake is a stand-in for Clio Manage. It serves the part of Clio's API v4 that
// package clio uses, from memory, so the real adapter runs against it unchanged.
//
// In a test:
//
//	clock := cliofake.NewClock(time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC))
//	fake := cliofake.New(clock)
//	server := httptest.NewServer(fake)
//	defer server.Close()
//	client, err := clio.New(server.Client(), server.URL, clock)
//
// A Server is an http.Handler, so a demo can also run it with http.ListenAndServe. All
// methods are safe while requests are being served.
//
// # Seeding
//
// Records use the types of package core. An empty ProviderID gets a new number; adding a
// record with an existing id replaces it, which is how a test changes a task or a matter
// half way through (leave ETag and UpdatedAt empty to get new ones). Every method that adds a
// record returns its id.
//
//	matter := fake.AddMatter(core.Matter{DisplayNumber: "00012-Rivera", CustomFields: ...}, "TITLE COMPANY")
//	task := fake.AddTask(core.Task{MatterProviderID: matter, Name: "Follow up", DueDate: &due, AssigneeID: "5", AssigneeName: "Dana Example"})
//	fake.AddRelatedContact(matter, core.Contact{Name: "Sam Example", Role: "Seller Attorney"})
//	fake.AddNote(matter, core.Note{Subject: "Email sent", Date: due})
//
// The names after a matter are its picklist fields: Clio sends an option id as the value and
// the text as the option's label.
//
// # Inspecting
//
// CreatedTasks and CreatedNotes return what clients created through the API, in order. Those
// records are also served like seeded ones. Requests counts every request.
//
// # Failures
//
// SetRevoked answers everything with 401. FailNext fails the next requests with a status, for
// example 429 with a Retry-After, or 500. SetRateLimit enforces a limit per minute and sends
// Clio's X-RateLimit headers. SetPicklistLabels(false) leaves labels out of matters. An
// unknown id is a 404.
//
// # Where it guesses
//
// due_at_to includes the date itself; a record without a value comes last in every order; related contacts of an unknown matter are an empty
// list. An unsupported path, parameter, order or field is refused, so a request that this
// package does not understand fails a test instead of passing by accident.
package cliofake

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"luxora/backend/internal/core"
)

// Clock is a clock that moves only when told to, or when something sleeps on it.
type Clock struct {
	mu    sync.Mutex
	now   time.Time
	slept time.Duration
}

func NewClock(now time.Time) *Clock { return &Clock{now: now} }

func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Sleep moves the clock forward and returns at once.
func (c *Clock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	c.slept += d
	return nil
}

// Slept is the total time passed to Sleep.
func (c *Clock) Slept() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.slept
}

// Server is the stand-in. Create it with New.
type Server struct {
	clock core.Clock

	mu            sync.Mutex
	lastID        int64
	version       int
	tasks         map[int64]core.Task
	assigneeTypes map[int64]string    // by task, when not "User"
	created       map[int64]time.Time // when a task was first added, by task
	matters       map[int64]matter
	contacts      map[int64][]core.Contact // by matter
	clients       map[int64]core.Contact   // the client of a matter, by matter
	directory     map[int64]core.Contact   // contacts of the address book that no matter names, by contact
	addresses     map[int64][]string       // the email addresses of a contact beside its main one, by contact
	notes         map[int64]note
	fieldIDs      map[string]int64            // custom field name to id
	options       map[string]map[string]int64 // picklist field name to its options, label to id
	createdTasks  []int64
	createdNotes  []int64

	requests    int
	forbidden   []string
	revoked     bool
	hideLabels  bool
	failures    int
	failStatus  int
	retryAfter  time.Duration
	limit       int
	used        int
	windowReset time.Time
}

type matter struct {
	core.Matter
	picklists []string
	details   MatterDetails
}

// MatterDetails is what core.Matter does not hold: the lists on the screens show it.
type MatterDetails struct {
	ResponsibleAttorney string
	PracticeArea        string
	Opened              *core.Date
	Pending             *core.Date
	Closed              *core.Date
}

type note struct {
	core.Note
	matterID int64
}

func New(clock core.Clock) *Server {
	return &Server{
		clock: clock, lastID: 1000,
		tasks: map[int64]core.Task{}, assigneeTypes: map[int64]string{}, created: map[int64]time.Time{}, matters: map[int64]matter{},
		contacts: map[int64][]core.Contact{}, notes: map[int64]note{}, clients: map[int64]core.Contact{},
		directory: map[int64]core.Contact{}, addresses: map[int64][]string{},
		fieldIDs: map[string]int64{}, options: map[string]map[string]int64{},
	}
}

// AddTask adds or replaces a task. An empty status becomes "pending", or "complete" when
// Complete is set. An empty priority becomes "Normal".
func (s *Server) AddTask(t core.Task) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putTask(t)
}

func (s *Server) putTask(t core.Task) string {
	id := s.id(&t.ProviderID)
	if t.Complete {
		t.ProviderStatus = "complete"
	}
	t.ProviderStatus = cmp.Or(t.ProviderStatus, "pending")
	t.Complete = t.ProviderStatus == "complete"
	t.Priority = cmp.Or(t.Priority, "Normal")
	s.stamp(&t.ETag, &t.UpdatedAt)
	s.tasks[id] = t
	if _, known := s.created[id]; !known {
		s.created[id] = s.clock.Now().UTC()
	}
	return t.ProviderID
}

// AssignToContact makes a task's assignee a contact instead of a user of the firm.
func (s *Server) AssignToContact(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.assigneeTypes[number(taskID)] = "Contact"
}

// AddMatter adds or replaces a matter. An empty status becomes "Open". A custom field whose
// name is in picklistFields is served as a picklist; the others are text. A FieldID is chosen
// for a field without one.
func (s *Server) AddMatter(m core.Matter, picklistFields ...string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.id(&m.ProviderID)
	m.Status = cmp.Or(m.Status, "Open")
	s.stamp(&m.ETag, &m.UpdatedAt)
	m.CustomFields = slices.Clone(m.CustomFields)
	for i, f := range m.CustomFields {
		if f.FieldID != "" {
			s.fieldIDs[f.Name] = s.id(&f.FieldID)
		} else if s.fieldIDs[f.Name] == 0 {
			s.fieldIDs[f.Name] = s.id(&f.FieldID)
		}
		m.CustomFields[i].FieldID = text(s.fieldIDs[f.Name])
		if slices.Contains(picklistFields, f.Name) && f.Value != "" {
			if s.options[f.Name] == nil {
				s.options[f.Name] = map[string]int64{}
			}
			if s.options[f.Name][f.Value] == 0 {
				var option string
				s.options[f.Name][f.Value] = s.id(&option)
			}
		}
	}
	details := s.matters[id].details // a matter that is replaced keeps them
	if _, known := s.matters[id]; !known {
		today := core.On(s.clock.Now(), time.UTC)
		details.Opened = &today // Clio notes the day a matter is opened
	}
	s.matters[id] = matter{m, slices.Clone(picklistFields), details}
	return m.ProviderID
}

// SetMatterDetails sets the attorney, the practice area and the dates of a matter that was added.
func (s *Server) SetMatterDetails(matterID string, d MatterDetails) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.matters[number(matterID)]
	m.details = d
	s.matters[number(matterID)] = m
}

// SetClient makes a contact the client of a matter. As in Clio, the client is part of the
// matter and is not listed among its related contacts.
func (s *Server) SetClient(matterID string, c core.Contact) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id(&c.ProviderID)
	s.clients[number(matterID)] = c
	return c.ProviderID
}

// AddRelatedContact relates a contact to a matter.
func (s *Server) AddRelatedContact(matterID string, c core.Contact) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id(&c.ProviderID)
	m := number(matterID)
	s.contacts[m] = append(s.contacts[m], c)
	return c.ProviderID
}

// AddContact adds a contact to the address book without relating it to a matter, or replaces
// the one with the same id. IsClient says whether Clio counts it as a client.
func (s *Server) AddContact(c core.Contact) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id(&c.ProviderID)
	s.directory[number(c.ProviderID)] = c
	return c.ProviderID
}

// RemoveContact takes a contact out of the address book.
func (s *Server) RemoveContact(contactID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.directory, number(contactID))
}

// SetMoreEmails gives a contact email addresses beside its main one.
func (s *Server) SetMoreEmails(contactID string, addresses ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addresses[number(contactID)] = addresses
}

// AddNote adds or replaces a note on a matter.
func (s *Server) AddNote(matterID string, n core.Note) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putNote(number(matterID), n)
}

func (s *Server) putNote(matterID int64, n core.Note) string {
	id := s.id(&n.ProviderID)
	if n.CreatedAt.IsZero() {
		n.CreatedAt = s.clock.Now().UTC()
	}
	s.notes[id] = note{n, matterID}
	return n.ProviderID
}

// CreatedTasks returns the tasks created through the API, oldest first, as they are now.
func (s *Server) CreatedTasks() []core.Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []core.Task
	for _, id := range s.createdTasks {
		out = append(out, s.tasks[id])
	}
	return out
}

// CreatedNotes returns the notes created through the API on one matter, oldest first.
func (s *Server) CreatedNotes(matterID string) []core.Note {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []core.Note
	for _, id := range s.createdNotes {
		if n := s.notes[id]; n.matterID == number(matterID) {
			out = append(out, n.Note)
		}
	}
	return out
}

// Requests is how many requests arrived, failed ones included.
func (s *Server) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// SetRevoked switches revoked access on or off: every request gets a 401.
func (s *Server) SetRevoked(revoked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked = revoked
}

// Forbid makes the server answer 403 for these kinds of record, as Clio does when the
// application lacks the permission: "users", "tasks", "matters", "contacts", "custom_fields" or
// "notes". With no kinds, everything is allowed again.
func (s *Server) Forbid(kinds ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forbidden = kinds
}

// FailNext answers the next n requests with status. retryAfter is sent as Retry-After, in
// whole seconds, when it is not zero.
func (s *Server) FailNext(n, status int, retryAfter time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures, s.failStatus, s.retryAfter = n, status, retryAfter
}

// SetRateLimit allows perMinute requests in each minute of the server's clock and answers the
// rest with 429. Zero, the default, means no limit and no X-RateLimit headers.
func (s *Server) SetRateLimit(perMinute int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limit, s.used, s.windowReset = perMinute, 0, time.Time{}
}

// SetPicklistLabels chooses whether a matter's picklist_option carries its label, which is
// the default, or only its id. The documentation does not settle which one Clio does.
func (s *Server) SetPicklistLabels(shown bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hideLabels = !shown
}

// id reads a record's id, choosing a new one when it is empty.
func (s *Server) id(id *string) int64 {
	if *id == "" {
		s.lastID++
		*id = text(s.lastID)
	}
	n := number(*id)
	s.lastID = max(s.lastID, n)
	return n
}

func (s *Server) stamp(etag *string, updated *time.Time) {
	s.version++
	*etag = cmp.Or(*etag, fmt.Sprintf(`"v%d"`, s.version))
	if updated.IsZero() {
		*updated = s.clock.Now().UTC()
	}
}

func text(id int64) string { return strconv.FormatInt(id, 10) }

// number panics on a bad id: only the program that seeds the server can pass one.
func number(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		panic(fmt.Sprintf("cliofake: id %q is not a positive number", id))
	}
	return n
}

// record is one JSON object. A nested record is an association, which Clio shortens to its id
// unless the request names its fields.
type record map[string]any

// whole is a nested object that is never shortened.
type whole map[string]any

// problem is a refused request.
type problem struct {
	status  int
	message string
}

func bad(format string, args ...any) *problem {
	return &problem{http.StatusBadRequest, fmt.Sprintf(format, args...)}
}

var notFound = &problem{http.StatusNotFound, "not found"}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	status, body := s.answer(w.Header(), r)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (s *Server) answer(h http.Header, r *http.Request) (int, any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++

	p := s.fail(h)
	var body any
	status := http.StatusOK
	if p == nil {
		if r.Method == http.MethodPost {
			status = http.StatusCreated
		}
		body, p = s.route(h, r)
	}
	if p != nil {
		return p.status, map[string]any{"error": map[string]string{"type": http.StatusText(p.status), "message": p.message}}
	}
	return status, body
}

func (s *Server) fail(h http.Header) *problem {
	if s.limit > 0 {
		now := s.clock.Now()
		if !now.Before(s.windowReset) {
			// The header carries whole seconds, so the window ends on one.
			s.windowReset, s.used = now.Add(time.Minute).Truncate(time.Second), 0
		}
		s.used++
		h.Set("X-RateLimit-Limit", strconv.Itoa(s.limit))
		h.Set("X-RateLimit-Remaining", strconv.Itoa(max(0, s.limit-s.used)))
		h.Set("X-RateLimit-Reset", text(s.windowReset.Unix()))
		if s.used > s.limit {
			h.Set("Retry-After", text(int64((s.windowReset.Sub(now)+time.Second-1)/time.Second)))
			return &problem{http.StatusTooManyRequests, "rate limited"}
		}
	}
	if s.revoked {
		return &problem{http.StatusUnauthorized, "access was revoked"}
	}
	if s.failures > 0 {
		s.failures--
		if s.retryAfter > 0 {
			h.Set("Retry-After", text(int64(s.retryAfter/time.Second)))
		}
		return &problem{s.failStatus, "failure requested by the test"}
	}
	return nil
}

func (s *Server) route(h http.Header, r *http.Request) (any, *problem) {
	path, ok := strings.CutPrefix(r.URL.Path, "/api/v4/")
	path, isJSON := strings.CutSuffix(path, ".json")
	if !ok || !isJSON {
		return nil, notFound
	}
	q := r.URL.Query()
	parts := strings.Split(path, "/")
	// A matter's related contacts need the permission for contacts as well.
	if slices.Contains(s.forbidden, parts[0]) || (len(parts) == 3 && parts[2] == "related_contacts" && slices.Contains(s.forbidden, "contacts")) {
		return nil, &problem{http.StatusForbidden, "the application is not permitted to do this"}
	}

	if r.Method == http.MethodPost {
		switch path {
		case "tasks":
			return s.createTask(h, r, q)
		case "notes":
			return s.createNote(h, r, q)
		}
		return nil, notFound
	}
	if r.Method != http.MethodGet {
		return nil, &problem{http.StatusMethodNotAllowed, "this server has no such method"}
	}

	switch {
	case path == "users/who_am_i":
		return one(h, record{
			"id": 1, "etag": `"v1"`, "name": "Dana Example", "email": "dana@example.com",
			"account": record{"id": 1, "etag": `"v1"`, "name": "Example Law Firm"},
		}, q)
	case path == "tasks":
		return s.listTasks(r, q)
	case path == "matters":
		return s.listMatters(r, q)
	case path == "notes":
		return s.listNotes(r, q)
	case path == "contacts":
		return s.listContacts(r, q)
	case path == "custom_fields":
		return s.listPicklists(r, q)
	case len(parts) == 2 && parts[0] == "tasks":
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if t, found := s.tasks[id]; err == nil && found {
			return one(h, s.taskRecord(id, t), q)
		}
	case len(parts) == 2 && parts[0] == "matters":
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if m, found := s.matters[id]; err == nil && found {
			return one(h, s.matterRecord(id, m), q)
		}
	case len(parts) == 3 && parts[0] == "matters" && parts[2] == "related_contacts":
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return nil, notFound
		}
		var out []record
		for _, c := range s.contacts[id] {
			out = append(out, record{
				"id": number(c.ProviderID), "name": c.Name, "type": "Person", "is_matter_client": c.IsClient,
				"primary_email_address": c.Email, "primary_phone_number": c.Phone,
				"relationship": record{"id": number(c.ProviderID), "description": c.Role},
			})
		}
		return page(r, q, out, "id(asc)")
	}
	return nil, notFound
}

// listContacts is the address book: every contact once, whether a matter names it as its client,
// relates it, or neither. A contact is a client when a matter has it as its client, or when it
// was added as one.
func (s *Server) listContacts(r *http.Request, q url.Values) (any, *problem) {
	if p := allow(q, "client_only", "email_only", "query", "ids[]"); p != nil {
		return nil, p
	}
	book := map[int64]core.Contact{}
	for _, id := range sortedKeys(s.contacts) {
		for _, c := range s.contacts[id] {
			c.IsClient = false // of that matter, which is not what the address book says
			book[number(c.ProviderID)] = c
		}
	}
	for id, c := range s.directory {
		book[id] = c
	}
	for _, c := range s.clients {
		c.IsClient = true
		book[number(c.ProviderID)] = c
	}
	var out []record
	for _, id := range sortedKeys(book) {
		c := book[id]
		emails := []record{}
		if c.Email != "" {
			emails = append(emails, record{"id": id*10 + 1, "address": c.Email, "name": "Work", "primary": true})
		}
		for i, address := range s.addresses[id] {
			emails = append(emails, record{"id": id*10 + 2 + int64(i), "address": address, "name": "Other", "primary": false})
		}
		switch {
		case q.Has("ids[]") && !slices.Contains(q["ids[]"], text(id)):
		case q.Get("client_only") == "true" && !c.IsClient:
		case q.Get("email_only") == "true" && len(emails) == 0:
		case !matches(q.Get("query"), append([]string{c.Name, c.Email}, s.addresses[id]...)...):
		default:
			out = append(out, record{
				"id": id, "name": c.Name, "type": "Person", "is_client": c.IsClient,
				"primary_email_address": c.Email, "primary_phone_number": c.Phone, "email_addresses": emails,
			})
		}
	}
	order, p := sorted(q, out, map[string]func(record) string{"name": func(rec record) string { return rec["name"].(string) }})
	if p != nil {
		return nil, p
	}
	return page(r, q, out, order)
}

func (s *Server) listTasks(r *http.Request, q url.Values) (any, *problem) {
	if p := allow(q, "complete", "due_at_to", "due_at_present", "matter_id", "status", "query", "offset"); p != nil {
		return nil, p
	}
	if v := q.Get("status"); v != "" && !slices.Contains([]string{"pending", "in_progress", "in_review", "complete", "draft"}, v) {
		return nil, bad("unknown status")
	}
	var dueTo core.Date
	if v := q.Get("due_at_to"); v != "" {
		if err := dueTo.UnmarshalText([]byte(v)); err != nil {
			return nil, bad("due_at_to is not a date")
		}
	}
	var out []record
	for _, id := range sortedKeys(s.tasks) {
		t := s.tasks[id]
		switch {
		case q.Has("complete") && q.Get("complete") != strconv.FormatBool(t.Complete):
		case q.Has("due_at_present") && q.Get("due_at_present") != strconv.FormatBool(t.DueDate != nil):
		case !dueTo.IsZero() && (t.DueDate == nil || t.DueDate.After(dueTo)):
		case q.Has("matter_id") && q.Get("matter_id") != t.MatterProviderID:
		case q.Get("status") != "" && q.Get("status") != t.ProviderStatus:
		case !matches(q.Get("query"), t.Name, t.Description):
		default:
			out = append(out, s.taskRecord(id, t))
		}
	}
	order, p := sorted(q, out, map[string]func(record) string{
		"due_at": func(rec record) string { return dateText(rec["due_at"]) },
		// This server keeps no time of completion: the last change stands in for it.
		"completed_at": func(rec record) string {
			if rec["status"] != "complete" {
				return ""
			}
			return rec["updated_at"].(time.Time).UTC().Format(time.RFC3339)
		},
	})
	if p != nil {
		return nil, p
	}
	return page(r, q, out, order)
}

// matches is Clio's "query": a search without regard to case. An empty one finds everything.
func matches(query string, texts ...string) bool {
	return slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(strings.ToLower(t), strings.ToLower(query)) })
}

func dateText(v any) string {
	if d, _ := v.(*core.Date); d != nil {
		return d.String()
	}
	return ""
}

// sorted puts records, which are in the order of their ids, in the order the request names, by
// one of keys. A record without a value comes last. It returns the order, for page.
func sorted(q url.Values, records []record, keys map[string]func(record) string) (string, *problem) {
	order := cmp.Or(q.Get("order"), "id(asc)")
	name, direction, _ := strings.Cut(strings.TrimSuffix(order, ")"), "(")
	if direction != "asc" && direction != "desc" {
		return "", bad("unsupported order")
	}
	if name == "id" {
		if direction == "desc" {
			slices.Reverse(records)
		}
		return order, nil
	}
	key := keys[name]
	if key == nil {
		return "", bad("unsupported order")
	}
	slices.SortStableFunc(records, func(a, b record) int {
		x, y := key(a), key(b)
		switch {
		case x == "" || y == "":
			return strings.Compare(y, x)
		case direction == "desc":
			return strings.Compare(y, x)
		}
		return strings.Compare(x, y)
	})
	return order, nil
}

func (s *Server) taskRecord(id int64, t core.Task) record {
	rec := record{
		"id": id, "etag": t.ETag, "name": t.Name, "description": t.Description, "status": t.ProviderStatus,
		"priority": t.Priority, "due_at": t.DueDate, "updated_at": t.UpdatedAt, "created_at": s.created[id], "assignee": nil, "matter": nil,
	}
	if t.AssigneeID != "" {
		rec["assignee"] = record{
			"id": number(t.AssigneeID), "name": t.AssigneeName, "type": cmp.Or(s.assigneeTypes[id], "User"),
		}
	}
	if t.MatterProviderID != "" {
		m := s.matters[number(t.MatterProviderID)]
		rec["matter"] = record{
			"id": number(t.MatterProviderID), "etag": m.ETag, "display_number": m.DisplayNumber, "description": m.Description, "status": m.Status,
		}
	}
	return rec
}

func (s *Server) listMatters(r *http.Request, q url.Values) (any, *problem) {
	if p := allow(q, "ids[]", "status", "query", "offset"); p != nil {
		return nil, p
	}
	statuses := strings.Split(q.Get("status"), ",")
	for _, status := range statuses {
		if !slices.Contains([]string{"", "open", "pending", "closed"}, status) {
			return nil, bad("unknown status")
		}
	}
	var out []record
	for _, id := range sortedKeys(s.matters) {
		m := s.matters[id]
		switch {
		case q.Has("ids[]") && !slices.Contains(q["ids[]"], text(id)):
		case q.Get("status") != "" && !slices.Contains(statuses, strings.ToLower(m.Status)):
		case !matches(q.Get("query"), m.DisplayNumber, m.Description, s.clients[id].Name):
		default:
			out = append(out, s.matterRecord(id, m))
		}
	}
	name := func(association string) func(record) string {
		return func(rec record) string {
			other, _ := rec[association].(record)
			name, _ := other["name"].(string)
			return name
		}
	}
	order, p := sorted(q, out, map[string]func(record) string{
		"display_number":            func(rec record) string { return rec["display_number"].(string) },
		"client.name":               name("client"),
		"responsible_attorney.name": name("responsible_attorney"),
		"practice_area.name":        name("practice_area"),
		"open_date":                 func(rec record) string { return dateText(rec["open_date"]) },
	})
	if p != nil {
		return nil, p
	}
	return page(r, q, out, order)
}

func (s *Server) matterRecord(id int64, m matter) record {
	values := []record{}
	for _, f := range m.CustomFields {
		value := record{
			"id": "text_line-" + text(id) + f.FieldID, "field_name": f.Name, "field_type": "text_line",
			"value": f.Value, "custom_field": record{"id": number(f.FieldID)}, "picklist_option": nil,
		}
		if slices.Contains(m.picklists, f.Name) {
			value["id"], value["field_type"] = "picklist-"+text(id)+f.FieldID, "picklist"
			if option := s.options[f.Name][f.Value]; option != 0 {
				value["value"] = text(option)
				value["picklist_option"] = whole{"id": option, "option": f.Value}
				if s.hideLabels {
					value["picklist_option"] = record{"id": option, "option": f.Value}
				}
			}
		}
		if f.Value == "" { // Clio lists a field that has no value yet, without an id
			value["id"], value["value"] = nil, nil
		}
		values = append(values, value)
	}
	var client any // Clio answers null for a matter without a client
	if c, has := s.clients[id]; has {
		client = record{"id": number(c.ProviderID), "name": c.Name, "primary_email_address": c.Email, "primary_phone_number": c.Phone}
	}
	rec := record{
		"id": id, "etag": m.ETag, "display_number": m.DisplayNumber, "description": m.Description,
		"status": m.Status, "updated_at": m.UpdatedAt, "custom_field_values": values, "client": client,
		"open_date": m.details.Opened, "pending_date": m.details.Pending, "close_date": m.details.Closed,
		"responsible_attorney": nil, "practice_area": nil,
	}
	// This server gives a person or a practice area no id of its own.
	if name := m.details.ResponsibleAttorney; name != "" {
		rec["responsible_attorney"] = record{"id": 1, "name": name}
	}
	if name := m.details.PracticeArea; name != "" {
		rec["practice_area"] = record{"id": 1, "name": name}
	}
	return rec
}

func (s *Server) listNotes(r *http.Request, q url.Values) (any, *problem) {
	if p := allow(q, "type", "matter_id"); p != nil {
		return nil, p
	}
	if q.Get("type") != "Matter" {
		return nil, bad("type must be Matter")
	}
	var out []record
	for _, id := range sortedKeys(s.notes) {
		if n := s.notes[id]; !q.Has("matter_id") || q.Get("matter_id") == text(n.matterID) {
			out = append(out, noteRecord(id, n))
		}
	}
	slices.SortStableFunc(out, func(a, b record) int {
		return strings.Compare(b["date"].(core.Date).String(), a["date"].(core.Date).String())
	})
	return page(r, q, out, "date(desc)")
}

func noteRecord(id int64, n note) record {
	return record{"id": id, "subject": n.Subject, "detail": n.Detail, "date": n.Date, "created_at": n.CreatedAt}
}

func (s *Server) listPicklists(r *http.Request, q url.Values) (any, *problem) {
	if p := allow(q, "parent_type", "field_type"); p != nil {
		return nil, p
	}
	if q.Get("parent_type") != "matter" || q.Get("field_type") != "picklist" {
		return nil, bad("this server lists only the picklist fields of matters")
	}
	var out []record
	for name, labels := range s.options {
		options := []record{}
		for label, id := range labels {
			options = append(options, record{"id": id, "option": label})
		}
		out = append(out, record{"id": s.fieldIDs[name], "name": name, "field_type": "picklist", "picklist_options": options})
	}
	slices.SortFunc(out, func(a, b record) int { return cmp.Compare(a["id"].(int64), b["id"].(int64)) })
	return page(r, q, out, "id(asc)")
}

type reference struct {
	ID   int64
	Type string
}

func (s *Server) createTask(h http.Header, r *http.Request, q url.Values) (any, *problem) {
	var in struct {
		Data struct {
			Name        string
			Description string
			Priority    string
			DueAt       *core.Date `json:"due_at"`
			Assignee    reference
			Matter      *reference
		}
	}
	if p := decode(r, &in); p != nil {
		return nil, p
	}
	d := in.Data
	if d.Name == "" || d.Description == "" {
		return nil, bad("name and description are required")
	}
	if !slices.Contains([]string{"", "High", "Normal", "Low"}, d.Priority) {
		return nil, bad("unknown priority")
	}
	if d.Assignee.ID == 0 || (d.Assignee.Type != "User" && d.Assignee.Type != "Contact") {
		return nil, bad("assignee needs an id and a type")
	}
	t := core.Task{
		Name: d.Name, Description: d.Description, Priority: d.Priority, DueDate: d.DueAt, AssigneeID: text(d.Assignee.ID),
	}
	if d.Matter != nil {
		if _, found := s.matters[d.Matter.ID]; !found {
			return nil, notFound
		}
		t.MatterProviderID = text(d.Matter.ID)
	}
	for id, other := range s.tasks { // the only place this server knows people's names from
		if other.AssigneeID == t.AssigneeID && s.assigneeTypes[id] == "" {
			t.AssigneeName = cmp.Or(t.AssigneeName, other.AssigneeName)
		}
	}
	// Check the fields before storing: a refused request must not create anything.
	if _, p := one(h, s.taskRecord(0, t), q); p != nil {
		return nil, p
	}
	id := number(s.putTask(t))
	if d.Assignee.Type != "User" {
		s.assigneeTypes[id] = d.Assignee.Type
	}
	s.createdTasks = append(s.createdTasks, id)
	return one(h, s.taskRecord(id, s.tasks[id]), q)
}

func (s *Server) createNote(h http.Header, r *http.Request, q url.Values) (any, *problem) {
	var in struct {
		Data struct {
			Type    string
			Matter  reference
			Subject string
			Detail  string
			Date    core.Date
		}
	}
	if p := decode(r, &in); p != nil {
		return nil, p
	}
	d := in.Data
	if d.Type != "Matter" {
		return nil, bad("type must be Matter")
	}
	if _, found := s.matters[d.Matter.ID]; !found {
		return nil, notFound
	}
	if d.Date.IsZero() {
		d.Date = core.On(s.clock.Now(), time.UTC)
	}
	n := note{core.Note{Subject: d.Subject, Detail: d.Detail, Date: d.Date}, d.Matter.ID}
	if _, p := one(h, noteRecord(0, n), q); p != nil {
		return nil, p
	}
	id := number(s.putNote(n.matterID, n.Note))
	s.createdNotes = append(s.createdNotes, id)
	return one(h, noteRecord(id, s.notes[id]), q)
}

func decode(r *http.Request, into any) *problem {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(into) != nil {
		return bad("the body is not valid")
	}
	return nil
}

func sortedKeys[V any](m map[int64]V) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func allow(q url.Values, names ...string) *problem {
	for name := range q {
		if !slices.Contains(names, name) && !slices.Contains([]string{"fields", "limit", "order", "page_token"}, name) {
			return bad("unsupported parameter %s", name)
		}
	}
	return nil
}

func one(h http.Header, rec record, q url.Values) (any, *problem) {
	fields, p := parseFields(q.Get("fields"))
	if p != nil {
		return nil, p
	}
	data, p := pick(rec, fields)
	if p != nil {
		return nil, p
	}
	if etag, ok := rec["etag"].(string); ok {
		h.Set("ETag", etag)
	}
	return map[string]any{"data": data}, nil
}

// page answers with one page of records, which are already in the given order.
//
// ponytail: the page token is a position in the list, so a record added or removed between
// two pages shifts the rest. Use the last id as the token if a test ever needs that.
func page(r *http.Request, q url.Values, records []record, order string) (any, *problem) {
	if got := cmp.Or(q.Get("order"), "id(asc)"); got != order {
		return nil, bad("unsupported order")
	}
	limit, err := strconv.Atoi(cmp.Or(q.Get("limit"), "200"))
	if err != nil || limit < 1 || limit > 200 {
		return nil, bad("limit must be 1 to 200")
	}
	start, err := strconv.Atoi(cmp.Or(q.Get("page_token"), q.Get("offset"), "0"))
	if err != nil || start < 0 {
		return nil, bad("unknown page_token or offset")
	}
	if q.Has("offset") && start+limit > 10_000 {
		return nil, &problem{http.StatusUnprocessableEntity, "offset reaches 10,000 records only"}
	}
	fields, p := parseFields(q.Get("fields"))
	if p != nil {
		return nil, p
	}
	start = min(start, len(records))
	end := min(start+limit, len(records))
	data := []any{}
	for _, rec := range records[start:end] {
		picked, p := pick(rec, fields)
		if p != nil {
			return nil, p
		}
		data = append(data, picked)
	}
	paging := map[string]any{}
	if end < len(records) {
		next := url.URL{Scheme: "http", Host: r.Host, Path: r.URL.Path}
		if r.TLS != nil {
			next.Scheme = "https"
		}
		if q.Has("offset") {
			q.Set("offset", strconv.Itoa(end))
		} else {
			q.Set("page_token", strconv.Itoa(end))
		}
		next.RawQuery = q.Encode()
		paging["next"] = next.String()
	}
	return map[string]any{"data": data, "meta": map[string]any{"paging": paging, "records": len(records)}}, nil
}

type field struct {
	name   string
	nested []field
}

// parseFields reads "id,name,matter{id,status}". Like Clio, it refuses braces inside braces.
func parseFields(s string) ([]field, *problem) {
	if s == "" {
		return nil, nil
	}
	var out []field
	for s != "" {
		end := strings.IndexAny(s, ",{}")
		if end < 0 {
			end = len(s)
		}
		f := field{name: s[:end]}
		s = s[end:]
		if f.name == "" {
			return nil, bad("fields is not valid")
		}
		if strings.HasPrefix(s, "{") {
			inner, rest, closed := strings.Cut(s[1:], "}")
			if !closed || inner == "" {
				return nil, bad("fields is not valid")
			}
			if strings.Contains(inner, "{") {
				return nil, bad("fields may be nested one level only")
			}
			nested, p := parseFields(inner)
			if p != nil {
				return nil, p
			}
			f.nested, s = nested, rest
		}
		out = append(out, f)
		if s == "" {
			break
		}
		var more bool
		if s, more = strings.CutPrefix(s, ","); !more || s == "" {
			return nil, bad("fields is not valid")
		}
	}
	return out, nil
}

// pick keeps the named fields of a record. With none named it keeps the id and etag.
func pick(rec record, fields []field) (map[string]any, *problem) {
	out := map[string]any{}
	if len(fields) == 0 {
		for _, name := range []string{"id", "etag"} {
			if v, ok := rec[name]; ok {
				out[name] = v
			}
		}
		return out, nil
	}
	for _, f := range fields {
		v, known := rec[f.name]
		if !known {
			return nil, bad("%s is not a field of this record", f.name)
		}
		switch v := v.(type) {
		case record:
			picked, p := pick(v, f.nested)
			if p != nil {
				return nil, p
			}
			out[f.name] = picked
		case []record:
			list := []any{}
			for _, item := range v {
				picked, p := pick(item, f.nested)
				if p != nil {
					return nil, p
				}
				list = append(list, picked)
			}
			out[f.name] = list
		default:
			out[f.name] = v
		}
	}
	return out, nil
}
