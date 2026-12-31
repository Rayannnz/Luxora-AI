package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/alerts"
	"luxora/backend/internal/app"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/auth/authfake"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/queue"
)

// What the first test with real accounts met on 23 and 24 December 2026 (TASKS.md sections 3 and
// 6): an AI whose answer is refused, an AI that is not there, a program that was off for a night,
// and access that Google and Clio ended.

// program runs a worker with the jobs that start by themselves, as `luxora worker` does. start
// leaves those out. webhook is where alerts are posted; empty means nowhere.
func (s *system) program(webhook string) (stop func()) {
	s.t.Helper()
	workers := river.NewWorkers()
	periodic, err := app.Workers(workers, app.Deps{Pool: s.world.DB.App, Connectors: s.conns, Clock: s.world.Clock, Log: quiet, Box: s.world.Box, AlertWebhookURL: webhook})
	if err != nil {
		s.t.Fatal(err)
	}
	client, err := queue.New(s.world.DB.App, queue.Options{Workers: workers, PeriodicJobs: periodic, Logger: quiet, PollInterval: 20 * time.Millisecond})
	if err == nil {
		err = client.Start(s.jobs)
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return sync.OnceFunc(func() {
		if err := client.Stop(s.jobs); err != nil {
			s.t.Errorf("the worker did not stop: %v", err)
		}
	})
}

// lookForTrouble is one turn of the alerts, which the program takes every five minutes.
func (s *system) lookForTrouble() {
	s.t.Helper()
	tx, err := s.world.DB.App.Begin(s.jobs)
	if err != nil {
		s.t.Fatal(err)
	}
	defer tx.Rollback(s.jobs) //nolint:errcheck
	if _, err := queue.Insert(s.jobs, tx, alerts.CheckArgs{}, nil); err != nil {
		s.t.Fatal(err)
	}
	if err := tx.Commit(s.jobs); err != nil {
		s.t.Fatal(err)
	}
	s.settle()
}

// alerts lists the alerts in the firm's audit log, oldest first.
func (o *office) alerts() (list []auditEvent) {
	o.t.Helper()
	for _, e := range o.story() {
		if strings.HasPrefix(e.Event, "alert.") {
			list = append(list, e)
		}
	}
	return list
}

// firstMessage is Gmail's id of the message that opens a conversation.
func (o *office) firstMessage(thread string) string {
	o.t.Helper()
	mailbox, err := o.conns.Gmail(o.jobs, o.id, o.mailboxID)
	if err != nil {
		o.t.Fatal(err)
	}
	t, err := mailbox.Thread(o.jobs, thread)
	if err != nil {
		o.t.Fatal(err)
	}
	return t.Messages[0].ID
}

// A real model wrote the greeting itself, which the check refuses. A person gets the follow-up,
// and the report says which rule was broken. It comes back when staff change its task in Clio.
func TestARefusedAnswerIsExplainedAndAChangeInClioBringsTheFollowUpBack(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	greeting, _ := json.Marshal(map[string]any{"reply_status": "no_reply", "staff_must_act": false, "reply_summary": "", "reason": "No reply.",
		"text": "Dear Counsel, please send the contract.", "evidence": []string{o.firstMessage(f.thread)},
		"missing_or_conflicting": []string{}, "confidence": 0.9, "requires_human_review": false})
	refused := aifake.Answer{Content: string(greeting)}
	o.says(refused, refused)
	s.begin(wednesday + " 09:00")

	r := o.report()
	if len(o.drafts()) != 0 || len(r.Reminders) != 0 || len(r.Errors) != 1 || r.Errors[0].Source != "AI" ||
		len(r.Exceptions) != 1 || !strings.Contains(r.Exceptions[0].Detail, "text has a greeting") {
		t.Fatalf("after two refused answers: %+v", r)
	}
	item := o.onlyItem("manual")
	if item.ID != r.Exceptions[0].ReviewID || !strings.Contains(item.Reason, "text has a greeting") {
		t.Errorf("the item for a person: %+v", item)
	}

	// Staff mark it. The same problem is not raised again that day, and the AI is not asked again.
	o.decide(item.ID, map[string]string{"action": "reviewed"})
	s.pass(15 * time.Minute)
	if n := len(o.items()); n != 0 || len(o.ai.Requests()) != 2 {
		t.Errorf("a quarter of an hour on: %d items, %d questions to the AI", n, len(o.ai.Requests()))
	}

	o.task(f.task, f.matter, f.name, core.MustDate("2026-12-22"))
	s.pass(15 * time.Minute)
	o.draftIn(f.thread, taskLabel)
	if r := o.report(); len(r.Reminders) != 1 || len(r.Errors)+len(r.Exceptions) != 0 {
		t.Errorf("after the due date was changed in Clio: %+v", r)
	}
}

// The AI cannot be reached. The monitor reports it and tries again by itself. The answer to an
// email gives up, an administrator is told once, and replays it when the AI is back.
func TestTheAIIsUnreachableAndComesBack(t *testing.T) {
	s, o := newSystem(t)
	var mu sync.Mutex
	var posts []string
	webhook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		posts = append(posts, string(body))
	}))
	t.Cleanup(webhook.Close)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	o.openMatter("2026-0102", marcus)
	o.aiDoor.set(func(w http.ResponseWriter, _ *http.Request, _ http.Handler) {
		http.Error(w, "out of service", http.StatusServiceUnavailable)
	})
	s.at(wednesday + " 09:00")
	s.stop = s.program(webhook.URL)
	s.pass(0)
	s.pass(time.Minute)
	email := o.mailbox.AddThread()
	o.receives(email, marcus, "PRIVATE-WORDS: when do we close?")
	s.pass(time.Minute)

	if r := o.report(); len(r.Errors) != 1 || r.Errors[0].Source != "AI" || r.Counts.FollowUpsNotProcessed != 1 || r.Checking != 0 || len(r.Reminders) != 0 {
		t.Errorf("the report without the AI: %+v", r)
	}
	jobs := o.failedJobs()
	if len(jobs) != 1 || jobs[0].Kind != "Email reply" || len(o.drafts()) != 0 {
		t.Fatalf("failed jobs %+v, with %d drafts", jobs, len(o.drafts()))
	}
	byHand := func() (n int) {
		for _, i := range o.items() {
			if strings.Contains(i.Title, "incoming email could not be handled") {
				n++
			}
		}
		return n
	}
	if byHand() != 1 {
		t.Errorf("nobody is asked to answer the email: %+v", o.items())
	}

	s.lookForTrouble()
	s.lookForTrouble()
	if told := o.alerts(); len(told) != 1 || told[0].Event != alerts.JobsFailing || !strings.Contains(told[0].Details, "email_reply") {
		t.Errorf("alerts: %+v", told)
	}
	mu.Lock()
	if len(posts) != 1 || !strings.Contains(posts[0], "Failed jobs page") || strings.Contains(posts[0], "PRIVATE-WORDS") || strings.Contains(posts[0], marcus.Email) {
		t.Errorf("posted to the webhook: %q", posts)
	}
	mu.Unlock()

	o.aiDoor.set(nil)
	s.want(204, "", o.admin, "POST", "/v1/failed-jobs/"+jobs[0].ID+"/replay", nil)
	s.pass(15 * time.Minute)
	o.draftIn(email, mailLabel)
	o.draftIn(f.thread, taskLabel)
	if r := o.report(); len(r.Reminders) != 1 || len(r.Errors)+len(r.Exceptions) != 0 || r.Counts.FollowUpsNotProcessed != 0 {
		t.Errorf("the report once the AI is back: %+v", r)
	}
	if byHand() != 0 || len(o.failedJobs()) != 0 {
		t.Errorf("after the replay: items %+v, failed jobs %+v", o.items(), o.failedJobs())
	}
}

