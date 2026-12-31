// Package gmailfake is a stand-in for Gmail: one mailbox, kept in memory, behind the part of
// Gmail's REST API that the gmail package uses. It never contacts Google.
//
// It is an http.Handler, so it works in a test and as a long-running process:
//
//	mailbox := gmailfake.New("office@example.com", clock)
//	server := httptest.NewServer(mailbox) // or http.ListenAndServe(addr, mailbox)
//	client, err := gmail.New(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test"}),
//		option.WithEndpoint(server.URL))
//
// Fill the mailbox:
//
//	thread := mailbox.AddThread(gmailfake.Message{From: ..., To: ..., Subject: "...", Text: "..."})
//	id := mailbox.AddMessage(thread, gmailfake.Message{..., Labels: []string{"SENT"}})
//	labelID := mailbox.AddLabel("Email Replies") // a mailbox starts with no user labels
//	mailbox.DeleteLabel("Email Replies")         // a saved label id now names nothing
//	mailbox.AdvanceHistory(10)                   // the position moves, no message is added
//	mailbox.RepeatChange(id)                     // history reports the message a second time
//
// Look at the result with Drafts, Labels, MessageLabels and Position.
//
// Make it fail:
//
//	mailbox.ExpireHistory()   // positions saved before now are too old
//	mailbox.SetRevoked(true)  // every request gets a 401, until SetRevoked(false)
//	mailbox.FailNext(1, gmailfake.Failure{Status: 429, RetryAfter: 30 * time.Second})
//	mailbox.FailNext(1, gmailfake.Failure{Method: "messages.modify", Status: 500}) // only labelling
//	mailbox.SetPageSize(1)    // lists come in pages of one
//
// It is stricter than Gmail where that catches our mistakes: it refuses a label on a draft
// message, a raw message without CRLF line endings, and a search operator it does not know. A
// draft whose reply headers or subject do not match its thread lands in a new thread.
//
// The search understands words, "quoted phrases", a leading minus, and the operators from: to:
// subject: rfc822msgid: in: after: and before: (the last two with a Unix time). Words match
// anywhere in the text, where Gmail matches whole words.
package gmailfake

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	gmailapi "google.golang.org/api/gmail/v1"

	"luxora/backend/internal/core"
)

// Message is an email to put in the mailbox.
type Message struct {
	From    core.Address
	To, Cc  []core.Address
	Subject string
	// Text and HTML are the two versions of the body. Either can be empty.
	Text, HTML string
	SentAt     time.Time // now, by the server's clock, when zero
	// Labels are label ids. When nil the message is unread in the inbox: INBOX and UNREAD. Use
	// SENT for mail the firm sent.
	Labels []string
	// MessageID and References are the headers. An empty MessageID is made up. When References
	// is nil the message answers the previous one in its thread; an empty slice means none.
	MessageID   string
	References  []string
	Headers     map[string]string // extra headers
	Attachments []core.Attachment // described only, there is no content
}

// Draft is a draft in the mailbox, as a person would see it.
type Draft struct {
	ID, MessageID, ThreadID string
	To, Cc                  []core.Address
	Subject, Body           string
	InReplyTo               string
	References              []string
	Files                   []File // what the draft was created with
}

// File is a file attached to a draft through the API, with its content for a test to look at.
type File struct {
	Name, Type string
	Content    []byte
}

// Failure is an error answer.
type Failure struct {
	// Method limits the failure to one call, by Google's name for it, for example
	// "drafts.create", "messages.modify" or "history.list". Empty means any call.
	Method     string
	Status     int
	Reason     string // for example "userRateLimitExceeded"
	Message    string // Google's sentence; empty means "failure requested by the test"
	RetryAfter time.Duration
	// After makes the call happen and then loses its answer: the caller gets the error
	// although Gmail did what was asked. Without it the call is refused before anything is
	// done.
	After bool
}

type message struct {
	id, threadID string
	date         time.Time
	labels       []string
	payload      *gmailapi.MessagePart
	text         string // the body, for the search
	files        []File
}

type event struct {
	id uint64
	m  *message
}

type plannedFailure struct {
	left int
	Failure
}

