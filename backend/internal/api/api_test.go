package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/contract"
	"luxora/backend/internal/ai"
	"luxora/backend/internal/config"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/inbox"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/review"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
	"luxora/backend/internal/testkit"
)

const (
	otherAdmin = "kim.park@other.example"
	footer     = "This email is confidential and intended only for the named recipient."
	ending     = "\n\nRegards,\nExample Law Closing\n\n" + footer
	draft      = "Dear Counsel,\n\nPlease send the survey." + ending
)

var (
	morning = time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC) // Wednesday, 10:00 AM in New York
	dana    = core.Address{Name: "Dana Pike", Email: "dana@pike-law.example"}
	office  = core.Address{Name: "Example Law", Email: testkit.MailboxAddress}
)

// site is the API over a testkit World, with a second firm that has one administrator and
// nothing else.
type site struct {
	*testkit.World
	// config is the installation's settings. call adds who is asking.
	config  config.Config
	options ai.Options
	queue   *queue.Client
	otherID string
	log     lockedBuffer

	change, check, match, manual string // review items, once filled
	threadID, matter, task       string
	// matterID is our id of the matter, which has two conversations: threadID and second.
	matterID, second string
	// emailThread is our id of what the email dashboard keeps about threadID.
	emailThread string
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{World: testkit.New(t, morning), options: ai.Options{AllowPrivateAddresses: true}}
	s.otherID = s.DB.Firm(t, "Other Law")
	s.DB.User(t, s.otherID, otherAdmin, "administrator")
	var err error
	if s.queue, err = queue.New(s.DB.App, queue.Options{}); err != nil {
		t.Fatal(err)
	}
	return s
}