// The PC is switched off in the evening and on again after the firm has opened. Nobody does
// anything: the program's own clockwork finds the mail of the night, although Gmail no longer
// knows the saved position, and carries out what was approved.
func TestSwitchedOffOvernight(t *testing.T) {
	s, o := newSystem(t)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	o.followUp("2026-12-22", "2026-0102", tomas, "survey", 7, 6, 5, 1)
	o.openMatter("2026-0103", marcus)
	s.begin("2026-12-22 18:00")
	s.at("2026-12-22 19:30")
	o.decide(o.onlyItem("clio_change").ID, map[string]string{"action": "approve"})
	s.insertTick()
	s.rest()
	s.stop()

	s.at("2026-12-22 23:00")
	reply := o.receives(f.thread, dana, "The signed contract is attached.")
	email := o.mailbox.AddThread()
	o.receives(email, marcus, "When do we close?")
	o.mailbox.ExpireHistory()

	// The queue keeps real time. By the morning no stopped program is still in charge of its clockwork.
	s.exec("delete from river.river_leader")

	s.at(wednesday + " 09:20")
	s.stop = s.program("") // and no tick from the test
	s.eventually("the report of the new day", func() bool {
		status, _ := s.call(o.staff, "GET", "/v1/daily-report?date="+wednesday, nil)
		return status == 200
	})
	s.pass(3 * time.Minute) // a look that the reply asks for keeps two minutes from the first

	if r := o.report(); len(r.Responses) != 1 || len(r.Reminders)+len(r.Errors) != 0 {
		t.Errorf("the report: %+v", r)
	}
	if d := o.draftIn(f.thread, mailLabel); !strings.Contains(d.InReplyTo, reply) {
		t.Errorf("the draft answers %s, want the reply of the night", d.InReplyTo)
	}
	o.draftIn(email, mailLabel)
	if n, tasks := len(o.drafts()), len(o.clio.CreatedTasks()); n != 2 || tasks != 1 {
		t.Errorf("%d drafts and %d tasks in Clio, want 2 and the approved one", n, tasks)
	}
	s.lookForTrouble()
	if told := o.alerts(); len(told) != 0 || len(o.failedJobs()) != 0 {
		t.Errorf("a night switched off raises an alarm: %+v, failed jobs %+v", told, o.failedJobs())
	}
}