// Server is one mailbox. It is safe for concurrent use.
type Server struct {
	mux     *http.ServeMux
	clock   core.Clock
	address string

	mu       sync.Mutex
	lastID   uint64
	history  uint64
	oldest   uint64 // the oldest position still accepted
	events   []event
	messages []*message        // in the order they were added
	drafts   map[string]string // draft id to message id
	sent     []string          // message ids of the drafts that were sent, oldest first
	labels   []*gmailapi.Label // user labels
	pageSize int
	revoked  bool
	failures []*plannedFailure
}

var systemLabels = []string{"INBOX", "SENT", "DRAFT", "UNREAD", "STARRED", "IMPORTANT", "SPAM", "TRASH"}

// New returns an empty mailbox. The clock dates new drafts and messages without a SentAt.
func New(address string, clock core.Clock) *Server {
	s := &Server{mux: http.NewServeMux(), clock: clock, address: address,
		history: 1000, oldest: 1, drafts: map[string]string{}, pageSize: 500}
	handle := func(pattern, method string, h func(*http.Request) (any, error)) {
		verb, path, _ := strings.Cut(pattern, " ")
		s.mux.HandleFunc(verb+" /gmail/v1/users/{user}/"+path, func(w http.ResponseWriter, r *http.Request) {
			s.serve(w, r, method, h)
		})
	}
	handle("GET profile", "getProfile", s.getProfile)
	handle("GET history", "history.list", s.listHistory)
	handle("GET messages", "messages.list", s.listMessages)
	handle("POST messages/{id}/modify", "messages.modify", s.modifyMessage)
	handle("GET threads", "threads.list", s.listThreads)
	handle("GET threads/{id}", "threads.get", s.getThread)
	handle("POST drafts", "drafts.create", s.createDraft)
	// The same call as an upload, for an email with files.
	s.mux.HandleFunc("POST /upload/gmail/v1/users/{user}/drafts", func(w http.ResponseWriter, r *http.Request) {
		s.serve(w, r, "drafts.create", s.createDraft)
	})
	handle("GET drafts/{id}", "drafts.get", s.getDraft)
	handle("PUT drafts/{id}", "drafts.update", s.updateDraft)
	handle("DELETE drafts/{id}", "drafts.delete", s.deleteDraft)
	handle("POST drafts/send", "drafts.send", s.sendDraft)
	handle("GET labels", "labels.list", s.listLabels)
	handle("POST labels", "labels.create", s.createLabel)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// ---- Filling the mailbox ----

// AddThread starts a conversation with these messages and returns its id.
func (s *Server) AddThread(messages ...Message) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.newID()
	for _, m := range messages {
		s.addSeed(id, m)
	}
	return id
}

// AddMessage adds a message to a conversation and returns the message's id.
func (s *Server) AddMessage(threadID string, m Message) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addSeed(threadID, m).id
}

// AddLabel creates a user label and returns its id.
func (s *Server) AddLabel(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addLabel(&gmailapi.Label{Name: name}).Id
}

// DeleteLabel removes a user label, also from every message.
func (s *Server) DeleteLabel(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.labels {
		if l.Name == name {
			for _, m := range s.messages {
				m.labels = slices.DeleteFunc(m.labels, func(id string) bool { return id == l.Id })
			}
		}
	}
	s.labels = slices.DeleteFunc(s.labels, func(l *gmailapi.Label) bool { return l.Name == name })
}

// AdvanceHistory moves the position without adding a message, as other changes in Gmail do.
func (s *Server) AdvanceHistory(by uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history += by
}

// RepeatChange makes history report a message as added once more.
func (s *Server) RepeatChange(messageID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.message(messageID); m != nil {
		s.history++
		s.events = append(s.events, event{s.history, m})
	}
}

// ---- Failures ----

// ExpireHistory makes every position given out so far too old.
func (s *Server) ExpireHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history++
	s.oldest = s.history
}

// SetRevoked takes the access away, or gives it back.
func (s *Server) SetRevoked(revoked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked = revoked
}

// FailNext makes the next count matching requests fail. They change nothing.
func (s *Server) FailNext(count int, f Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, &plannedFailure{count, f})
}

// SetPageSize limits how many entries one page of a list holds.
func (s *Server) SetPageSize(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pageSize = max(n, 1)
}

// ---- Looking at the mailbox ----

// Position is the current history position.
func (s *Server) Position() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strconv.FormatUint(s.history, 10)
}