// call sends one request as a user and returns the status and the body. body may be nil, a
// string to send as it is, or a value to send as JSON.
func (s *site) call(t *testing.T, email, method, path string, body any) (int, string) {
	t.Helper()
	settings := s.config
	settings.DevLogin = email
	server := &Server{Config: settings, Pool: s.DB.App, Log: slog.New(slog.NewTextHandler(&s.log, nil)), Clock: s.Clock,
		Connectors: s.Connectors, Box: s.Box, AIOptions: s.options, Queue: s.queue}
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(b)
	case form:
		reader = strings.NewReader(b.body)
	default:
		encoded, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Host = "localhost:8080"
	request.Header.Set("Content-Type", "application/json")
	if b, ok := body.(form); ok {
		request.Header.Set("Content-Type", b.contentType)
		request.Header.Set(filesHeader, "1")
	}
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

// want sends a request and checks the status and, when it is not empty, a part of the answer.
func (s *site) want(t *testing.T, status int, part, email, method, path string, body any) string {
	t.Helper()
	got, answer := s.call(t, email, method, path, body)
	if got != status || !strings.Contains(answer, part) {
		t.Errorf("%s %s as %q: %d %s; want %d with %q", method, path, email, got, answer, status, part)
	}
	return answer
}

func (s *site) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	if _, err := s.DB.Owner.Exec(context.Background(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

func (s *site) one(t *testing.T, query string, args ...any) (value string) {
	t.Helper()
	if err := s.DB.Owner.QueryRow(context.Background(), query, args...).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

// fill gives the firm something on every screen.
func (s *site) fill(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	due := core.MustDate("2026-12-23")
	s.matter = s.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0377"})
	s.task = s.Clio.AddTask(core.Task{MatterProviderID: s.matter, Name: "Follow up re: survey", DueDate: &due, AssigneeID: "5"})
	s.threadID = s.Mailbox.AddThread()
	request := s.Mailbox.AddMessage(s.threadID, gmailfake.Message{From: office, To: []core.Address{dana}, Cc: []core.Address{{Email: "lee@pike-law.example"}},
		Subject: "Survey", Text: "Please send the <b>survey</b>.", Labels: []string{"SENT"}, SentAt: morning.Add(-48 * time.Hour)})
	s.Mailbox.AddMessage(s.threadID, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Re: Survey", Text: "Next week.",
		Headers: testkit.Verified(dana), SentAt: morning.Add(-24 * time.Hour)})
	mailbox, err := s.Connectors.Gmail(ctx, s.FirmID, s.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := mailbox.Thread(ctx, s.threadID)
	if err != nil {
		t.Fatal(err)
	}
	created, err := mailbox.CreateReplyDraft(ctx, thread.Messages[0], []core.Address{dana}, nil, draft)
	if err != nil {
		t.Fatal(err)
	}
	// A second conversation of the matter with the same person, which a delegate wrote.
	s.second = s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Closing date", Text: "Is January 8 possible?",
		Labels: []string{"SENT"}, SentAt: morning.Add(-20 * time.Hour), Headers: map[string]string{"X-Google-Sender-Delegation": testkit.StaffEmail + " Trusted Delivery"}})
	other, err := mailbox.Thread(ctx, s.second)
	if err != nil {
		t.Fatal(err)
	}

	report, err := contract.File("daily-report.json")
	if err != nil {
		t.Fatal(err)
	}
	s.InFirm(t, func(tx pgx.Tx) error {
		if s.matterID, err = store.SaveMatter(ctx, tx, core.Matter{ProviderID: s.matter, DisplayNumber: "2026-0377", Status: "Open"}); err != nil {
			return err
		}
		for _, conversation := range []core.Thread{thread, other} {
			who, err := store.LoadSenders(ctx, tx, s.MailboxID, conversation)
			if err != nil {
				return err
			}
			err = store.LinkThread(ctx, tx, store.ThreadLink{IntegrationID: s.MailboxID, ThreadID: conversation.ID, MatterID: s.matterID, Method: rules.MatchFollowUp, Confidence: 1})
			if err != nil {
				return err
			}
			summary := rules.Summarise(conversation, who.Mailbox, []string{testkit.MailboxAddress}, who.Staff, who.Ours)
			if _, err := store.SaveThreadSummary(ctx, tx, s.MailboxID, conversation.ID, summary); err != nil {
				return err
			}
		}
		// Someone has looked at the two before.
		if _, err := tx.Exec(ctx, `insert into matter_conversations (firm_id, matter_id, status, decided_by, decided_at, conversations_at_decision)
			values (current_firm(), $1, 'keep_separate', $2, now(), 2)`, s.matterID, s.AdminID); err != nil {
			return err
		}
		taskID, err := store.SaveTask(ctx, tx, core.Task{ProviderID: s.task, MatterProviderID: s.matter, Name: "Follow up re: survey", DueDate: &due}, core.DueToday)
		if err != nil {
			return err
		}
		confidence := 0.96
		context := core.ReviewPayload{MatterLabel: "2026-0377 · Delgado purchase", TaskName: "Follow up re: survey",
			CustomFields: []core.ReviewField{{Name: "DEAD", Value: "No", Source: "Clio matter 2026-0377, custom field"}},
			Evidence:     []core.ReviewEvidence{{Source: "Gmail", Reference: s.threadID, Description: "No reply."}}}
		change, check, match := context, context, context
		change.ProposedChange = &core.ProposedChange{Summary: "Create a task in Clio", Fields: []core.NameValue{{Name: "Priority", Value: "High"}},
			Note: "The original task is not edited.", CreateTask: &core.ProposedTask{MatterProviderID: s.matter, Name: "Call Dana Pike - survey",
				Description: "No reply after 3 reminder days.", Priority: "High", DueDate: core.MustDate("2026-12-24"), AssigneeID: "5", IdempotencyKey: "key-1"}}
		check.Draft, check.GmailDraftID, check.ReplyToMessageID, check.DraftTo = draft, created.ID, request, []core.Address{dana}
		match.Candidates = []core.ReviewCandidate{{ID: "cand-1", Matter: "2026-0377", Task: "Follow up", Confidence: 0.58, Evidence: "Same sender.", MatterID: "internal-id"}}
		for _, item := range []struct {
			id *string
			store.ReviewItem
		}{
			{&s.change, store.ReviewItem{Kind: "clio_change", TaskID: taskID, Person: "Dana Pike", DueStatus: core.Overdue, Confidence: &confidence,
				InstructionVersion: 1, Model: "stand-in", IntegrationID: s.MailboxID, ProviderThreadID: s.threadID, Payload: change}},
			{&s.check, store.ReviewItem{Kind: "draft_check", GmailLabel: core.LabelEmailReplies, IntegrationID: s.MailboxID, ProviderThreadID: s.threadID, Payload: check}},
			{&s.match, store.ReviewItem{Kind: "unclear_match", Payload: match}},
			{&s.manual, store.ReviewItem{Kind: "manual"}},
		} {
			item.Title, item.Reason = "A title", "A reason."
			if *item.id, _, err = store.AddReviewItem(ctx, tx, item.ReviewItem); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `insert into daily_runs (firm_id, run_date, status, finished_at, report)
			values (current_firm(), '2026-12-23', 'completed', now(), $1), (current_firm(), '2026-12-24', 'running', null, '{}')`, report)
		return err
	})
	s.evaluated(t, "stand-in", s.Firm(t).AI.Endpoint)
	s.exec(t, "update integrations set last_successful_sync_at = now(), scopes = '{Read messages}' where id = $1", s.MailboxID)
	s.exec(t, "update users set last_sign_in_at = now() where id = $1", s.AdminID)
	s.exec(t, "insert into bank_files (firm_id, property_address, received_on, closed_on) values ($1, '14 Example Street', '2026-12-07', '2026-12-15')", s.FirmID)
	// What the email dashboard keeps, as the check of the mailbox leaves it: Dana's answer of
	// yesterday waits, unread, and Dana is a VIP client.
	watched := inbox.Deps{Pool: s.DB.App, Clock: s.Clock, Log: slog.New(slog.DiscardHandler)}
	if err := watched.AfterCheck(ctx, s.FirmID, s.MailboxID, mailbox); err != nil {
		t.Fatal(err)
	}
	s.emailThread = s.one(t, "select id::text from email_threads where provider_thread_id = $1", s.threadID)
	// Taken from Clio's address book, which has a client beside her whom no list holds.
	s.exec(t, "insert into watched_contacts (firm_id, kind, name, email, provider_contact_id) values ($1, 'vip', 'Dana Pike', $2, '7001')", s.FirmID, dana.Email)
	s.Clio.AddContact(core.Contact{Name: "Lee Pike", IsClient: true, Email: "lee@pike-law.example"})
}

// failJob adds a job of a firm that has used up its attempts, and returns its shown id.
func (s *site) failJob(t *testing.T, firmID string) string {
	t.Helper()
	ctx := queue.WithClient(context.Background(), s.queue)
	err := db.WithFirm(ctx, s.DB.App, firmID, func(tx pgx.Tx) error {
		_, err := queue.Insert(ctx, tx, review.Args{FirmID: firmID, ApprovalID: s.AdminID, ReviewID: "R-7"}, &river.InsertOpts{MaxAttempts: 5})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return "J-" + s.one(t, `update river.river_job set state = 'discarded', finalized_at = now(), attempt = 5,
		errors = array['{"at":"2026-12-23T14:00:00Z","attempt":4,"error":"first"}', '{"at":"2026-12-23T14:05:00Z","attempt":5,"error":"clio: HTTP status 503"}']::jsonb[]
		where id = (select max(id) from river.river_job) returning id::text`)
}

func TestEveryGetMatchesTheContract(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.failJob(t, s.FirmID)
	full := &Server{}
	for _, email := range []string{testkit.AdminEmail, otherAdmin} {
		for _, rt := range full.routes() {
			path, isGet := strings.CutPrefix(rt.pattern, "GET ")
			if !isGet {
				continue
			}
			id := s.change
			if rt.stub == "conversation.json" {
				id = s.matterID
			}
			if rt.stub == "matter.json" {
				id = s.matter
			}
			if rt.stub == "email-preview.json" {
				id = s.emailThread
			}
			path = strings.Replace(path, "{id}", id, 1)
			if rt.stub == "contacts.json" || rt.stub == "clio-contacts.json" {
				path += "?kind=vip" // a list must be named
			}
			status, body := s.call(t, email, "GET", path, nil)
			if email == otherAdmin && (rt.stub == "matters.json" || rt.stub == "matter.json" || rt.stub == "tasks.json" || rt.stub == "clio-contacts.json") {
				if status != 503 || !strings.Contains(body, `"clio_unavailable"`) { // read from Clio, which this firm has not connected
					t.Errorf("%s for a new firm: %d %s", path, status, body)
				}
				continue
			}
			if email == otherAdmin && (rt.stub == "daily-report.json" || rt.stub == "review-item.json" || rt.stub == "conversation.json" || rt.stub == "email-preview.json") {
				if status != 404 {
					t.Errorf("%s for a new firm: %d %s", path, status, body)
				}
				continue
			}
			if status != 200 {
				t.Errorf("%s as %s: %d %s", path, email, status, body)
				continue
			}
			if err := contract.SameShape([]byte(body), rt.stub); err != nil {
				t.Errorf("%s as %s: %v", path, email, err)
			}
			if email == testkit.AdminEmail && body == "[]\n" {
				t.Errorf("%s is empty for a firm with data", path)
			}
		}
	}
	// One item of every kind, against the list's file, which has every kind.
	for _, id := range []string{s.change, s.check, s.match, s.manual} {
		_, body := s.call(t, testkit.StaffEmail, "GET", "/v1/review-items/"+id, nil)
		if err := contract.SameShape([]byte("["+body+"]"), "review-items.json"); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}

	s.want(t, 404, `"no_report"`, otherAdmin, "GET", "/v1/daily-report", nil)
	s.want(t, 404, `"no_report"`, testkit.StaffEmail, "GET", "/v1/daily-report?date=2026-12-24", nil) // still running
	s.want(t, 200, `"2026-12-23"`, testkit.StaffEmail, "GET", "/v1/daily-report?date=2026-12-23", nil)
	s.want(t, 400, `"bad_request"`, testkit.StaffEmail, "GET", "/v1/daily-report?date=yesterday", nil)
	s.want(t, 200, `"startedAt":"2026-12-19T15:00:00Z","finishedAt":"2026-12-19T15:09:00Z","current":true}]`, testkit.AdminEmail, "GET", "/v1/settings", nil)
	s.want(t, 200, `"aiEvaluations":[]`, otherAdmin, "GET", "/v1/settings", nil)
	s.want(t, 200, `"firmName":"Other Law"`, otherAdmin, "GET", "/v1/me", nil)
	s.want(t, 200, `"resource":"Review `+s.change+`"`, testkit.AdminEmail, "GET", "/v1/audit-events", nil)
}

func TestAReviewItemShowsItsConversation(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	if list := s.want(t, 200, s.change, testkit.StaffEmail, "GET", "/v1/review-items", nil); strings.Contains(list, "Next week.") || strings.Contains(list, "internal-id") {
		t.Error("the list holds a message or an internal id")
	}
	read := func() (item itemAnswer) {
		t.Helper()
		body := s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/review-items/"+s.change, nil)
		if err := json.Unmarshal([]byte(body), &item); err != nil {
			t.Fatal(err)
		}
		return item
	}
	item := read()
	if len(item.Thread) != 2 { // without our draft
		t.Fatalf("thread: %+v", item.Thread)
	}
	first, second := item.Thread[0], item.Thread[1]
	if !first.FromFirm || first.To != "dana@pike-law.example" || first.Cc != "lee@pike-law.example" || first.Mailbox != testkit.MailboxAddress ||
		first.Body != "Please send the <b>survey</b>." ||
		second.FromFirm || second.From != dana.Email || len(item.Evidence) != 1 {
		t.Errorf("item: %+v", item)
	}

	// Someone writes the firm's address in From. It is not the firm's, and the person is told.
	s.Mailbox.AddMessage(s.threadID, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Re: Survey", Text: "Forged."})
	if item = read(); len(item.Thread) != 3 || item.Thread[2].FromFirm || len(item.Evidence) != 2 {
		t.Errorf("a forged message: %+v", item)
	}

	// No conversation is ever shown as empty because Gmail did not answer.
	path := "/v1/review-items/" + s.change
	s.Mailbox.FailNext(1, gmailfake.Failure{Status: 500})
	s.want(t, 503, "Try again in a moment", testkit.StaffEmail, "GET", path, nil)
	// "Too many requests" passes within seconds, so the page asks again before it gives up.
	pauses := gmailPauses
	gmailPauses = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { gmailPauses = pauses })
	s.Mailbox.FailNext(2, gmailfake.Failure{Method: "threads.get", Status: 429})
	if item = read(); len(item.Thread) != 3 {
		t.Errorf("after two refusals for too many requests: %+v", item.Thread)
	}
	s.Mailbox.FailNext(3, gmailfake.Failure{Method: "threads.get", Status: 429})
	s.want(t, 503, "Try again in a moment", testkit.StaffEmail, "GET", path, nil)
	s.Mailbox.SetRevoked(true)
	s.want(t, 503, "not connected", testkit.StaffEmail, "GET", path, nil)
	s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/review-items/"+s.manual, nil) // needs no Gmail
	s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/review-items", nil)
}

func TestAConversationDeletedInGmail(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.exec(t, "update review_items set provider_thread_id = 'ffff' where kind = 'clio_change'")
	s.want(t, 200, "no longer in the mailbox", testkit.StaffEmail, "GET", "/v1/review-items/"+s.change, nil)
}

func TestWhoMayCallWhat(t *testing.T) {
	s := newSite(t)
	forStaff := []string{"GET /v1/me", "GET /v1/mailboxes", "GET /v1/daily-report", "GET /v1/review-items", "GET /v1/review-items/{id}", "POST /v1/review-items/{id}/decision",
		"GET /v1/conversations", "GET /v1/conversations/{id}", "POST /v1/conversations/{id}/decision",
		"POST /v1/conversations/{id}/context", "POST /v1/conversations/{id}/new-thread", "POST /v1/sign-out", "POST /v1/me/accept-firm",
		"GET /v1/matters", "GET /v1/matters/{id}", "GET /v1/tasks",
		"PUT /v1/tasks/{id}/reminder", "DELETE /v1/tasks/{id}/reminder",
		"PUT /v1/me/password",
		"GET /v1/bank-files", "POST /v1/bank-files", "PUT /v1/bank-files/{id}",
		"GET /v1/email-alerts", "GET /v1/email-alerts/{id}/preview", "GET /v1/email-replies",
		"GET /v1/contacts", "GET /v1/clio-contacts", "POST /v1/contacts", "PUT /v1/contacts/{id}", "DELETE /v1/contacts/{id}"}
	for _, rt := range (&Server{}).routes() {
		if rt.public {
			continue // see TestSigningInThroughTheAPI
		}
		method, path, _ := strings.Cut(rt.pattern, " ")
		path = strings.NewReplacer("{id}", "R-1", "{version}", "v1").Replace(path)
		s.want(t, 401, `"not_signed_in"`, "", method, path, "{}")
		s.want(t, 401, `"not_signed_in"`, "nobody@firm.example", method, path, "{}")
		status, body := s.call(t, testkit.StaffEmail, method, path, "{}")
		if staff := slices.Contains(forStaff, rt.pattern); staff == rt.adminOnly || staff == (status == 403) {
			t.Errorf("%s as staff: %d %s", rt.pattern, status, body)
		}
	}
}

func TestOneFirmCannotReachAnotherFirmsRecords(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	failed := s.failJob(t, s.FirmID)
	s.exec(t, "update instruction_versions set version = 77 where firm_id = $1", s.FirmID)
	before := s.fingerprint(t)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/v1/review-items/" + s.change, ""},
		{"POST", "/v1/review-items/" + s.change + "/decision", `{"action":"approve"}`},
		{"POST", "/v1/review-items/" + s.manual + "/decision", `{"action":"nonsense"}`},
		{"POST", "/v1/connections/" + s.MailboxID + "/disconnect", ""},
		{"POST", "/v1/gmail-labels", `{"mailbox":"` + testkit.MailboxAddress + `","label":"Email Replies"}`},
		{"POST", "/v1/instructions/v77/activate", ""},
		{"PUT", "/v1/users/" + s.StaffID + "/role", `{"role":"administrator"}`},
		{"DELETE", "/v1/users/" + s.StaffID, ""},
		{"POST", "/v1/failed-jobs/" + failed + "/replay", ""},
		// Ids that are not ids at all.
		{"GET", "/v1/review-items/R-1%27", ""},
		{"GET", "/v1/review-items/%00", ""},
		{"POST", "/v1/connections/clio/disconnect", ""},
		{"PUT", "/v1/users/u-1/role", `{"role":"staff"}`},
		{"POST", "/v1/failed-jobs/J-99999999999999999999/replay", ""},
	} {
		s.want(t, 404, `"not_found"`, otherAdmin, c.method, c.path, c.body)
	}
	if after := s.fingerprint(t); after != before {
		t.Errorf("something changed:\n%s\n%s", before, after)
	}
	for _, path := range []string{"/v1/review-items", "/v1/failed-jobs", "/v1/audit-events"} {
		if _, body := s.call(t, otherAdmin, "GET", path, nil); body != "[]\n" {
			t.Errorf("%s: %s", path, body)
		}
	}
	for _, path := range []string{"/v1/users", "/v1/settings", "/v1/connections"} {
		if _, body := s.call(t, otherAdmin, "GET", path, nil); strings.Contains(body, "firm.example") || strings.Contains(body, "Example Law") {
			t.Errorf("%s: %s", path, body)
		}
	}
}

// fingerprint is the state of everything the actions change.
func (s *site) fingerprint(t *testing.T) string {
	t.Helper()
	return s.one(t, `select concat_ws(' ',
		(select md5(string_agg(x::text, '' order by x.id)) from review_items x), (select md5(string_agg(x::text, '' order by x.id)) from integrations x),
		(select md5(string_agg(x::text, '' order by x.id)) from instruction_versions x), (select md5(string_agg(x::text, '' order by x.id)) from users x),
		(select md5(string_agg(x::text, '' order by x.id)) from firms x), (select md5(string_agg(x::text, '' order by x.id)) from river.river_job x),
		(select count(*) from audit_events), (select count(*) from approvals), (select count(*) from gmail_labels))`)
}

// The whole way: a double click on Approve, the job, one task in Clio.
func TestApprovingThroughTheAPI(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	workers := river.NewWorkers()
	review.Register(workers, review.Deps{Pool: s.DB.App, Connectors: s.Connectors, Clock: s.Clock})
	s.StartWorkers(t, workers)

	path := "/v1/review-items/" + s.change + "/decision"
	var statuses [2]int
	var group sync.WaitGroup
	for i := range statuses {
		group.Go(func() {
			statuses[i], _ = s.call(t, testkit.StaffEmail, "POST", path, map[string]string{"action": "approve"})
		})
	}
	group.Wait()
	slices.Sort(statuses[:])
	if statuses != [2]int{204, 409} {
		t.Errorf("two clicks: %v", statuses)
	}
	s.want(t, 409, `"already_decided"`, testkit.AdminEmail, "POST", path, map[string]string{"action": "reject"})

	edit := "/v1/review-items/" + s.check + "/decision"
	s.want(t, 422, `"draft":`, testkit.StaffEmail, "POST", edit, map[string]string{"action": "approve", "draft": "Send it."})
	s.want(t, 422, `"action":`, testkit.StaffEmail, "POST", edit, map[string]string{"action": "reviewed"})
	s.want(t, 204, "", testkit.StaffEmail, "POST", edit, map[string]string{"action": "approve", "draft": "Dear Counsel,\n\nAny news?" + ending})
	s.WaitForJobs(t)
	if n := len(s.Clio.CreatedTasks()); n != 1 {
		t.Errorf("%d tasks created", n)
	}
	if drafts := s.Mailbox.Drafts(); len(drafts) != 1 || !strings.Contains(drafts[0].Body, "Any news?") {
		t.Errorf("drafts: %+v", drafts)
	}
	if list := s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/review-items", nil); strings.Contains(list, s.change) {
		t.Error("a decided item is still listed")
	}
	for _, secret := range []string{"Any news?", "survey", "Next week"} {
		if strings.Contains(s.log.b.String(), secret) {
			t.Errorf("the log holds %q", secret)
		}
	}
}

func TestRequestBodies(t *testing.T) {
	s := newSite(t)
	for name, c := range map[string]struct{ body, part string }{
		"not JSON":      {"action=approve", "bad_request"},
		"nothing":       {"", "bad_request"},
		"unknown field": {`{"text":"x","active":true}`, "bad_request"},
		"wrong type":    {`{"text":5}`, "bad_request"},
		"two values":    {`{"text":"x"}{"text":"y"}`, "bad_request"},
		"NUL":           {`{"text":"x\u0000"}`, "bad_request"},
		"too large":     {`{"text":"` + strings.Repeat("x", maxBodyBytes) + `"}`, "too_large"},
	} {
		t.Run(name, func(t *testing.T) {
			s.want(t, 400, c.part, testkit.AdminEmail, "POST", "/v1/instructions", c.body)
		})
	}
}

func aiBody(changes map[string]any) map[string]any {
	body := map[string]any{"provider": "local", "endpoint": "http://ollama:11434/v1", "model": "qwen", "apiKey": "",
		"timeoutSeconds": 120, "contextTokens": 16384, "concurrentJobs": 1}
	for k, v := range changes {
		body[k] = v
	}
	return body
}

func TestAISettingsRules(t *testing.T) {
	s := newSite(t)
	cloud := map[string]any{"provider": "openai", "endpoint": "", "apiKey": "sk-example"}
	with := func(more map[string]any) map[string]any {
		all := map[string]any{}
		for _, m := range []map[string]any{cloud, more} {
			for k, v := range m {
				all[k] = v
			}
		}
		return all
	}
	for name, c := range map[string]struct {
		changes map[string]any
		field   string // empty when it is accepted
		hosted  bool   // an installation that allows no private address
	}{
		"local":                       {nil, "", false},
		"local without address":       {map[string]any{"endpoint": " "}, "endpoint", false},
		"local, private, hosted":      {map[string]any{"endpoint": "https://10.0.0.5/v1"}, "endpoint", true},
		"local, localhost, hosted":    {map[string]any{"endpoint": "https://localhost/v1"}, "endpoint", true},
		"plain http, hosted":          {map[string]any{"endpoint": "http://models.example.com/v1"}, "endpoint", true},
		"public https, hosted":        {map[string]any{"endpoint": "https://models.example.com/v1"}, "", true},
		"not an address":              {map[string]any{"endpoint": "ollama"}, "endpoint", false},
		"address with a password":     {map[string]any{"endpoint": "http://a:b@ollama/v1"}, "endpoint", false},
		"cloud":                       {with(nil), "", true},
		"cloud over http":             {with(map[string]any{"endpoint": "http://models.example.com"}), "endpoint", false},
		"cloud without key":           {with(map[string]any{"apiKey": " "}), "apiKey", false},
		"bedrock without address":     {with(map[string]any{"provider": "bedrock"}), "endpoint", false},
		"key with a line break":       {with(map[string]any{"apiKey": "sk-\nexample"}), "apiKey", false},
		"unknown provider":            {map[string]any{"provider": "other"}, "provider", false},
		"no model":                    {map[string]any{"model": " "}, "model", false},
		"timeout too short":           {map[string]any{"timeoutSeconds": 4}, "timeoutSeconds", false},
		"timeout missing":             {map[string]any{"timeoutSeconds": nil}, "timeoutSeconds", false},
		"context too large":           {map[string]any{"contextTokens": 1_000_001}, "contextTokens", false},
		"a fraction of a job":         {map[string]any{"concurrentJobs": 1.5}, "concurrentJobs", false},
		"too many jobs":               {map[string]any{"concurrentJobs": 33}, "concurrentJobs", false},
		"a number beyond all numbers": {map[string]any{"concurrentJobs": 1e300}, "concurrentJobs", false},
	} {
		t.Run(name, func(t *testing.T) {
			s.exec(t, "update firms set ai_provider = 'local', ai_endpoint = 'http://ollama:11434/v1', ai_key_encrypted = null")
			s.options.AllowPrivateAddresses = !c.hosted
			if c.field == "" {
				s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/ai", aiBody(c.changes))
				return
			}
			status, body := s.call(t, testkit.AdminEmail, "PUT", "/v1/settings/ai", aiBody(c.changes))
			var answer errorBody
			if err := json.Unmarshal([]byte(body), &answer); err != nil {
				t.Fatal(err)
			}
			if status != 422 || answer.Error.Code != "invalid" || len(answer.Error.Fields) != 1 || answer.Error.Fields[c.field] == "" {
				t.Errorf("%d %s, want 422 on %s only", status, body, c.field)
			}
		})
	}
}

func TestTheSavedKeyRule(t *testing.T) {
	const saved, address = "sk-example-saved-key", "https://models.example.com/v1"
	for name, c := range map[string]struct {
		changes   map[string]any
		status    int
		key       string // what is stored afterwards
		evaluated bool   // whether the evaluation result still counts
	}{
		"same target":              {map[string]any{"timeoutSeconds": 60}, 204, saved, true},
		"slash and spaces":         {map[string]any{"endpoint": " " + address + "/ "}, 204, saved, true},
		"another model":            {map[string]any{"model": "other"}, 204, saved, false},
		"another key":              {map[string]any{"apiKey": "sk-example-new"}, 204, "sk-example-new", true},
		"another address":          {map[string]any{"endpoint": "https://evil.example.com/v1"}, 422, saved, true},
		"another address and key":  {map[string]any{"endpoint": "https://b.example.com", "apiKey": "sk-example-new"}, 204, "sk-example-new", false},
		"another provider":         {map[string]any{"provider": "bedrock"}, 422, saved, true},
		"local at the same place":  {map[string]any{"provider": "local"}, 204, "", false},
		"local at another address": {map[string]any{"provider": "local", "endpoint": "http://ollama:11434/v1"}, 204, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			first := map[string]any{"provider": "openai", "endpoint": address, "apiKey": saved}
			s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/ai", aiBody(first))
			s.evaluated(t, s.Firm(t).AI.Model, address)
			first["apiKey"] = ""
			for k, v := range c.changes {
				first[k] = v
			}
			s.want(t, c.status, "", testkit.AdminEmail, "PUT", "/v1/settings/ai", aiBody(first))

			var sealed []byte
			if err := s.DB.Owner.QueryRow(context.Background(), "select ai_key_encrypted from firms where id = $1", s.FirmID).Scan(&sealed); err != nil {
				t.Fatal(err)
			}
			key := ""
			if sealed != nil {
				plain, err := s.Box.Open(sealed, "firm:"+s.FirmID+":ai_key")
				if err != nil {
					t.Fatal(err)
				}
				key = string(plain)
			}
			if key != c.key {
				t.Errorf("stored key %q, want %q", key, c.key)
			}
			s.want(t, 200, fmt.Sprintf(`"current":%t}]`, c.evaluated), testkit.AdminEmail, "GET", "/v1/settings", nil)

			// No key shows anywhere.
			_, settings := s.call(t, testkit.AdminEmail, "GET", "/v1/settings", nil)
			_, events := s.call(t, testkit.AdminEmail, "GET", "/v1/audit-events", nil)
			records := s.one(t, "select string_agg(e::text, ' ') from audit_events e")
			if strings.Contains(settings+events+records+s.log.b.String(), "sk-example") {
				t.Error("a key is in an answer, an audit record or the log")
			}
			if !strings.Contains(settings, fmt.Sprintf(`"apiKey":"","hasSavedKey":%t`, c.key != "")) {
				t.Errorf("settings: %s", settings)
			}
		})
	}
}

func TestOtherSettingsRules(t *testing.T) {
	s := newSite(t)
	hours := func(k string, v any) map[string]any {
		body := map[string]any{"timezone": "America/Chicago", "opensAt": "08:30", "closesAt": "17:00", "days": []string{"fri", "mon", "mon"}}
		body[k] = v
		return body
	}
	format := func(k string, v any) map[string]any {
		body := map[string]any{"signOffLine": " New Line ", "footer": "One.\r\nTwo.", "followUpTaskRule": "chase", "reminderDays": 5}
		body[k] = v
		return body
	}
	for _, c := range []struct {
		path  string
		body  map[string]any
		field string
	}{
		{"business-hours", hours("timezone", "Europe/Paris"), "timezone"},
		{"business-hours", hours("timezone", ""), "timezone"},
		{"business-hours", hours("opensAt", "8:30"), "opensAt"},
		{"business-hours", hours("opensAt", "24:00"), "opensAt"},
		{"business-hours", hours("closesAt", "08:30"), "closesAt"},
		{"business-hours", hours("days", []string{}), "days"},
		{"business-hours", hours("days", []string{"mon", "funday"}), "days"},
		{"email-format", format("signOffLine", " "), "signOffLine"},
		{"email-format", format("signOffLine", strings.Repeat("x", 101)), "signOffLine"},
		{"email-format", format("footer", strings.Repeat("x", 2001)), "footer"},
		{"email-format", format("followUpTaskRule", ""), "followUpTaskRule"},
		// After how many reminder days a call task replaces the next reminder: 1 to 10.
		{"email-format", format("reminderDays", 0), "reminderDays"},
		{"email-format", format("reminderDays", 11), "reminderDays"},
		{"email-format", format("reminderDays", -1), "reminderDays"},
		{"email-format", map[string]any{"signOffLine": "New Line", "footer": "", "followUpTaskRule": "chase"}, "reminderDays"},
	} {
		s.want(t, 422, `"fields":{"`+c.field+`"`, testkit.AdminEmail, "PUT", "/v1/settings/"+c.path, c.body)
	}
	if firm := s.Firm(t); firm.Timezone != "America/New_York" || firm.SignOffLine != "Example Law Closing" || firm.ReminderDays != 3 {
		t.Errorf("a refused form was saved: %+v", firm)
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/business-hours", hours("opensAt", "08:30"))
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/email-format", format("followUpTaskRule", "chase"))
	firm := s.Firm(t)
	if firm.Timezone != "America/Chicago" || firm.OpensAt != "08:30" || firm.ClosesAt != "17:00" || !slices.Equal(firm.WorkingDays, []string{"mon", "fri"}) ||
		firm.SignOffLine != "New Line" || firm.Footer != "One.\nTwo." || firm.FollowUpTaskRule != "chase" || firm.ReminderDays != 5 {
		t.Errorf("saved: %+v", firm)
	}
	if n := s.one(t, "select count(*)::text from audit_events where event_type like 'settings.%'"); n != "2" {
		t.Errorf("%s audit records, want 2", n)
	}
}

func TestInstructionVersions(t *testing.T) {
	s := newSite(t)
	active := func() string {
		return s.one(t, "select string_agg('v' || version, ' ') from instruction_versions where active and firm_id = $1", s.FirmID)
	}
	s.want(t, 422, `"text":`, testkit.AdminEmail, "POST", "/v1/instructions", map[string]string{"text": " "})
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/instructions", map[string]string{"text": "Be brief."})
		})
	}
	group.Wait()
	if n := s.one(t, "select max(version)::text from instruction_versions"); n != "5" || active() != "v1" {
		t.Errorf("latest v%s, active %s", n, active())
	}
	for _, version := range []string{"v5", "v3", "v3"} {
		s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/instructions/"+version+"/activate", nil)
		if active() != version {
			t.Errorf("active: %s, want %s", active(), version)
		}
	}
	s.want(t, 404, "", testkit.AdminEmail, "POST", "/v1/instructions/v6/activate", nil)
	if n := s.one(t, "select count(*)::text from audit_events where event_type = 'instructions.version_activated'"); active() != "v3" || n != "2" {
		t.Errorf("active %s, %s audit records", active(), n)
	}
	// The first version of a firm that has none.
	s.want(t, 204, "", otherAdmin, "POST", "/v1/instructions", map[string]string{"text": "Be kind."})
	s.want(t, 204, "", otherAdmin, "POST", "/v1/instructions/v1/activate", nil)
}