// pages are Google's and Clio's own pages, once sign-in is switched on.
type pages struct {
	s         *system
	providers *authfake.Server
}

// withSignIn switches sign-in on for the installation. The connections stay as they are.
func (s *system) withSignIn(o *office) *pages {
	s.t.Helper()
	p := &pages{s, authfake.New(s.world.Clock)}
	p.providers.Gmail, p.providers.Clio = o.gmailDoor, o.clioDoor
	server := httptest.NewServer(p.providers)
	s.t.Cleanup(server.Close)
	s.auth = auth.New(auth.Settings{WebURL: "https://app.example", Google: p.providers.App(), Clio: p.providers.App(),
		Endpoints: p.providers.Endpoints(server.URL)}, s.world.DB.App, s.world.Box, s.world.Clock, quiet)
	s.tokens = map[string]string{}
	return p
}

// agree plays the person at the page of Google or Clio, and returns what the browser comes back with.
func (p *pages) agree(started []byte) map[string]string {
	p.s.t.Helper()
	var begun struct{ URL, Flow string }
	if err := json.Unmarshal(started, &begun); err != nil {
		p.s.t.Fatal(err)
	}
	code, state, err := p.providers.Consent(begun.URL)
	if err != nil {
		p.s.t.Fatal(err)
	}
	return map[string]string{"code": code, "state": state, "flow": begun.Flow}
}