// Drafts returns the drafts that exist now, oldest first.
func (s *Server) Drafts() []Draft {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Draft{}
	for id, messageID := range s.drafts {
		m := s.message(messageID)
		out = append(out, Draft{
			ID: id, MessageID: m.id, ThreadID: m.threadID, Files: m.files,
			To: addresses(m.header("To")), Cc: addresses(m.header("Cc")),
			Subject: m.header("Subject"), Body: m.text,
			InReplyTo: m.header("In-Reply-To"), References: strings.Fields(m.header("References")),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Sent returns the messages that were sent from this mailbox through the API, oldest first: the
// drafts that are no longer drafts. Mail put in with a SENT label is not among them. ID is
// empty, because a sent message has no draft.
func (s *Server) Sent() []Draft {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Draft{}
	for _, id := range s.sent {
		if m := s.message(id); m != nil {
			out = append(out, Draft{
				MessageID: m.id, ThreadID: m.threadID,
				To: addresses(m.header("To")), Cc: addresses(m.header("Cc")),
				Subject: m.header("Subject"), Body: m.text,
				InReplyTo: m.header("In-Reply-To"), References: strings.Fields(m.header("References")),
			})
		}
	}
	return out
}

// PersonSends is a person pressing Send on a draft in Gmail. The email is in the mailbox's sent
// mail afterwards, but not in Sent(), which lists only what was sent through the API. It
// returns the id of the sent message, or "" when there is no such draft.
func (s *Server) PersonSends(draftID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, found := s.drafts[draftID]
	if !found {
		return ""
	}
	draft := s.message(old)
	sent := &message{id: s.newID(), threadID: draft.threadID, date: s.clock.Now(), labels: []string{"SENT"},
		payload: draft.payload, text: draft.text}
	s.remove(old)
	delete(s.drafts, draftID)
	return s.add(sent).id
}

// PersonDiscards is a person discarding a draft in Gmail.
func (s *Server) PersonDiscards(draftID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, found := s.drafts[draftID]; found {
		s.remove(old)
		delete(s.drafts, draftID)
	}
}

// PersonReads is a person opening an email in Gmail: it is no longer unread. As in Gmail, that
// adds no message to the history.
func (s *Server) PersonReads(messageID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.message(messageID); m != nil {
		m.labels = slices.DeleteFunc(slices.Clone(m.labels), func(label string) bool { return label == "UNREAD" })
	}
}

// PersonOpens is a person opening a conversation in Gmail: none of its emails is unread any
// more. It says whether there is such a conversation.
func (s *Server) PersonOpens(threadID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	messages := s.thread(threadID)
	for _, m := range messages {
		m.labels = slices.DeleteFunc(slices.Clone(m.labels), func(label string) bool { return label == "UNREAD" })
	}
	return len(messages) > 0
}

// ChangeDraft is a person editing a draft in Gmail without touching its words: each header is
// set to the given value (an empty value removes it), and the attachments are added. As in
// Gmail, the draft keeps its id and its message gets a new one.
func (s *Server) ChangeDraft(draftID string, headers map[string]string, attachments ...core.Attachment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.message(s.drafts[draftID])
	if old == nil {
		return
	}
	m := &message{id: s.newID(), threadID: old.threadID, date: s.clock.Now(), labels: slices.Clone(old.labels), text: old.text}
	var kept []*gmailapi.MessagePartHeader
	for _, h := range old.payload.Headers {
		_, replaced := headers[h.Name]
		if !replaced && !strings.EqualFold(h.Name, "Content-Type") {
			kept = append(kept, h)
		}
	}
	for name, value := range headers {
		if value != "" {
			kept = append(kept, &gmailapi.MessagePartHeader{Name: name, Value: value})
		}
	}
	body := textPart("text/plain", old.text)
	if len(attachments) > 0 {
		body = &gmailapi.MessagePart{MimeType: "multipart/mixed", Parts: []*gmailapi.MessagePart{body}}
		for i, a := range attachments {
			body.Parts = append(body.Parts, &gmailapi.MessagePart{Filename: a.Filename, MimeType: a.MimeType,
				Body: &gmailapi.MessagePartBody{Size: a.Size, AttachmentId: fmt.Sprintf("attachment-%s-%d", m.id, i)}})
		}
	}
	body.Headers = append(kept, body.Headers...)
	m.payload = body
	s.remove(old.id)
	s.drafts[draftID] = s.add(m).id
}

// Labels returns the names of the user labels.
func (s *Server) Labels() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, l := range s.labels {
		out = append(out, l.Name)
	}
	return out
}

// MessageLabels returns the labels on a message: names for user labels, ids for Gmail's own.
func (s *Server) MessageLabels(messageID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	if m := s.message(messageID); m != nil {
		for _, id := range m.labels {
			if l := s.label(id); l != nil {
				id = l.Name
			}
			out = append(out, id)
		}
	}
	return out
}

// ---- The state, used with the lock held ----

func (s *Server) newID() string {
	s.lastID++
	return fmt.Sprintf("%016x", 0x19b0000000000000+s.lastID)
}

func (s *Server) message(id string) *message {
	for _, m := range s.messages {
		if m.id == id {
			return m
		}
	}
	return nil
}

func (s *Server) thread(id string) []*message {
	var out []*message
	for _, m := range s.messages {
		if m.threadID == id {
			out = append(out, m)
		}
	}
	return out
}

func (s *Server) label(id string) *gmailapi.Label {
	for _, l := range s.labels {
		if l.Id == id {
			return l
		}
	}
	return nil
}

func (s *Server) addLabel(l *gmailapi.Label) *gmailapi.Label {
	s.lastID++
	l.Id, l.Type = fmt.Sprintf("Label_%d", s.lastID), "user"
	s.labels = append(s.labels, l)
	return l
}

func (s *Server) add(m *message) *message {
	s.messages = append(s.messages, m)
	s.history++
	s.events = append(s.events, event{s.history, m})
	return m
}

func (s *Server) remove(id string) {
	s.messages = slices.DeleteFunc(s.messages, func(m *message) bool { return m.id == id })
	s.events = slices.DeleteFunc(s.events, func(e event) bool { return e.m.id == id })
	s.history++
}

func (s *Server) addSeed(threadID string, in Message) *message {
	m := &message{id: s.newID(), threadID: threadID, date: in.SentAt, labels: slices.Clone(in.Labels), text: in.Text + in.HTML}
	if m.date.IsZero() {
		m.date = s.clock.Now()
	}
	if in.Labels == nil {
		m.labels = []string{"INBOX", "UNREAD"}
	}
	if in.MessageID == "" {
		in.MessageID = "<" + m.id + "@mail.example.com>"
	}
	if earlier := s.thread(threadID); len(earlier) > 0 && in.References == nil {
		parent := earlier[len(earlier)-1]
		in.References = append(strings.Fields(parent.header("References")), parent.header("Message-ID"))
	}

	headers := []*gmailapi.MessagePartHeader{
		{Name: "From", Value: join([]core.Address{in.From})},
		{Name: "To", Value: join(in.To)},
		{Name: "Subject", Value: in.Subject},
		{Name: "Date", Value: m.date.Format(time.RFC1123Z)},
		// Many mail programs write "Message-Id". Header names have no fixed case.
		{Name: "Message-Id", Value: in.MessageID},
	}
	if len(in.Cc) > 0 {
		headers = append(headers, &gmailapi.MessagePartHeader{Name: "Cc", Value: join(in.Cc)})
	}
	if n := len(in.References); n > 0 {
		headers = append(headers,
			&gmailapi.MessagePartHeader{Name: "In-Reply-To", Value: in.References[n-1]},
			&gmailapi.MessagePartHeader{Name: "References", Value: strings.Join(in.References, " ")})
	}
	for name, value := range in.Headers {
		headers = append(headers, &gmailapi.MessagePartHeader{Name: name, Value: value})
	}

	var body *gmailapi.MessagePart
	switch {
	case in.HTML == "":
		body = textPart("text/plain", in.Text)
	case in.Text == "":
		body = textPart("text/html", in.HTML)
	default:
		body = &gmailapi.MessagePart{MimeType: "multipart/alternative",
			Parts: []*gmailapi.MessagePart{textPart("text/plain", in.Text), textPart("text/html", in.HTML)}}
	}
	if len(in.Attachments) > 0 {
		body = &gmailapi.MessagePart{MimeType: "multipart/mixed", Parts: []*gmailapi.MessagePart{body}}
		for i, a := range in.Attachments {
			body.Parts = append(body.Parts, &gmailapi.MessagePart{Filename: a.Filename, MimeType: a.MimeType,
				Body: &gmailapi.MessagePartBody{Size: a.Size, AttachmentId: fmt.Sprintf("attachment-%s-%d", m.id, i)}})
		}
	}
	body.Headers = append(headers, body.Headers...)
	m.payload = body
	return s.add(m)
}

func textPart(mimeType, text string) *gmailapi.MessagePart {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
	return &gmailapi.MessagePart{
		MimeType: mimeType,
		Headers:  []*gmailapi.MessagePartHeader{{Name: "Content-Type", Value: mimeType + `; charset="UTF-8"`}},
		Body:     &gmailapi.MessagePartBody{Data: base64.URLEncoding.EncodeToString([]byte(text)), Size: int64(len(text))},
	}
}

func (m *message) header(name string) string {
	for _, h := range m.payload.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

func (m *message) has(label string) bool { return slices.Contains(m.labels, label) }

func (m *message) ref() *gmailapi.Message {
	return &gmailapi.Message{Id: m.id, ThreadId: m.threadID, LabelIds: m.labels}
}

func join(list []core.Address) string {
	var out []string
	for _, a := range list {
		out = append(out, (&mail.Address{Name: a.Name, Address: a.Email}).String())
	}
	return strings.Join(out, ", ")
}

func addresses(header string) []core.Address {
	list, _ := mail.ParseAddressList(header)
	var out []core.Address
	for _, a := range list {
		out = append(out, core.Address{Name: a.Name, Email: a.Address})
	}
	return out
}

// ---- HTTP ----

type apiError struct {
	status          int
	reason, message string
	retryAfter      time.Duration
}

func (e *apiError) Error() string { return e.message }

func badRequest(message string) error {
	return &apiError{status: 400, reason: "invalidArgument", message: message}
}

var errNotFound = &apiError{status: 404, reason: "notFound", message: "Requested entity was not found."}

func (s *Server) serve(w http.ResponseWriter, r *http.Request, method string, handler func(*http.Request) (any, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	answer, err := any(nil), s.refuse(r, method)
	var lost *lostAnswer
	switch {
	case errors.As(err, &lost):
		if _, err = handler(r); err == nil {
			err = lost.apiError
		}
	case err == nil:
		answer, err = handler(r)
	}
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	if err != nil {
		e := &apiError{status: 500, reason: "backendError", message: "internal error"}
		errors.As(err, &e)
		if e.retryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(e.retryAfter.Seconds())))
		}
		w.WriteHeader(e.status)
		answer = map[string]any{"error": map[string]any{"code": e.status, "message": e.message,
			"errors": []map[string]string{{"domain": "global", "reason": e.reason, "message": e.message}}}}
	} else if answer == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = json.NewEncoder(w).Encode(answer) // the client has gone when this fails
}

func (s *Server) refuse(r *http.Request, method string) error {
	if s.revoked || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		return &apiError{status: 401, reason: "authError", message: "Invalid Credentials"}
	}
	if user := r.PathValue("user"); user != "me" && user != s.address {
		return &apiError{status: 403, reason: "forbidden", message: "Delegation denied"}
	}
	for _, f := range s.failures {
		if f.left > 0 && (f.Method == "" || f.Method == method) {
			f.left--
			failure := &apiError{status: f.Status, reason: f.Reason, message: cmp.Or(f.Message, "failure requested by the test"), retryAfter: f.RetryAfter}
			if f.After {
				return &lostAnswer{failure}
			}
			return failure
		}
	}
	return nil
}

// lostAnswer is a failure that is reported only after the call was carried out.
type lostAnswer struct{ *apiError }

// page cuts one page out of a list. A page token is the offset of the next page.
func page[T any](s *Server, r *http.Request, all []T) (part []T, next string, err error) {
	size := 100
	if v := r.FormValue("maxResults"); v != "" {
		if size, err = strconv.Atoi(v); err != nil || size < 1 || size > 500 {
			return nil, "", badRequest("Invalid maxResults")
		}
	}
	size = min(size, s.pageSize)
	start := 0
	if v := r.FormValue("pageToken"); v != "" {
		if start, err = strconv.Atoi(v); err != nil || start < 0 {
			return nil, "", badRequest("Invalid pageToken")
		}
	}
	start = min(start, len(all))
	end := min(start+size, len(all))
	if end < len(all) {
		next = strconv.Itoa(end)
	}
	return all[start:end], next, nil
}

func (s *Server) getProfile(*http.Request) (any, error) {
	return &gmailapi.Profile{EmailAddress: s.address, HistoryId: s.history, MessagesTotal: int64(len(s.messages))}, nil
}

func (s *Server) listHistory(r *http.Request) (any, error) {
	start, err := strconv.ParseUint(r.FormValue("startHistoryId"), 10, 64)
	if err != nil {
		return nil, badRequest("Missing or invalid startHistoryId")
	}
	if start < s.oldest {
		return nil, errNotFound
	}
	var all []*gmailapi.History
	if types := r.Form["historyTypes"]; len(types) == 0 || slices.Contains(types, "messageAdded") {
		for _, e := range s.events {
			if e.id > start {
				all = append(all, &gmailapi.History{Id: e.id, Messages: []*gmailapi.Message{{Id: e.m.id, ThreadId: e.m.threadID}},
					MessagesAdded: []*gmailapi.HistoryMessageAdded{{Message: e.m.ref()}}})
			}
		}
	}
	part, next, err := page(s, r, all)
	if err != nil {
		return nil, err
	}
	return &gmailapi.ListHistoryResponse{History: part, HistoryId: s.history, NextPageToken: next}, nil
}

// search returns the matching messages, newest first.
func (s *Server) search(r *http.Request) ([]*message, error) {
	matches, err := parseQuery(r.FormValue("q"))
	if err != nil {
		return nil, err
	}
	var out []*message
	for _, m := range s.messages {
		if hidden := m.has("SPAM") || m.has("TRASH"); matches(m) && (!hidden || r.FormValue("includeSpamTrash") == "true") {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].date.After(out[j].date) })
	return out, nil
}