func TestTheLastAdministratorStays(t *testing.T) {
	s := newSite(t)
	role := func(id, role string) (string, map[string]string) {
		return "/v1/users/" + id + "/role", map[string]string{"role": role}
	}
	path, body := role(s.AdminID, "staff")
	s.want(t, 409, `"last_administrator"`, testkit.AdminEmail, "PUT", path, body)
	bad, badBody := role(s.StaffID, "owner")
	s.want(t, 422, `"role":`, testkit.AdminEmail, "PUT", bad, badBody)
	up, upBody := role(s.StaffID, "administrator")
	s.want(t, 204, "", testkit.AdminEmail, "PUT", up, upBody)

	// Two administrators demote each other at the same moment. One of them stays.
	down, downBody := role(s.StaffID, "staff")
	var group sync.WaitGroup
	group.Go(func() { s.call(t, testkit.StaffEmail, "PUT", path, body) })
	group.Go(func() { s.call(t, testkit.AdminEmail, "PUT", down, downBody) })
	group.Wait()
	if n := s.one(t, "select count(*)::text from users where role = 'administrator' and firm_id = $1", s.FirmID); n != "1" {
		t.Errorf("%s administrators left", n)
	}
	if n := s.one(t, "select count(*)::text from audit_events where event_type = 'user.role_changed'"); n != "2" {
		t.Errorf("%s audit records, want 2", n)
	}
}