// googleSays starts a sign-in as this person and returns what the browser brings back.
func (p *pages) googleSays(email string) map[string]string {
	p.s.t.Helper()
	p.providers.SetPerson(authfake.Account{Subject: "google-" + email, Email: email})
	return p.agree(p.s.want(200, "", "", "POST", "/v1/sign-in/start", map[string]string{"to": "/dashboard"}))
}

// signIn signs a person in, and accepts the firm for them when that is asked.
func (p *pages) signIn(email string) {
	s := p.s
	s.t.Helper()
	var session struct{ Token string }
	if err := json.Unmarshal(s.want(200, "", "", "POST", "/v1/sign-in/finish", p.googleSays(email)), &session); err != nil || session.Token == "" {
		s.t.Fatalf("%s got no session: %v", email, err)
	}
	s.tokens[email] = session.Token
	var me struct{ MustConfirmFirm bool }
	if s.read(email, "/v1/me", &me); me.MustConfirmFirm {
		s.want(204, "", email, "POST", "/v1/me/accept-firm", nil)
	}
}

// Google ends the access of an app in its testing state after seven days, and Clio's ends too. An
// administrator is told of each once, connects both again, and no mail of the time between is lost.
func TestAccessEndsAndIsGivenAgain(t *testing.T) {
	s, o := newSystem(t)
	p := s.withSignIn(o)
	conns := s.auth.Connectors() // the saved access, as in production
	conns.AI = s.conns.AI
	s.conns = connect.FormerStaff(s.world.DB.App, conns)
	s.at(wednesday + " 08:30")
	p.signIn(o.admin)
	p.signIn(o.staff)
	connectAll := func() {
		t.Helper()
		for _, c := range o.connections() {
			s.want(204, "", o.admin, "POST", "/v1/connections/finish",
				p.agree(s.want(200, "", o.admin, "POST", "/v1/connections/"+c.ID+"/authorize", nil)))
		}
	}
	connectAll()
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	o.openMatter("2026-0102", marcus)
	s.begin(wednesday + " 09:00")
	o.draftIn(f.thread, taskLabel)

	p.providers.RevokeAll()
	s.at(wednesday + " 10:00")
	email := o.mailbox.AddThread()
	o.receives(email, marcus, "When do we close?")
	s.pass(0)
	s.pass(time.Minute) // our copy of Clio stands aside in the minute in which the monitor looks
	for _, c := range o.connections() {
		if c.Status != "needs_reconnecting" || c.Note == nil {
			t.Errorf("%s is shown as %s, note %v", c.Provider, c.Status, c.Note)
		}
	}
	if r := o.report(); len(r.Errors) == 0 || !strings.Contains(r.Errors[0].Message, "connect it again") || len(r.Reminders) != 1 {
		t.Errorf("the report without access: %+v", r)
	}
	s.lookForTrouble()
	s.lookForTrouble()
	if told := o.alerts(); len(told) != 2 || told[0].Event != alerts.NeedsReconnecting || told[1].Event != alerts.NeedsReconnecting || told[0].Details == told[1].Details {
		t.Errorf("alerts, want one for Gmail and one for Clio: %+v", told)
	}

	connectAll()
	s.pass(time.Minute)
	s.pass(15 * time.Minute)
	for _, c := range o.connections() {
		if c.Status != "connected" || c.Note != nil && strings.Contains(*c.Note, "Reconnect") {
			t.Errorf("connected again, %s is shown as %s, note %v", c.Provider, c.Status, c.Note)
		}
	}
	o.draftIn(email, mailLabel)
	o.draftIn(f.thread, taskLabel)
	if r := o.report(); len(r.Errors) != 0 || len(r.Reminders) != 1 || len(o.drafts()) != 2 {
		t.Errorf("connected again: %d drafts, report %+v", len(o.drafts()), r)
	}
	s.lookForTrouble()
	if n := len(o.alerts()); n != 2 {
		t.Errorf("%d alerts after both were connected again, want the 2 from before", n)
	}
}