func (s *Server) listMessages(r *http.Request) (any, error) {
	found, err := s.search(r)
	if err != nil {
		return nil, err
	}
	part, next, err := page(s, r, found)
	if err != nil {
		return nil, err
	}
	out := &gmailapi.ListMessagesResponse{NextPageToken: next, ResultSizeEstimate: int64(len(found))}
	for _, m := range part {
		out.Messages = append(out.Messages, &gmailapi.Message{Id: m.id, ThreadId: m.threadID})
	}
	return out, nil
}

func (s *Server) listThreads(r *http.Request) (any, error) {
	found, err := s.search(r)
	if err != nil {
		return nil, err
	}
	var threads []*gmailapi.Thread
	seen := map[string]bool{}
	for _, m := range found {
		if !seen[m.threadID] {
			seen[m.threadID] = true
			threads = append(threads, &gmailapi.Thread{Id: m.threadID, HistoryId: s.history})
		}
	}
	part, next, err := page(s, r, threads)
	if err != nil {
		return nil, err
	}
	return &gmailapi.ListThreadsResponse{Threads: part, NextPageToken: next, ResultSizeEstimate: int64(len(threads))}, nil
}

func (s *Server) getThread(r *http.Request) (any, error) {
	if r.FormValue("format") != "full" {
		return nil, badRequest("the stand-in only knows format=full")
	}
	out := &gmailapi.Thread{Id: r.PathValue("id"), HistoryId: s.history}
	for _, m := range s.thread(out.Id) {
		full := m.ref()
		full.InternalDate, full.Payload = m.date.UnixMilli(), m.payload
		out.Messages = append(out.Messages, full)
	}
	if len(out.Messages) == 0 {
		return nil, errNotFound
	}
	return out, nil
}