func TestDisconnecting(t *testing.T) {
	s := newSite(t)
	s.exec(t, "update integrations set credentials_encrypted = 'secret' where id = $1", s.MailboxID)
	path := "/v1/connections/" + s.MailboxID + "/disconnect"
	s.want(t, 204, "", testkit.AdminEmail, "POST", path, nil)
	s.want(t, 409, `"not_connected"`, testkit.AdminEmail, "POST", path, nil)
	if got := s.one(t, "select status || ' ' || (credentials_encrypted is null) from integrations where id = $1", s.MailboxID); got != "not_connected true" {
		t.Errorf("integration: %s", got)
	}
	s.want(t, 200, `"account":null,"status":"not_connected","note":null,"permissions":[]`, testkit.AdminEmail, "GET", "/v1/connections", nil)
	s.want(t, 200, `"integration.disconnected"`, testkit.AdminEmail, "GET", "/v1/audit-events", nil)
}

func TestCreatingALabel(t *testing.T) {
	s := newSite(t)
	body := map[string]string{"mailbox": "Closings@firm.example", "label": "Email Replies"}
	create := func(status int, part string) {
		t.Helper()
		s.want(t, status, part, testkit.AdminEmail, "POST", "/v1/gmail-labels", body)
	}
	s.want(t, 200, `{"label":"Email Replies","found":false`, testkit.AdminEmail, "GET", "/v1/connections", nil)
	s.Mailbox.FailNext(1, gmailfake.Failure{Method: "labels.create", Status: 500})
	create(503, `"gmail_unavailable"`)
	create(204, "")
	create(204, "") // it exists already: found, not made again
	s.want(t, 200, `{"label":"Email Replies","found":true`, testkit.AdminEmail, "GET", "/v1/connections", nil)

	// Someone deletes it in Gmail. It can be made again.
	s.Mailbox.DeleteLabel("Email Replies")
	create(204, "")
	if labels := s.Mailbox.Labels(); !slices.Equal(labels, []string{"Email Replies"}) {
		t.Errorf("labels: %v", labels)
	}
	if n := s.one(t, "select count(*)::text from audit_events where event_type = 'gmail.create_label'"); n != "2" {
		t.Errorf("%s audit records, want 2", n)
	}
	s.want(t, 422, `"label":`, testkit.AdminEmail, "POST", "/v1/gmail-labels", map[string]string{"mailbox": testkit.MailboxAddress, "label": "Inbox"})
	s.want(t, 404, "", testkit.AdminEmail, "POST", "/v1/gmail-labels", map[string]string{"mailbox": "x@firm.example", "label": "Email Replies"})
	s.Mailbox.SetRevoked(true)
	create(503, "not connected")
}