func (s *Server) modifyMessage(r *http.Request) (any, error) {
	var in gmailapi.ModifyMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, badRequest("Invalid JSON")
	}
	m := s.message(r.PathValue("id"))
	switch {
	case m == nil:
		return nil, errNotFound
	case m.has("DRAFT"):
		return nil, badRequest("Labels cannot be applied to draft messages")
	case len(in.RemoveLabelIds) > 0:
		return nil, badRequest("the stand-in does not remove labels")
	}
	for _, id := range in.AddLabelIds {
		if s.label(id) == nil && !slices.Contains(systemLabels, id) {
			return nil, badRequest("Invalid label: " + id)
		}
	}
	for _, id := range in.AddLabelIds {
		if !m.has(id) {
			m.labels = append(m.labels, id)
			s.history++
		}
	}
	return m.ref(), nil
}

func (s *Server) createDraft(r *http.Request) (any, error) {
	m, err := s.readDraft(r)
	if err != nil {
		return nil, err
	}
	s.lastID++
	id := fmt.Sprintf("r%016d", s.lastID)
	s.drafts[id] = s.add(m).id
	return &gmailapi.Draft{Id: id, Message: m.ref()}, nil
}

func (s *Server) getDraft(r *http.Request) (any, error) {
	if r.FormValue("format") != "full" {
		return nil, badRequest("the stand-in only knows format=full")
	}
	id := r.PathValue("id")
	messageID, found := s.drafts[id]
	if !found {
		return nil, errNotFound
	}
	m := s.message(messageID)
	full := m.ref()
	full.InternalDate, full.Payload = m.date.UnixMilli(), m.payload
	return &gmailapi.Draft{Id: id, Message: full}, nil
}

func (s *Server) updateDraft(r *http.Request) (any, error) {
	id := r.PathValue("id")
	old, found := s.drafts[id]
	if !found {
		return nil, errNotFound
	}
	m, err := s.readDraft(r)
	if err != nil {
		return nil, err
	}
	s.remove(old)
	s.drafts[id] = s.add(m).id
	return &gmailapi.Draft{Id: id, Message: m.ref()}, nil
}

func (s *Server) deleteDraft(r *http.Request) (any, error) {
	id := r.PathValue("id")
	messageID, found := s.drafts[id]
	if !found {
		return nil, errNotFound
	}
	s.remove(messageID)
	delete(s.drafts, id)
	return nil, nil
}

// sendDraft does what Gmail does: the draft is gone, and its message is filed as sent under a
// new id, in the same thread.
func (s *Server) sendDraft(r *http.Request) (any, error) {
	var in gmailapi.Draft
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, badRequest("Invalid JSON")
	}
	old, found := s.drafts[in.Id]
	if !found {
		return nil, errNotFound
	}
	draft := s.message(old)
	if len(addresses(draft.header("To"))) == 0 {
		return nil, badRequest("Recipient address required")
	}
	sent := &message{id: s.newID(), threadID: draft.threadID, date: s.clock.Now(), labels: []string{"SENT"},
		payload: draft.payload, text: draft.text}
	s.remove(old)
	delete(s.drafts, in.Id)
	s.sent = append(s.sent, s.add(sent).id)
	return sent.ref(), nil
}