func TestFailedJobsBelongToOneFirm(t *testing.T) {
	s := newSite(t)
	ours, theirs := s.failJob(t, s.FirmID), s.failJob(t, s.otherID)
	for email, ids := range map[string][2]string{testkit.AdminEmail: {ours, theirs}, otherAdmin: {theirs, ours}} {
		own, foreign := ids[0], ids[1]
		list := s.want(t, 200, own, email, "GET", "/v1/failed-jobs", nil)
		if strings.Contains(list, foreign) || !strings.Contains(list, `"kind":"Carry out approval","target":"Review R-7","attempts":5,"maxAttempts":5,"lastError":"clio: HTTP status 503"`) {
			t.Errorf("as %s: %s", email, list)
		}
		s.want(t, 404, "", email, "POST", "/v1/failed-jobs/"+foreign+"/replay", nil)
	}
	state := func(id string) string {
		return s.one(t, "select state::text from river.river_job where 'J-' || id = $1", id)
	}
	s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/failed-jobs/"+ours+"/replay", nil)
	s.want(t, 409, `"not_failed"`, testkit.AdminEmail, "POST", "/v1/failed-jobs/"+ours+"/replay", nil)
	if state(ours) != "available" || state(theirs) != "discarded" {
		t.Errorf("ours %s, theirs %s", state(ours), state(theirs))
	}
	s.want(t, 200, "[]", testkit.AdminEmail, "GET", "/v1/failed-jobs", nil)
	s.want(t, 200, `"resource":"Job `+ours+`"`, testkit.AdminEmail, "GET", "/v1/audit-events", nil)

	// A job cancelled because it needs a person's fix is listed and replayed like one that gave up.
	cancelled := s.failJob(t, s.FirmID)
	s.one(t, "update river.river_job set state = 'cancelled' where 'J-' || id = $1 returning id::text", cancelled)
	s.want(t, 200, cancelled, testkit.AdminEmail, "GET", "/v1/failed-jobs", nil)
	s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/failed-jobs/"+cancelled+"/replay", nil)
	if state(cancelled) != "available" {
		t.Errorf("a cancelled job after replay: %s", state(cancelled))
	}
}