// readDraft reads the message of a draft and decides which thread it belongs to.
func (s *Server) readDraft(r *http.Request) (*message, error) {
	in, raw, err := draftRequest(r)
	if err != nil {
		return nil, err
	}
	if n := strings.Count(string(raw), "\n"); n != strings.Count(string(raw), "\r\n") {
		return nil, badRequest("the message has a line ending that is not CRLF")
	}
	parsed, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		return nil, badRequest("the message is not valid RFC 2822")
	}
	text, files, err := readBody(parsed)
	if err != nil {
		return nil, badRequest("the message body cannot be decoded")
	}

	m := &message{id: s.newID(), date: s.clock.Now(), labels: []string{"DRAFT"}, text: strings.ReplaceAll(string(text), "\r\n", "\n"), files: files}
	m.payload = textPart("text/plain", m.text)
	if len(files) > 0 {
		m.payload = &gmailapi.MessagePart{MimeType: "multipart/mixed", Parts: []*gmailapi.MessagePart{m.payload}}
		for i, f := range files {
			m.payload.Parts = append(m.payload.Parts, &gmailapi.MessagePart{Filename: f.Name, MimeType: f.Type,
				Body: &gmailapi.MessagePartBody{Size: int64(len(f.Content)), AttachmentId: fmt.Sprintf("attachment-%s-%d", m.id, i)}})
		}
	}
	for name, values := range parsed.Header {
		value := values[0]
		if name == "Subject" {
			if value, err = new(mime.WordDecoder).DecodeHeader(value); err != nil {
				return nil, badRequest("the subject cannot be decoded")
			}
		}
		if name != "Content-Type" { // textPart has set it
			m.payload.Headers = append(m.payload.Headers, &gmailapi.MessagePartHeader{Name: name, Value: value})
		}
	}
	m.payload.Headers = append(m.payload.Headers,
		&gmailapi.MessagePartHeader{Name: "From", Value: "<" + s.address + ">"},
		&gmailapi.MessagePartHeader{Name: "Message-ID", Value: "<" + m.id + "@mail.example.com>"})

	m.threadID = m.id // a new thread has the id of its first message
	if in.Message.ThreadId != "" {
		thread := s.thread(in.Message.ThreadId)
		if len(thread) == 0 {
			return nil, errNotFound
		}
		if belongs(m, thread) {
			m.threadID = in.Message.ThreadId
		}
	}
	return m, nil
}

// maxUpload is the size Google states for the upload of a draft.
const maxUpload = 36700160

// draftRequest reads what a request says about a draft, and its email: from the JSON, or from an
// upload, which is the JSON and the email one after the other.
func draftRequest(r *http.Request) (in gmailapi.Draft, raw []byte, err error) {
	if !strings.HasPrefix(r.URL.Path, "/upload/") {
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Message == nil {
			return in, nil, badRequest("Invalid JSON")
		}
		raw, err = base64.URLEncoding.DecodeString(in.Message.Raw)
		if err != nil || len(raw) == 0 {
			return in, nil, badRequest("Invalid value for ByteString")
		}
		return in, raw, nil
	}
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/related" || r.FormValue("uploadType") != "multipart" {
		return in, nil, badRequest("the stand-in only knows uploadType=multipart")
	}
	parts := multipart.NewReader(r.Body, params["boundary"])
	about, err := parts.NextPart()
	if err != nil || json.NewDecoder(about).Decode(&in) != nil || in.Message == nil {
		return in, nil, badRequest("Invalid JSON")
	}
	email, err := parts.NextPart()
	if err != nil || !strings.HasPrefix(email.Header.Get("Content-Type"), "message/") {
		return in, nil, badRequest("Media type is not supported. Valid media types: [message/*]")
	}
	raw, err = io.ReadAll(email)
	if err != nil {
		return in, nil, badRequest("the upload cannot be read")
	}
	if len(raw) > maxUpload {
		return in, nil, &apiError{status: 413, reason: "uploadTooLarge", message: "Request is too large"}
	}
	return in, raw, nil
}

func decoded(encoding string, body io.Reader) ([]byte, error) {
	switch strings.ToLower(encoding) {
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, body)
	}
	return io.ReadAll(body)
}

// readBody returns an email's text and its files.
func readBody(email *mail.Message) (text []byte, files []File, err error) {
	kind, params, _ := mime.ParseMediaType(email.Header.Get("Content-Type"))
	if kind != "multipart/mixed" {
		text, err = decoded(email.Header.Get("Content-Transfer-Encoding"), email.Body)
		return text, nil, err
	}
	parts := multipart.NewReader(email.Body, params["boundary"])
	for {
		part, err := parts.NextRawPart()
		if err == io.EOF {
			return text, files, nil
		}
		if err != nil {
			return nil, nil, err
		}
		content, err := decoded(part.Header.Get("Content-Transfer-Encoding"), part)
		if err != nil {
			return nil, nil, err
		}
		disposition, names, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err == nil && disposition == "attachment" {
			files = append(files, File{Name: names["filename"], Type: part.Header.Get("Content-Type"), Content: content})
		} else {
			text = content
		}
	}
}

// belongs applies Google's rule for keeping a draft in a thread: it answers a message of the
// thread, by its Message-ID, under the same subject.
func belongs(draft *message, thread []*message) bool {
	for _, parent := range thread {
		id := parent.header("Message-ID")
		if draft.header("In-Reply-To") == id && slices.Contains(strings.Fields(draft.header("References")), id) {
			return bareSubject(draft) == bareSubject(parent)
		}
	}
	return false
}

func bareSubject(m *message) string {
	subject := strings.ToLower(strings.TrimSpace(m.header("Subject")))
	return strings.TrimSpace(strings.TrimPrefix(subject, "re:"))
}

func (s *Server) listLabels(*http.Request) (any, error) {
	out := &gmailapi.ListLabelsResponse{}
	for _, id := range systemLabels {
		out.Labels = append(out.Labels, &gmailapi.Label{Id: id, Name: id, Type: "system"})
	}
	out.Labels = append(out.Labels, s.labels...)
	return out, nil
}

func (s *Server) createLabel(r *http.Request) (any, error) {
	var in gmailapi.Label
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name == "" {
		return nil, badRequest("Invalid label name")
	}
	for _, l := range s.labels {
		if strings.EqualFold(l.Name, in.Name) {
			return nil, &apiError{status: 409, reason: "aborted", message: "Label name exists or conflicts"}
		}
	}
	return s.addLabel(&in), nil
}
