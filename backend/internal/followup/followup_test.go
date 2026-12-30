package followup_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/contract"
	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/followup"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/testkit"
)

var (
	// Wednesday 10:00 AM in New York.
	now    = time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	today  = core.MustDate("2026-12-23")
	office = core.Address{Name: "Example Law", Email: testkit.MailboxAddress}
	dana   = core.Address{Name: "Dana Pike", Email: "dana@pike-law.example"}
	para   = core.Address{Name: "Robin Vale", Email: "robin@pike-law.example"}
)

const secretNote = "Internal: client owes $4,200, ask Jordan before calling"

// scene is a world with the follow-up monitor's workers.
type scene struct {
	*testkit.World
	t    *testing.T
	ctx  context.Context
	deps followup.Deps
}

func newScene(t *testing.T, at time.Time, change ...func(*testkit.World)) *scene {
	t.Parallel()
	w := testkit.New(t, at)
	for _, c := range change {
		c(w)
	}
	w.Mailbox.AddLabel(string(core.LabelTaskDraft))
	deps := followup.Deps{Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	workers := river.NewWorkers()
	followup.Register(workers, deps)
	return &scene{World: w, t: t, ctx: w.StartWorkers(t, workers), deps: deps}
}

// start is what the scheduler does on every tick while the firm is open.
func (s *scene) start(date core.Date) {
	s.t.Helper()
	s.InFirm(s.t, func(tx pgx.Tx) error { return s.deps.Check(s.ctx, tx, s.FirmID, date) })
}

// run has the monitor look at the day, lets every retry and every wait pass, and returns the
// report.
func (s *scene) run(date core.Date) core.DailyReport {
	s.t.Helper()
	s.start(date)
	s.settle(date)
	return s.report(date)
}

// later is the next look of the same day, a quarter of an hour on.
func (s *scene) later(date core.Date) core.DailyReport {
	s.t.Helper()
	s.Clock.Advance(15 * time.Minute)
	return s.run(date)
}

// arrives records an incoming message a few minutes on, as the mailbox check does, tells the
// monitor, and returns the report once the monitor has dealt with it.
func (s *scene) arrives(thread, messageID string) core.DailyReport {
	s.t.Helper()
	s.Clock.Advance(3 * time.Minute)
	s.record(thread, messageID)
	date := core.On(s.Clock.Now(), newYork)
	s.settle(date)
	return s.report(date)
}

// record is what the mailbox check does with an incoming message: it saves it and tells the
// monitor.
func (s *scene) record(thread, messageID string) {
	s.t.Helper()
	s.recordIn(s.MailboxID, thread, messageID)
}

// recordIn is record for a message that arrived in the mailbox with this id of ours.
func (s *scene) recordIn(mailboxID, thread, messageID string) {
	s.t.Helper()
	s.InFirm(s.t, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(s.ctx, `
			insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, received_at)
			values (current_firm(), $1, $2, $3, now()) returning id::text`, mailboxID, messageID, thread).Scan(&id); err != nil {
			return err
		}
		return s.deps.OnNewMessage(s.ctx, tx, s.FirmID, id)
	})
}

// taskID is Clio's id of the one task of the scene.
func (s *scene) taskID() (id string) {
	s.t.Helper()
	if err := s.DB.Owner.QueryRow(context.Background(), "select provider_task_id from clio_tasks").Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	return id
}

// edits changes the task in Clio as staff do when they note something on it.
func (s *scene) edits(matterID, note string) {
	s.t.Helper()
	due := today
	s.Clio.AddTask(core.Task{ProviderID: s.taskID(), MatterProviderID: matterID, Name: "Follow up with seller attorney re: signed contract",
		Description: note, DueDate: &due, AssigneeID: "5", AssigneeName: "Jordan Lee"})
}

func (s *scene) mailbox() gmail.Client {
	s.t.Helper()
	client, err := s.Connectors.Gmail(s.ctx, s.FirmID, s.MailboxID)
	if err != nil {
		s.t.Fatal(err)
	}
	return client
}

func (s *scene) status(date core.Date) (status string) {
	s.t.Helper()
	if err := s.DB.Owner.QueryRow(context.Background(), "select status from daily_runs where run_date = $1", date).Scan(&status); err != nil {
		s.t.Fatal(err)
	}
	return status
}

func (s *scene) settle(date core.Date) {
	s.t.Helper()
	for range 30 {
		s.WaitForJobs(s.t)
		if s.status(date) == "completed" {
			return
		}
		s.RunWaitingJobsNow(s.t)
	}
	s.logJobErrors()
	s.t.Fatal("the monitor did not finish its look")
}

func (s *scene) logJobErrors() {
	rows, err := s.DB.Owner.Query(context.Background(), "select distinct kind || ': ' || (e ->> 'error') from river.river_job, unnest(errors) e")
	if err != nil {
		s.t.Fatal(err)
	}
	lines, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	s.t.Log(strings.Join(lines, "\n"))
}

func (s *scene) report(date core.Date) core.DailyReport {
	s.t.Helper()
	var body []byte
	if err := s.DB.Owner.QueryRow(context.Background(), "select report from daily_runs where run_date = $1", date).Scan(&body); err != nil {
		s.t.Fatal(err)
	}
	if err := contract.SameShape(body, "daily-report.json"); err != nil {
		s.t.Error(err)
	}
	if strings.Contains(strings.ToLower(string(body)), "no reminders needed") {
		s.t.Error("the report says no reminders were needed")
	}
	if strings.Contains(string(body), "inside the program") {
		s.logJobErrors()
		s.t.Error("a job failed inside")
	}
	var r core.DailyReport
	if err := json.Unmarshal(body, &r); err != nil {
		s.t.Fatal(err)
	}
	return r
}

func (s *scene) count(query string, args ...any) (n int) {
	s.t.Helper()
	if err := s.DB.Owner.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func (s *scene) exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.DB.Owner.Exec(context.Background(), query, args...); err != nil {
		s.t.Fatal(err)
	}
}

// matter adds an open matter with Dana as the seller's attorney.
func (s *scene) matter(number string, fields ...string) string {
	m := core.Matter{DisplayNumber: number, Description: "Harlow purchase", CustomFields: []core.CustomField{
		{Name: "LAW FIRM TELEPHONE", Value: "(555) 010-0142"}, {Name: "DEAD", Value: "No"}}}
	for i := 0; i < len(fields); i += 2 {
		m.CustomFields = slices.DeleteFunc(m.CustomFields, func(f core.CustomField) bool { return f.Name == fields[i] })
		m.CustomFields = append(m.CustomFields, core.CustomField{Name: fields[i], Value: fields[i+1]})
	}
	id := s.Clio.AddMatter(m)
	s.Clio.AddRelatedContact(id, core.Contact{ProviderID: "77", Name: "Dana Pike", Role: "Seller Attorney", Email: dana.Email})
	return id
}

func (s *scene) task(matterID, name string) string {
	due := today
	return s.Clio.AddTask(core.Task{MatterProviderID: matterID, Name: name, Description: secretNote, DueDate: &due,
		AssigneeID: "5", AssigneeName: "Jordan Lee"})
}

// sent adds a message the firm sent, at 10 AM in New York on the date.
func (s *scene) sent(thread, date, text string, to ...core.Address) string {
	if to == nil {
		to = []core.Address{dana}
	}
	return s.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: to, Cc: []core.Address{para},
		Subject: "2026-0412 closing", Text: text, Labels: []string{"SENT"}, SentAt: at(date)})
}

func (s *scene) received(thread, date, text string, from core.Address, verified bool) string {
	m := gmailfake.Message{From: from, To: []core.Address{office}, Subject: "Re: 2026-0412 closing", Text: text, SentAt: at(date).Add(time.Hour)}
	if verified {
		m.Headers = testkit.Verified(from)
	}
	return s.Mailbox.AddMessage(thread, m)
}

func at(date string) time.Time { return core.MustDate(date).At(10, 0, time.UTC).Add(5 * time.Hour) }

var newYork = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return loc
}()

// asked builds the usual case: one matter, one task, and a request sent on each of the dates.
func (s *scene) asked(dates ...string) (thread, matterID string) {
	matterID = s.matter("2026-0412")
	s.task(matterID, "Follow up with seller attorney re: signed contract")
	thread = s.Mailbox.AddThread()
	for _, d := range dates {
		s.sent(thread, d, "Please send the signed contract.")
	}
	return thread, matterID
}

func (s *scene) noDrafts() {
	s.t.Helper()
	if d := s.Mailbox.Drafts(); len(d) != 0 {
		s.t.Errorf("%d drafts were left in Gmail", len(d))
	}
}

func answer(status, evidence, summary, text string) aifake.Answer {
	body, _ := json.Marshal(map[string]any{"evidence": []string{evidence}, "reason": "As read.", "reply_status": status,
		"staff_must_act": false, "reply_summary": summary, "text": text, "missing_or_conflicting": []string{},
		"confidence": 0.9, "requires_human_review": false})
	return aifake.Answer{Content: string(body)}
}

// serveAI runs a stand-in AI provider. before runs ahead of each answer.
func serveAI(t *testing.T, before func(), answers ...aifake.Answer) (*aifake.Server, string) {
	fake := aifake.New(answers...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		before()
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return fake, server.URL + "/v1"
}

// script makes the AI give these answers next, by putting a new stand-in in front of the firm.
func (s *scene) script(answers ...aifake.Answer) {
	_, url := serveAI(s.t, func() {}, answers...)
	s.exec("update firms set ai_endpoint = $1", url)
}

func TestReminderIsALabelledReplyInTheThread(t *testing.T) {
	s := newScene(t, now)
	thread, matterID := s.asked("2026-12-18", "2026-12-21")
	s.task(matterID, "Follow-Up with seller's attorney re: deposit receipt")
	r := s.run(today)

	drafts := s.Mailbox.Drafts()
	if len(drafts) != 1 || drafts[0].ThreadID != thread {
		t.Fatalf("drafts: %+v", drafts)
	}
	d := drafts[0]
	if len(d.To) != 1 || d.To[0].Email != dana.Email || len(d.Cc) != 1 || d.Cc[0].Email != para.Email {
		t.Errorf("recipients: %v, cc %v", d.To, d.Cc)
	}
	if !strings.HasPrefix(d.Body, "Dear Counsel,\n\n") ||
		!strings.Contains(d.Body, "\n\nRegards,\nExample Law Closing\n\nThis email is confidential") {
		t.Errorf("body:\n%s", d.Body)
	}
	if len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 || r.Reminders[0].Label != core.LabelTaskDraft ||
		!strings.HasPrefix(r.Reminders[0].Reason, "signed contract; deposit receipt") ||
		r.Reminders[0].Matter != "2026-0412 · Harlow purchase" || r.Reminders[0].Person != "Dana Pike (Seller Attorney)" {
		t.Errorf("reminders: %+v", r.Reminders)
	}
	if r.Counts != (core.ReportCounts{TasksRetrieved: 2, FollowUpsKept: 2}) || len(r.Errors)+len(r.Exceptions) != 0 {
		t.Errorf("report: %+v", r)
	}
	if n := s.count("select count(*) from audit_events where event_type = 'gmail.add_label' and metadata_redacted ->> 'label' = 'Task Draft (Clio)' and metadata_redacted ? 'label_id'"); n != 1 {
		t.Errorf("%d audit records of the label", n)
	}
	if n := s.count("select count(*) from reminder_events where event_type in ('original_request', 'reminder_sent', 'reminder_drafted')"); n != 5 {
		t.Errorf("%d rows of reminder history, want 2 + 2 + 1", n)
	}
	if len(s.Clio.CreatedTasks()) != 0 {
		t.Error("a Clio task was created")
	}

	// The AI never sees what staff wrote in Clio.
	requests := s.AI.Requests()
	if len(requests) != 1 {
		t.Fatalf("%d AI requests", len(requests))
	}
	for _, private := range []string{"Internal", "4,200", "Jordan", "deposit receipt"} {
		if strings.Contains(requests[0].Body, private) {
			t.Errorf("the AI request holds %q", private)
		}
	}
}

func TestLabelIsOnTheMessageTheDraftAnswers(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked()
	first := s.sent(thread, "2026-12-18", "Please send the signed contract.")
	last := s.sent(thread, "2026-12-21", "Any news on the signed contract?")
	s.run(today)
	if !slices.Contains(s.Mailbox.MessageLabels(last), string(core.LabelTaskDraft)) ||
		slices.Contains(s.Mailbox.MessageLabels(first), string(core.LabelTaskDraft)) {
		t.Errorf("labels: first %v, last %v", s.Mailbox.MessageLabels(first), s.Mailbox.MessageLabels(last))
	}
	if !strings.Contains(s.Mailbox.Drafts()[0].InReplyTo, last) {
		t.Error("the draft does not answer the firm's last message")
	}
}

func TestStartTwiceAndGroupJobTwiceGiveOneDraft(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.start(today)
	s.run(today)
	if n := s.Jobs(t, "followup_collect", "completed"); n != 1 {
		t.Errorf("%d collecting jobs ran", n)
	}
	again := func() {
		t.Helper()
		s.InFirm(t, func(tx pgx.Tx) error {
			var id string
			if err := tx.QueryRow(s.ctx, "select id::text from follow_up_groups").Scan(&id); err != nil {
				return err
			}
			_, err := queue.Insert(s.ctx, tx, followup.GroupArgs{FirmID: s.FirmID, GroupID: id}, nil)
			return err
		})
		s.WaitForJobs(t)
		if n := len(s.Mailbox.Drafts()); n != 1 {
			t.Errorf("%d drafts", n)
		}
	}
	again()
	// The worker died after Gmail made the draft and before anything of it was saved.
	s.Clock.Advance(3 * time.Minute)
	s.exec("update follow_up_groups set status = 'waiting', outcome = null")
	s.exec("delete from reminder_events")
	s.exec("update action_executions set execution_status = 'failed', provider_response_reference = null")
	again()
	if r := s.report(today); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 1 {
		t.Errorf("reminders: %+v", r.Reminders)
	}
}

func TestFailureBetweenLabelAndDraft(t *testing.T) {
	for _, method := range []string{"messages.modify", "drafts.create"} {
		t.Run(method, func(t *testing.T) {
			s := newScene(t, now)
			thread, _ := s.asked()
			last := s.sent(thread, "2026-12-21", "Please send the signed contract.")
			s.Mailbox.FailNext(1, gmailfake.Failure{Method: method, Status: 500})
			s.run(today)
			if s.count("select attempt from river.river_job where kind = 'followup_group'") != 2 {
				t.Error("the job was not tried again")
			}
			if n := len(s.Mailbox.Drafts()); n != 1 || !slices.Contains(s.Mailbox.MessageLabels(last), string(core.LabelTaskDraft)) {
				t.Errorf("%d drafts, labels %v", n, s.Mailbox.MessageLabels(last))
			}
		})
	}
}

func TestLabelNeverAppliedLeavesNoDraft(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.Mailbox.FailNext(1000, gmailfake.Failure{Method: "messages.modify", Status: 500})
	r := s.run(today)
	s.noDrafts()
	if len(r.Errors) != 1 || r.Errors[0].Source != "Gmail" || r.Counts.FollowUpsNotProcessed != 1 || len(r.Reminders) != 0 {
		t.Errorf("report: %+v", r)
	}
	// The report says it and the next look tries again, so the failed jobs list stays for
	// what nobody expected.
	if s.Jobs(t, "followup_group", "discarded")+s.Jobs(t, "followup_group", "cancelled") != 0 {
		t.Error("a failed tool left a failed job")
	}
}

func TestMissingLabelIsAnErrorUntilTheLabelExists(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.Mailbox.DeleteLabel(string(core.LabelTaskDraft))
	r := s.run(today)
	s.noDrafts()
	if len(r.Errors) != 1 || r.Errors[0].Source != "Gmail" || !strings.Contains(r.Errors[0].Message, "Task Draft (Clio)") ||
		len(r.Reminders) != 0 || r.Counts.FollowUpsNotProcessed != 1 {
		t.Errorf("report: %+v", r)
	}
	if len(s.Mailbox.Labels()) != 0 {
		t.Error("a label was created")
	}
	// Looking again and again without the label must not have a text written each time.
	if r := s.later(today); len(r.Errors) != 1 || len(s.AI.Requests()) != 0 {
		t.Errorf("without the label: %d AI calls, report %+v", len(s.AI.Requests()), r)
	}
	// Once the label exists, the next look drafts the reminder by itself.
	s.Mailbox.AddLabel(string(core.LabelTaskDraft))
	if r := s.later(today); len(r.Errors) != 0 || len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 || r.Counts.FollowUpsNotProcessed != 0 {
		t.Errorf("with the label: %+v", r)
	}
}

func TestNothingIsWrittenOutsideBusinessHours(t *testing.T) {
	s := newScene(t, now.Add(9*time.Hour-time.Second)) // 6:59:59 PM
	thread, _ := s.asked()
	last := s.sent(thread, "2026-12-21", "Please send the signed contract.")
	// The office closes while the AI is thinking.
	fake, url := serveAI(t, func() { s.Clock.Advance(time.Minute) })
	s.exec("update firms set ai_endpoint = $1", url)
	s.start(today)
	s.WaitForJobs(t)
	for range 3 {
		s.RunWaitingJobsNow(t)
		s.WaitForJobs(t)
	}
	s.noDrafts()
	if n := len(s.Mailbox.MessageLabels(last)); n != 1 || len(fake.Requests()) != 1 || s.status(today) != "running" {
		t.Errorf("after closing: %d labels, %d AI calls, status %s", n, len(fake.Requests()), s.status(today))
	}
	s.Clock.Advance(14 * time.Hour) // 9:01 AM the next day
	// Yesterday's unfinished look writes nothing more: its report says the follow-up was not
	// processed. The new day has its own look.
	s.settle(today)
	if r := s.report(today); r.Counts.FollowUpsNotProcessed != 1 || len(r.Reminders) != 0 || len(s.Mailbox.Drafts()) != 0 {
		t.Errorf("yesterday after the night: %+v", r)
	}
	if r := s.run(today.AddDays(1)); len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("the next morning: %+v", r)
	}
}

func TestClioDownIsReportedAsAnError(t *testing.T) {
	t.Run("at first", func(t *testing.T) {
		s := newScene(t, now)
		s.asked("2026-12-21")
		s.Clio.FailNext(1000, 500, 0)
		r := s.run(today)
		if len(r.Errors) != 1 || r.Errors[0].Source != "Clio" || s.Jobs(t, "followup_collect", "discarded") != 0 {
			t.Errorf("report: %+v", r)
		}
	})
	t.Run("access revoked, then given back", func(t *testing.T) {
		s := newScene(t, now)
		s.asked("2026-12-21")
		s.Clio.SetRevoked(true)
		if r := s.run(today); len(r.Errors) != 1 || r.Errors[0].Source != "Clio" || !strings.Contains(r.Errors[0].Message, "connect it again") {
			t.Errorf("report: %+v", r)
		}
		// Nobody has to start anything: the next look finds Clio again.
		s.Clio.SetRevoked(false)
		if r := s.later(today); len(r.Errors) != 0 || len(r.Reminders) != 1 {
			t.Errorf("after Clio came back: %+v", r)
		}
	})
	t.Run("rate limited", func(t *testing.T) {
		s := newScene(t, now)
		s.asked("2026-12-21")
		s.Clio.FailNext(3, 429, 30*time.Second)
		if r := s.run(today); len(r.Errors) != 0 || len(r.Reminders) != 1 {
			t.Errorf("report: %+v", r)
		}
	})
}

func TestGmailDownIsReportedAsAnError(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.Mailbox.FailNext(1000, gmailfake.Failure{Status: 503})
	r := s.run(today)
	if len(r.Errors) != 1 || r.Errors[0].Source != "Gmail" || r.Counts.FollowUpsNotProcessed != 1 ||
		len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "integration_error" || r.Exceptions[0].Task == "" || r.Exceptions[0].Matter == "" {
		t.Errorf("report: %+v", r)
	}
	s.noDrafts()
}

func TestMissingFollowUpRuleIsASettingsError(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.exec("update firms set follow_up_task_rule = ''")
	if r := s.run(today); len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "Settings") || r.Counts.TasksRetrieved != 1 {
		t.Errorf("report: %+v", r)
	}
}

func TestUnverifiedReplyHoldsTheFollowUp(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.received(thread, "2026-12-22", "Forged words", dana, false)
	r := s.run(today)
	s.noDrafts()
	if len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction || len(r.Reminders) != 0 {
		t.Errorf("report: %+v", r)
	}
	if s.count("select count(*) from review_items where status = 'pending'") != 1 || len(s.AI.Requests()) != 0 {
		t.Error("staff were not told, or the AI was asked")
	}
	s.Clock.Advance(24 * time.Hour)
	s.run(today.AddDays(1))
	if n := s.count("select count(*) from review_items"); n != 1 {
		t.Errorf("%d review items after the second day", n)
	}
}

func TestPersonWhoRepliedGetsNoReminder(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.received(thread, "2026-12-22", "Attached is the contract.", para, true) // someone from the office
	r := s.run(today)
	s.noDrafts()
	if len(r.Responses) != 1 || r.Responses[0].Summary == "" || !r.Responses[0].NeedsStaffAction || len(r.Reminders) != 0 {
		t.Errorf("report: %+v", r)
	}
	if s.count("select count(*) from review_items where kind = 'manual'") != 1 ||
		s.count("select count(*) from reminder_events where event_type = 'response_received'") != 1 {
		t.Error("the reply was not queued or not recorded")
	}
}

// The AI may call any later message a reply. Who wrote it is read from the message itself.
func TestReplyFromAnAddressNotKnownForThePersonGoesToStaff(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	stranger := core.Address{Name: "Dana Whitfield", Email: "dana.whitfield@elsewhere.example"}
	s.received(thread, "2026-12-22", "We sent it yesterday.", stranger, true)
	r := s.run(today)
	s.noDrafts()
	if len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction || !strings.Contains(r.Responses[0].Person, "dana.whitfield@elsewhere.example (not a known address of") {
		t.Errorf("report: %+v", r.Responses)
	}
	if s.count("select count(*) from review_items where title like 'A reply to a follow-up came from an address not known for%'") != 1 {
		t.Error("the reply was not queued for a person")
	}
}

func TestReplyIsFoundBehindMailBetweenColleagues(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.received(thread, "2026-12-22", "Attached is the contract.", dana, true)
	s.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: []core.Address{{Email: testkit.StaffEmail}}, Subject: "Fwd: 2026-0412 closing",
		Text: "Sam, internal remark", Labels: []string{"SENT"}, SentAt: at("2026-12-22").Add(2 * time.Hour)})
	r := s.run(today)
	s.noDrafts()
	if len(r.Responses) != 1 || strings.Contains(s.AI.Requests()[0].Body, "internal remark") {
		t.Errorf("report: %+v", r)
	}
}

func TestStaffEngagementTodayMeansNoReminder(t *testing.T) {
	for name, engage := range map[string]func(s *scene, thread, matterID string){
		"message": func(s *scene, thread, _ string) { s.sent(thread, "2026-12-23", "Calling you now.") },
		"note": func(s *scene, _, matterID string) {
			s.Clio.AddNote(matterID, core.Note{Subject: "Called", Date: today})
		},
		"description": func(s *scene, _, matterID string) {
			due := today
			s.Clio.AddTask(core.Task{MatterProviderID: matterID, Name: "Follow up with seller attorney re: deposit", Description: "12/23 left voicemail", DueDate: &due})
		},
		"special instructions": func(s *scene, _, matterID string) {
			s.Clio.AddMatter(core.Matter{ProviderID: matterID, DisplayNumber: "2026-0412",
				CustomFields: []core.CustomField{{Name: "SPECIAL INSTRUCTIONS", Value: "Spoke with Dana 12/23/2026"}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			thread, matterID := s.asked("2026-12-21")
			engage(s, thread, matterID)
			r := s.run(today)
			s.noDrafts()
			if len(r.StaffEngaged) != 1 || r.StaffEngaged[0].Evidence == "" || len(r.Reminders)+len(r.Exceptions) != 0 {
				t.Errorf("report: %+v", r)
			}
		})
	}
}

// noNotes is a Clio connection that answers everything but the matter notes.
type noNotes struct{ clio.Client }

func (noNotes) MatterNotes(context.Context, string, core.Date) ([]core.Note, error) {
	return nil, errors.New("clio: Clio answered with HTTP status 500")
}

func TestEngagementThatCannotBeCheckedMeansNoReminder(t *testing.T) {
	s := newScene(t, now, func(w *testkit.World) {
		open := w.Connectors.Clio
		w.Connectors.Clio = func(ctx context.Context, firmID string) (clio.Client, error) {
			client, err := open(ctx, firmID)
			return noNotes{client}, err
		}
	})
	s.asked("2026-12-21")
	r := s.run(today)
	s.noDrafts()
	if len(r.Reminders) != 0 || len(r.Errors) != 1 || r.Errors[0].Source != "Clio" || r.Counts.FollowUpsNotProcessed != 1 {
		t.Errorf("report: %+v", r)
	}
}

func TestDraftIsNotAReminderDay(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	if r := s.run(today); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 1 {
		t.Fatalf("first day: %+v", r)
	}
	// Nobody sent the draft: still day 1, and no second copy of the same reminder.
	s.Clock.Advance(24 * time.Hour)
	r := s.run(today.AddDays(1))
	if len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 1 || !strings.Contains(r.Reminders[0].Reason, "still waiting") || len(s.Mailbox.Drafts()) != 1 {
		t.Fatalf("second day: %+v, %d drafts", r.Reminders, len(s.Mailbox.Drafts()))
	}
	// Sent on the 24th: the next run counts one reminder day and drafts the second.
	s.sent(thread, "2026-12-24", "Following up on the signed contract.")
	s.Clock.Advance(24 * time.Hour)
	if r := s.run(today.AddDays(2)); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 {
		t.Errorf("third day: %+v", r.Reminders)
	}
}

// The number of reminder days before the call is the firm's own (Settings, firms.reminder_days).
func TestTheFirmsNumberOfReminderDays(t *testing.T) {
	t.Run("two", func(t *testing.T) {
		s := newScene(t, now)
		s.exec("update firms set reminder_days = 2")
		s.asked("2026-12-18", "2026-12-21", "2026-12-22")
		r := s.run(today)
		s.noDrafts()
		if len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || len(r.Reminders) != 0 {
			t.Fatalf("after two reminder days: %+v", r)
		}
		var reason string
		if err := s.DB.Owner.QueryRow(s.ctx, "select reason from review_items where kind = 'clio_change'").Scan(&reason); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(reason, "2 reminder days with no reply") {
			t.Errorf("the proposal says: %s", reason)
		}
	})
	t.Run("five", func(t *testing.T) {
		s := newScene(t, now)
		s.exec("update firms set reminder_days = 5")
		s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
		r := s.run(today)
		if len(r.CallTasks) != 0 || len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 4 || r.Reminders[0].Of != 5 || len(s.Mailbox.Drafts()) != 1 {
			t.Fatalf("after three reminder days of five: %+v, %d drafts", r, len(s.Mailbox.Drafts()))
		}
		if n := s.count("select count(*) from review_items where kind = 'clio_change'"); n != 0 {
			t.Errorf("%d call tasks proposed", n)
		}
	})
	// A changed number counts the same day: the next check looks at the follow-up again.
	t.Run("lowered during the day", func(t *testing.T) {
		s := newScene(t, now)
		s.asked("2026-12-18", "2026-12-21", "2026-12-22")
		if r := s.run(today); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 3 || r.Reminders[0].Of != 3 || len(r.CallTasks) != 0 {
			t.Fatalf("with three: %+v", r)
		}
		jobs := func() int { return s.count("select count(*) from river.river_job where kind = 'followup_group'") }
		if r := s.later(today); len(r.CallTasks) != 0 || jobs() != 1 {
			t.Fatalf("a check with nothing new looked again: %+v, %d looks", r, jobs())
		}
		s.exec("update firms set reminder_days = 2")
		r := s.later(today)
		if jobs() != 2 {
			t.Fatalf("%d looks at the follow-up, want a second one after the number changed", jobs())
		}
		if len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" {
			t.Fatalf("the check after the number was lowered to two: %+v", r)
		}
		if n := s.count("select count(*) from review_items where kind = 'clio_change' and status = 'pending'"); n != 1 {
			t.Errorf("%d call tasks proposed", n)
		}
	})
	// A proposal that waits when the firm raises its number is taken back, and reminders go on.
	t.Run("raised while a call task is proposed", func(t *testing.T) {
		s := newScene(t, now)
		s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
		if r := s.run(today); len(r.CallTasks) != 1 {
			t.Fatalf("report: %+v", r)
		}
		s.exec("update firms set reminder_days = 5")
		s.Clock.Advance(24 * time.Hour)
		r := s.run(core.On(s.Clock.Now(), time.UTC))
		if len(r.CallTasks) != 0 || len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 4 || r.Reminders[0].Of != 5 {
			t.Fatalf("the day after: %+v", r)
		}
		if n := s.count("select count(*) from review_items where kind = 'clio_change' and status = 'pending'"); n != 0 {
			t.Errorf("%d proposals still wait", n)
		}
		if n := s.count("select count(*) from audit_events where event_type = 'review.superseded' and summary like '%more days before a call%'"); n != 1 {
			t.Errorf("%d audit records of the withdrawn proposal", n)
		}
		if len(s.Clio.CreatedTasks()) != 0 {
			t.Error("a Clio task was created")
		}
	})
	// A call task that was approved and created stays in the day's report when the number is
	// raised afterwards: the task is in Clio, whatever the firm decides for the days to come.
	t.Run("raised after the call task was created", func(t *testing.T) {
		s := newScene(t, now)
		s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
		s.run(today)
		s.exec("update review_items set status = 'approved', decided_at = $1", s.Clock.Now())
		s.exec(`insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key, execution_status, provider_response_reference)
			select firm_id, 'clio.create_task', 'clio', 'x', payload #>> '{proposedChange,createTask,idempotencyKey}', 'succeeded', '900' from review_items`)
		s.exec("update firms set reminder_days = 2") // any change has the follow-up looked at again
		if r := s.later(today); len(r.CallTasks) != 1 || r.CallTasks[0].State != "created" {
			t.Fatalf("after the approval: %+v", r)
		}
		s.exec("update firms set reminder_days = 5")
		r := s.later(today)
		if len(r.CallTasks) != 1 || r.CallTasks[0].State != "created" || len(r.Reminders) != 1 || r.Reminders[0].Of != 5 {
			t.Fatalf("after the number was raised: %+v", r)
		}
	})
}

func TestThreeReminderDaysGiveOneCallTaskProposal(t *testing.T) {
	s := newScene(t, now)
	_, matterID := s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
	r := s.run(today)
	s.noDrafts()
	if len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || r.CallTasks[0].Title != "Call Dana Pike - signed contract" ||
		!strings.HasPrefix(r.CallTasks[0].ReviewID, "R-") || len(r.Reminders) != 0 {
		t.Fatalf("report: %+v", r)
	}
	var payload core.ReviewPayload
	if err := s.DB.Owner.QueryRow(s.ctx, "select payload from review_items where kind = 'clio_change'").Scan(&payload); err != nil {
		t.Fatal(err)
	}
	task := payload.ProposedChange.CreateTask
	if task.MatterProviderID != matterID || task.Priority != "High" || task.DueDate != today.AddDays(1) || task.AssigneeID != "5" ||
		task.IdempotencyKey == "" || !strings.Contains(task.Description, "(555) 010-0142") || !strings.Contains(task.Description, "Dec 18, 2026") {
		t.Errorf("proposed task: %+v", task)
	}

	next := func(state string, reviews int) core.ReportCallTask {
		t.Helper()
		s.Clock.Advance(24 * time.Hour)
		today := core.On(s.Clock.Now(), time.UTC)
		r := s.run(today)
		s.noDrafts()
		if len(r.CallTasks) != 1 || r.CallTasks[0].State != state || s.count("select count(*) from review_items") != reviews {
			t.Fatalf("%s: %+v, %d review items", today, r.CallTasks, s.count("select count(*) from review_items"))
		}
		return r.CallTasks[0]
	}
	if c := next("proposed", 1); c.ReviewID != r.CallTasks[0].ReviewID {
		t.Errorf("the waiting proposal is %+v", c)
	}
	s.exec("update review_items set status = 'rejected'")
	next("proposed", 1)
	// An open task of that name, however it came about, also stops a proposal.
	s.exec("delete from review_items")
	s.Clock.Advance(48 * time.Hour) // over the weekend
	s.Clio.AddTask(core.Task{MatterProviderID: matterID, Name: "CALL Dana Pike - signed contract"})
	next("already_open", 0)
	if len(s.Clio.CreatedTasks()) != 0 {
		t.Error("a Clio task was created")
	}
}

func TestCallTaskWithoutAnAssigneeGoesToAPerson(t *testing.T) {
	s := newScene(t, now)
	matterID := s.matter("2026-0412")
	s.Clio.AssignToContact(s.task(matterID, "Follow up with seller attorney re: signed contract"))
	thread := s.Mailbox.AddThread()
	for _, d := range []string{"2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22"} {
		s.sent(thread, d, "Please send the signed contract.")
	}
	r := s.run(today)
	if len(r.CallTasks) != 0 || len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "missing_clio_data" || r.Exceptions[0].ReviewID == "" {
		t.Errorf("report: %+v", r)
	}
}

// An out-of-office reply after each reminder must not keep the count at zero.
func TestAutomaticRepliesDoNotRestartTheCount(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-16", "2026-12-18")
	away := s.received(thread, "2026-12-21", "I am out of the office.", dana, true)
	s.script(answer("automatic", away, "", "We are following up on the contract. Could you let us know its status?"))
	if r := s.run(today); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 {
		t.Fatalf("first day: %+v", r)
	}
	// Two more reminders are sent; the old automatic reply lies before them now.
	s.sent(thread, "2026-12-23", "Following up.")
	s.sent(thread, "2026-12-24", "Following up again.")
	s.Clock.Advance(48 * time.Hour)
	if r := s.run(today.AddDays(2)); len(r.CallTasks) != 1 || !strings.Contains(r.CallTasks[0].Detail, "3 reminder days") {
		t.Errorf("after three reminder days: %+v", r)
	}
}

func TestExcludedMattersAreSkippedAndCounted(t *testing.T) {
	s := newScene(t, now)
	const name = "Follow up with seller attorney re: signed contract"
	s.task(s.matter("2026-0501", "DEAD", "Yes"), name)
	s.task(s.matter("2026-0502", "BANK CLOSING", "Yes"), name)
	s.task(s.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0503", Status: "Closed"}), name)
	s.task(s.matter("2026-0504", "DEAD", "perhaps"), name)
	s.task("", name)
	s.task(s.matter("2026-0505"), "Follow up re: survey")
	s.task(s.matter("2026-0506"), "Prepare the closing statement")
	r := s.run(today)
	if r.Counts != (core.ReportCounts{TasksRetrieved: 7, FollowUpsKept: 3, FollowUpsSkipped: 3}) {
		t.Errorf("counts: %+v", r.Counts)
	}
	kinds := map[string]int{}
	for _, e := range r.Exceptions {
		kinds[e.Kind]++
		if (e.Kind == "excluded_matter") != (e.ReviewID == "") {
			t.Errorf("exception %+v", e)
		}
	}
	if kinds["excluded_matter"] != 3 || kinds["missing_clio_data"] != 2 || kinds["person_unclear"] != 1 {
		t.Errorf("exceptions: %v", kinds)
	}
	s.noDrafts()
	if n := s.count("select count(*) from clio_tasks"); n != 7 {
		t.Errorf("%d tasks were saved", n)
	}
}

func TestTwoInvalidAIAnswersGoToAPerson(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.script(aifake.Answer{Content: "not json"}, aifake.Answer{Content: "{}"})
	r := s.run(today)
	s.noDrafts()
	if len(r.Exceptions) != 1 || r.Exceptions[0].ReviewID == "" || len(r.Errors) != 1 || r.Errors[0].Source != "AI" {
		t.Errorf("report: %+v", r)
	}
	// The report names the rule that the answer broke, so that an administrator knows what to change.
	if len(r.Exceptions) == 1 && !strings.Contains(r.Exceptions[0].Detail, "(its answer was rejected twice, the last time because a required field is missing)") {
		t.Errorf("detail: %s", r.Exceptions[0].Detail)
	}
	if n := s.count("select count(*) from ai_calls where outcome = 'invalid_output'"); n != 2 {
		t.Errorf("%d failed AI calls were recorded", n)
	}
}

func TestAIThatAsksForAPersonWritesNoDraft(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked()
	last := s.sent(thread, "2026-12-21", "Please send the signed contract.")
	a := answer("no_reply", last, "", "We are following up on the contract.")
	a.Content = strings.Replace(a.Content, `"requires_human_review":false`, `"requires_human_review":true`, 1)
	s.script(a)
	r := s.run(today)
	s.noDrafts()
	if len(r.Reminders) != 0 || len(r.Exceptions) != 1 || r.Exceptions[0].ReviewID == "" {
		t.Errorf("report: %+v", r)
	}
}

func TestAIDownIsReportedAndQueued(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.script(slices.Repeat([]aifake.Answer{{Status: 503}}, 20)...)
	r := s.run(today)
	s.noDrafts()
	if len(r.Errors) != 1 || r.Errors[0].Source != "AI" || r.Counts.FollowUpsNotProcessed != 1 || r.Exceptions[0].ReviewID == "" {
		t.Errorf("report: %+v", r)
	}
	if !strings.Contains(r.Errors[0].Message, "could not be reached. The next check tries again.") {
		t.Errorf("the report says: %s", r.Errors[0].Message)
	}
	// It is asked once a check, not five times: every attempt reads the person's conversations
	// from Gmail first, and an outage of hours used up the mailbox's allowance that way.
	if n := s.count("select count(*) from ai_calls"); n != 1 {
		t.Errorf("the AI was asked %d times in one check", n)
	}
	if s.later(today); s.count("select count(*) from ai_calls") != 2 {
		t.Errorf("the next check asked the AI %d times in all", s.count("select count(*) from ai_calls"))
	}
}

func TestReplyThatArrivesWhileTheAIThinks(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	arrived := false
	_, url := serveAI(t, func() {
		if !arrived {
			arrived = true
			s.received(thread, "2026-12-23", "Here it is.", dana, true)
		}
	})
	s.exec("update firms set ai_endpoint = $1", url)
	r := s.run(today)
	s.noDrafts()
	if len(r.Responses) != 1 || len(r.Reminders) != 0 {
		t.Errorf("report: %+v", r)
	}
}

func TestFindingTheConversation(t *testing.T) {
	add := func(s *scene, subject, text string, to core.Address) string {
		return s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{to}, Subject: subject, Text: text,
			Labels: []string{"SENT"}, SentAt: at("2026-12-21")})
	}
	for name, build := range map[string]func(s *scene) (want string){
		"none":                     func(s *scene) string { return "" },
		"only one, naming nothing": func(s *scene) string { return add(s, "Survey", "Please send it.", dana) },
		"two, naming nothing": func(s *scene) string {
			add(s, "Survey", "Please send it.", dana)
			add(s, "Deed", "Please send it.", dana)
			return ""
		},
		"two, one with the matter number": func(s *scene) string {
			add(s, "Deed", "Please send it.", dana)
			return add(s, "2026-0412", "Please send it.", dana)
		},
		"two on the matter, one names the item": func(s *scene) string {
			add(s, "2026-0412 deed", "Please send it.", dana)
			return add(s, "2026-0412", "Please send the signed contract.", dana)
		},
		"another matter's": func(s *scene) string {
			s.task(s.matter("2026-0999", "DEAD", "Yes"), "Follow up with client")
			add(s, "2026-0999", "Please send the signed contract.", dana)
			return ""
		},
		"both matters named": func(s *scene) string {
			s.task(s.matter("2026-0999", "DEAD", "Yes"), "Follow up with client")
			add(s, "2026-0999 and 2026-0412", "Please send it.", dana)
			return ""
		},
		"an attorney with another matter, naming nothing": func(s *scene) string {
			other := s.matter("2026-0999")
			s.task(other, "Follow up with seller attorney re: keys")
			add(s, "Survey", "Please send it.", dana)
			return ""
		},
		"to somebody else": func(s *scene) string {
			add(s, "2026-0412", "Please send it.", core.Address{Email: "x@other.example"})
			return ""
		},
		"among very many": func(s *scene) string {
			want := add(s, "2026-0412", "Please send it.", dana)
			for i := range 30 {
				add(s, fmt.Sprintf("Other business %d", i), "Hello.", dana)
			}
			return want
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			s.task(s.matter("2026-0412"), "Follow up with seller attorney re: signed contract")
			want := build(s)
			r := s.run(today)
			drafts := s.Mailbox.Drafts()
			if want != "" {
				if len(drafts) != 1 || drafts[0].ThreadID != want {
					t.Errorf("drafts %+v, want one in %s; report %+v", drafts, want, r)
				}
				return
			}
			if len(drafts) != 0 || !slices.ContainsFunc(r.Exceptions, func(e core.ReportException) bool {
				return e.Kind == "no_thread" && e.ReviewID != "" && strings.HasPrefix(e.Matter, "2026-0412")
			}) {
				t.Errorf("drafts %+v, report %+v", drafts, r)
			}
		})
	}
}

func TestTaskMovedByStaffIsLeftAlone(t *testing.T) {
	s := newScene(t, now)
	matterID := s.matter("2026-0412")
	id := s.task(matterID, "Follow up with seller attorney re: signed contract")
	s.sent(s.Mailbox.AddThread(), "2026-12-21", "Please send the signed contract.")
	// No AI slot is free, so the group waits while staff move the task.
	s.exec("insert into ai_leases (firm_id, slot, holder, expires_at) values ($1, 1, 'busy', now() + interval '1 hour')", s.FirmID)
	s.start(today)
	s.WaitForJobs(t)
	tomorrow := today.AddDays(1)
	s.Clio.AddTask(core.Task{ProviderID: id, MatterProviderID: matterID, Name: "Follow up with seller attorney re: signed contract", DueDate: &tomorrow})
	s.exec("delete from ai_leases")
	s.settle(today)
	if r := s.report(today); len(r.StaffEngaged) != 1 || r.Counts.FollowUpsSkipped != 1 || len(s.Mailbox.Drafts()) != 0 {
		t.Errorf("report: %+v", r)
	}
}

// A worker that is killed during its last attempt leaves a dead job behind and reports nothing.
// The report shows the follow-up as still being looked at, and the next look takes it up.
func TestFollowUpWhoseJobDiedIsTakenUpByTheNextLook(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.exec("insert into ai_leases (firm_id, slot, holder, expires_at) values ($1, 1, 'busy', now() + interval '1 hour')", s.FirmID)
	s.start(today)
	s.WaitForJobs(t)
	s.exec("update river.river_job set state = 'discarded', finalized_at = now() where kind = 'followup_group'")
	s.exec("delete from ai_leases")
	if r := s.report(today); r.Checking != 1 || s.status(today) != "running" {
		t.Errorf("with the job dead: checking %d, status %s", r.Checking, s.status(today))
	}
	if r := s.later(today); r.Checking != 0 || len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("after the next look: %+v", r)
	}
}

// Several groups that finish at the same time give one report with all of them.
func TestManyGroupsInOneRun(t *testing.T) {
	s := newScene(t, now)
	s.exec("update firms set ai_concurrent_jobs = 4")
	for i := range 6 {
		number := fmt.Sprintf("2026-07%02d", i)
		s.task(s.matter(number), "Follow up with seller attorney re: signed contract")
		s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: number, Text: "Please send it.",
			Labels: []string{"SENT"}, SentAt: at("2026-12-21")})
	}
	r := s.run(today)
	if len(r.Reminders) != 6 || len(s.Mailbox.Drafts()) != 6 || r.Counts.FollowUpsKept != 6 || r.Reminders[5].ID != "rem-6" {
		t.Errorf("%d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
	s.later(today)
	if n := s.count("select count(*) from audit_events where event_type = 'followup.first_check'"); n != 1 {
		t.Errorf("the first look of the day is in the audit log %d times", n)
	}
}

func TestTwoPeopleInOneThreadGetOneDraft(t *testing.T) {
	s := newScene(t, now)
	s.exec("update firms set ai_concurrent_jobs = 4")
	marcus := core.Address{Name: "Marcus Harlow", Email: "marcus@home.example"}
	matterID := s.matter("2026-0412")
	// As in Clio, the client belongs to the matter and is not among its related contacts.
	s.Clio.SetClient(matterID, core.Contact{Name: marcus.Name, Email: marcus.Email})
	s.task(matterID, "Follow up with seller attorney re: signed contract")
	s.task(matterID, "Follow up with client re: signed contract")
	s.sent(s.Mailbox.AddThread(), "2026-12-21", "Please send the signed contract.", dana, marcus)
	if r := s.run(today); len(r.Reminders) != 2 || len(s.Mailbox.Drafts()) != 1 ||
		!strings.Contains(r.Reminders[0].Reason+r.Reminders[1].Reason, "covers it") {
		t.Errorf("%d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
}

func TestQuietDayHasAnEmptyReport(t *testing.T) {
	s := newScene(t, now)
	if r := s.run(today); r.Counts != (core.ReportCounts{}) || len(r.Errors)+len(r.Exceptions) != 0 || r.Date != today {
		t.Errorf("report: %+v", r)
	}
}

// ---- The monitor: looking again through the day, and when a message arrives ----

func TestLaterLooksLeaveAFinishedFollowUpAlone(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	first := s.run(today)
	s.start(today) // a minute later: no look is due yet
	s.WaitForJobs(t)
	if n := s.Jobs(t, "followup_collect", "completed"); n != 1 {
		t.Errorf("%d looks at the tasks within the same quarter of an hour", n)
	}
	r := s.later(today)
	if len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 || len(s.AI.Requests()) != 1 ||
		s.Jobs(t, "followup_collect", "completed") != 2 || s.Jobs(t, "followup_group", "completed") != 1 {
		t.Errorf("after the second look: %d drafts, %d AI calls, report %+v", len(s.Mailbox.Drafts()), len(s.AI.Requests()), r)
	}
	if !r.CheckedAt.After(first.CheckedAt) || !r.StartedAt.Equal(first.StartedAt) {
		t.Errorf("checked at %s then %s, started %s then %s", first.CheckedAt, r.CheckedAt, first.StartedAt, r.StartedAt)
	}
}

func TestTaskThatFallsDueDuringTheDayIsPickedUp(t *testing.T) {
	s := newScene(t, now)
	if r := s.run(today); r.Counts.TasksRetrieved != 0 {
		t.Fatalf("first look: %+v", r)
	}
	s.asked("2026-12-21")
	if r := s.later(today); len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 || r.Counts.TasksRetrieved != 1 {
		t.Errorf("after staff added the task: %+v", r)
	}
}

// Staff correct a task in Clio because the report said the monitor could not use it.
func TestCorrectionInClioIsPickedUpByTheNextLook(t *testing.T) {
	s := newScene(t, now)
	matterID := s.matter("2026-0412")
	id := s.task(matterID, "Follow up re: signed contract")
	s.sent(s.Mailbox.AddThread(), "2026-12-21", "Please send the signed contract.")
	if r := s.run(today); len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "person_unclear" || len(r.Reminders) != 0 {
		t.Fatalf("first look: %+v", r)
	}
	due := today
	s.Clio.AddTask(core.Task{ProviderID: id, MatterProviderID: matterID, Name: "Follow up with seller attorney re: signed contract",
		DueDate: &due, AssigneeID: "5", AssigneeName: "Jordan Lee"})
	if n := s.count("select count(*) from review_items where status = 'pending' and dedupe_key like 'followup:person_unclear:%'"); n != 1 {
		t.Fatalf("%d items about the unclear person wait, want 1", n)
	}
	if r := s.later(today); len(r.Exceptions) != 0 || len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("after the correction: %+v", r)
	}
	// The question the item asked is answered, so the item does not wait any longer.
	if pending, withdrawn := s.count("select count(*) from review_items where status = 'pending'"),
		s.count("select count(*) from review_items where status = 'superseded' and dedupe_key like 'followup:person_unclear:%'"); pending != 0 || withdrawn != 1 {
		t.Errorf("after the correction %d items wait and %d were withdrawn, want 0 and 1", pending, withdrawn)
	}
	if n := s.count("select count(*) from audit_events where event_type = 'review.superseded'"); n != 1 {
		t.Errorf("%d audit records of the withdrawn item, want 1", n)
	}
}

// The reminder was drafted in the morning and the person answers before staff send it.
func TestReplyTakesBackTheUnsentReminder(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	if r := s.run(today); len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 {
		t.Fatalf("morning: %+v", r)
	}
	s.Clock.Advance(time.Hour)
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	r := s.arrives(thread, reply)
	if len(r.Responses) != 1 || len(r.Reminders) != 0 || len(s.Mailbox.Drafts()) != 0 {
		t.Errorf("after the reply: %d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
	if n := s.count("select count(*) from audit_events where event_type = 'gmail.delete_draft'"); n != 1 {
		t.Errorf("%d audit records of the removed draft", n)
	}
	// The same message reported again changes nothing.
	if r := s.arrives(thread, reply+"-again"); len(r.Responses) != 1 || s.count("select count(*) from action_executions where action_type = 'gmail.delete_draft'") != 1 {
		t.Errorf("after the second report: %+v", r)
	}
}

func TestReplyLeavesADraftThatAPersonChanged(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	mailbox := s.mailbox()
	conversation, err := mailbox.Thread(s.ctx, thread)
	if err != nil {
		t.Fatal(err)
	}
	draft := s.Mailbox.Drafts()[0]
	if _, err := mailbox.UpdateDraft(s.ctx, draft.ID, conversation.Messages[0], []core.Address{dana}, nil,
		"Dear Counsel,\n\nMy own words about the contract.\n\nRegards,\nExample Law Closing"); err != nil {
		t.Fatal(err)
	}
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	r := s.arrives(thread, reply)
	if len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("after the reply: %d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
	if n := s.count("select count(*) from review_items where status = 'pending' and reason like '%left in place%'"); n != 1 {
		t.Errorf("%d items tell staff about the draft", n)
	}
}

func TestReplyWithdrawsAProposedCallTask(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
	if r := s.run(today); len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" {
		t.Fatalf("morning: %+v", r)
	}
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	r := s.arrives(thread, reply)
	if len(r.CallTasks) != 0 || len(r.Responses) != 1 {
		t.Errorf("after the reply: %+v", r)
	}
	if n := s.count("select count(*) from review_items where kind = 'clio_change' and status = 'superseded'"); n != 1 {
		t.Errorf("%d proposals were withdrawn", n)
	}
}

// Staff send the reminder and move the task to tomorrow. An automatic answer then arrives.
func TestReminderOfTheDayStaysInTheReport(t *testing.T) {
	s := newScene(t, now)
	thread, matterID := s.asked("2026-12-21")
	s.run(today)
	s.sent(thread, "2026-12-23", "Following up on the signed contract.")
	away := s.received(thread, "2026-12-23", "I am out of the office.", dana, true)
	s.script(answer("automatic", away, "", ""))
	r := s.arrives(thread, away)
	if len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 1 || len(r.StaffEngaged)+len(r.Responses) != 0 {
		t.Errorf("after the reminder was sent: %+v", r)
	}

	tomorrow := today.AddDays(1)
	s.Clio.AddTask(core.Task{ProviderID: s.taskID(), MatterProviderID: matterID, Name: "Follow up with seller attorney re: signed contract", DueDate: &tomorrow})
	if r := s.arrives(thread, away+"-again"); len(r.Reminders) != 1 || len(r.StaffEngaged) != 0 {
		t.Errorf("after the task was moved: %+v", r)
	}
	if r := s.later(today); len(r.Reminders) != 1 || r.Counts.TasksRetrieved != 0 {
		t.Errorf("at the next look: %+v", r)
	}
}

func TestMessageAtNightWaitsForTheMorning(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	s.Clock.Advance(10 * time.Hour) // 8:00 PM
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	s.InFirm(t, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(s.ctx, `
			insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, received_at)
			values (current_firm(), $1, $2, $3, now()) returning id::text`, s.MailboxID, reply, thread).Scan(&id); err != nil {
			return err
		}
		return s.deps.OnNewMessage(s.ctx, tx, s.FirmID, id)
	})
	s.WaitForJobs(t)
	if s.Jobs(t, "followup_group", "completed") != 1 || len(s.Mailbox.Drafts()) != 1 || s.status(today) != "completed" {
		t.Error("something was done after closing")
	}
	s.Clock.Advance(14 * time.Hour) // 10:00 AM the next day
	if r := s.run(today.AddDays(1)); len(r.Responses) != 1 || len(r.Reminders) != 0 || len(s.Mailbox.Drafts()) != 0 {
		t.Errorf("the next morning: %d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
}

// What staff have marked as seen does not come back at the next look of the same day.
func TestItemAPersonDealtWithStaysAwayThatDay(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.received(thread, "2026-12-22", "Forged words", dana, false)
	s.run(today)
	s.exec("update review_items set status = 'reviewed', decided_at = $1", s.Clock.Now())
	other := s.received(thread, "2026-12-23", "More forged words", dana, false)
	s.arrives(thread, other)
	if n := s.count("select count(*) from review_items where title = 'An email in a follow-up conversation needs a check'"); n != 2 {
		t.Errorf("%d items: the new message needs its own", n)
	}
	s.exec("update review_items set status = 'reviewed', decided_at = $1 where status = 'pending'", s.Clock.Now())
	s.arrives(thread, other+"-again")
	s.later(today)
	if n := s.count("select count(*) from review_items"); n != 2 {
		t.Errorf("%d items after staff had dealt with both", n)
	}
}

// ---- What an independent review of the monitor found ----

// Staff sent the reminder, the person answered, and the reply workflow drafted an answer. That
// draft is not a reminder, and nobody is told to delete it.
func TestAnswerDraftIsNotMistakenForAReminder(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	mailbox := s.mailbox()
	if err := mailbox.DeleteDraft(s.ctx, s.Mailbox.Drafts()[0].ID); err != nil {
		t.Fatal(err)
	}
	s.sent(thread, "2026-12-23", "Following up on the signed contract.")
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	conversation, err := mailbox.Thread(s.ctx, thread)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mailbox.CreateReplyDraft(s.ctx, conversation.Messages[len(conversation.Messages)-1], []core.Address{dana}, nil,
		"Dear Counsel,\n\nThank you, we have it.\n\nRegards,\nExample Law Closing"); err != nil {
		t.Fatal(err)
	}
	r := s.arrives(thread, reply)
	if len(r.Responses) != 1 || len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("after the answer: %d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
	if n := s.count("select count(*) from review_items where reason like '%left in place%'") +
		s.count("select count(*) from action_executions where action_type = 'gmail.delete_draft'"); n != 0 {
		t.Error("the answer draft was taken for a reminder")
	}
}

// A reminder that was taken back does not return to the report, and the answer stays in it.
func TestWithdrawnReminderDoesNotComeBack(t *testing.T) {
	s := newScene(t, now)
	thread, matterID := s.asked("2026-12-21")
	s.run(today)
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	if r := s.arrives(thread, reply); len(r.Responses) != 1 || len(r.Reminders) != 0 || len(s.Mailbox.Drafts()) != 0 {
		t.Fatalf("after the reply: %+v", r)
	}
	// Staff answer, and note it on the task.
	s.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Re: 2026-0412 closing",
		Text: "Thank you, received.", Labels: []string{"SENT"}, SentAt: at("2026-12-23").Add(2 * time.Hour)})
	s.edits(matterID, "12/23 contract received")
	if r := s.later(today); len(r.Responses) != 1 || len(r.Reminders) != 0 || len(r.StaffEngaged) != 0 {
		t.Errorf("after staff answered: %+v", r)
	}
}

// The reminder draft is still in Gmail when a message arrives that needs a person: both are true.
func TestReminderStaysInTheReportWhenAProblemArrives(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	forged := s.received(thread, "2026-12-23", "Forged words", dana, false)
	r := s.arrives(thread, forged)
	if len(r.Reminders) != 1 || len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("after the message: %d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
}

// A request for another look that was lost leaves the follow-up waiting without a job. The
// scheduler's next tick gives it one, long before the next look at Clio is due.
func TestWaitingFollowUpGetsItsJobBackAtTheNextTick(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-21")
	s.run(today)
	s.exec("update follow_up_groups set status = 'waiting', wanted = wanted + 1")
	s.Clock.Advance(3 * time.Minute)
	s.start(today)
	s.WaitForJobs(t)
	if n := s.count("select count(*) from follow_up_groups where status = 'waiting'"); n != 0 || s.Jobs(t, "followup_collect", "completed") != 1 {
		t.Errorf("%d follow-ups still wait, %d looks at Clio", n, s.Jobs(t, "followup_collect", "completed"))
	}
}

// notesHook lets a test do something in the middle of a look, after the conversation was read.
type notesHook struct {
	clio.Client
	before func()
}

func (h notesHook) MatterNotes(ctx context.Context, id string, day core.Date) ([]core.Note, error) {
	h.before()
	return h.Client.MatterNotes(ctx, id, day)
}

// The person answers while the monitor is deciding to propose a call. The mailbox check records
// the answer before the look has ended: the look's result is not saved, and the next one sees it.
func TestReplyDuringALookIsNotMissed(t *testing.T) {
	var mu sync.Mutex
	var fire func()
	s := newScene(t, now, func(w *testkit.World) {
		open := w.Connectors.Clio
		w.Connectors.Clio = func(ctx context.Context, firmID string) (clio.Client, error) {
			client, err := open(ctx, firmID)
			return notesHook{client, func() {
				mu.Lock()
				f := fire
				fire = nil
				mu.Unlock()
				if f != nil {
					f()
				}
			}}, err
		}
	})
	thread, _ := s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
	mu.Lock()
	fire = func() { s.record(thread, s.received(thread, "2026-12-23", "Here it is.", dana, true)) }
	mu.Unlock()
	r := s.run(today)
	if len(r.Responses) != 1 || len(r.CallTasks) != 0 || s.count("select count(*) from review_items where kind = 'clio_change'") != 0 {
		t.Errorf("report: %+v", r)
	}
}

// Staff change the task from the attorney to the client. The attorney is not reminded.
func TestRenamedTaskIsNotChasedWithTheOldPerson(t *testing.T) {
	s := newScene(t, now)
	marcus := core.Address{Name: "Marcus Harlow", Email: "marcus@home.example"}
	matterID := s.matter("2026-0412")
	s.Clio.AddRelatedContact(matterID, core.Contact{Name: marcus.Name, Email: marcus.Email, IsClient: true})
	id := s.task(matterID, "Follow up with seller attorney re: signed contract")
	toDana, toMarcus := s.Mailbox.AddThread(), s.Mailbox.AddThread()
	s.sent(toDana, "2026-12-21", "Please send the signed contract.")
	s.sent(toMarcus, "2026-12-21", "Please send the signed contract.", marcus)
	s.Mailbox.SetRevoked(true) // the first look gets nowhere
	if r := s.run(today); r.Counts.FollowUpsNotProcessed != 1 {
		t.Fatalf("first look: %+v", r)
	}
	s.Mailbox.SetRevoked(false)
	due := today
	s.Clio.AddTask(core.Task{ProviderID: id, MatterProviderID: matterID, Name: "Follow up with client re: signed contract",
		DueDate: &due, AssigneeID: "5", AssigneeName: "Jordan Lee"})
	r := s.later(today)
	drafts := s.Mailbox.Drafts()
	if len(drafts) != 1 || drafts[0].ThreadID != toMarcus || len(r.Reminders) != 1 || !strings.Contains(r.Reminders[0].Person, "Marcus Harlow") {
		t.Errorf("drafts %+v, report %+v", drafts, r)
	}
}

// One draft reminds two people. When one of them answers, it is still the other's reminder.
func TestSharedReminderStaysWhenOnePersonAnswers(t *testing.T) {
	s := newScene(t, now)
	s.exec("update firms set ai_concurrent_jobs = 4")
	marcus := core.Address{Name: "Marcus Harlow", Email: "marcus@home.example"}
	matterID := s.matter("2026-0412")
	s.Clio.AddRelatedContact(matterID, core.Contact{Name: marcus.Name, Email: marcus.Email, IsClient: true})
	s.task(matterID, "Follow up with seller attorney re: signed contract")
	s.task(matterID, "Follow up with client re: signed contract")
	thread := s.Mailbox.AddThread()
	s.sent(thread, "2026-12-21", "Please send the signed contract.", dana, marcus)
	s.run(today)
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	s.arrives(thread, reply)
	if n := len(s.Mailbox.Drafts()); n != 1 || s.count("select count(*) from action_executions where action_type = 'gmail.delete_draft'") != 0 {
		t.Errorf("%d drafts: the reminder for the other person was removed", n)
	}
	if n := s.count("select count(*) from review_items where reason like '%left in place%'"); n == 0 {
		t.Error("staff were not told about the draft")
	}
}

// Staff added a recipient to the draft. It is theirs now.
func TestDraftWithAnotherRecipientIsNotRemoved(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	mailbox := s.mailbox()
	conversation, err := mailbox.Thread(s.ctx, thread)
	if err != nil {
		t.Fatal(err)
	}
	draft := s.Mailbox.Drafts()[0]
	if _, err := mailbox.UpdateDraft(s.ctx, draft.ID, conversation.Messages[0], []core.Address{dana},
		[]core.Address{para, {Email: "partner@pike-law.example"}}, draft.Body); err != nil {
		t.Fatal(err)
	}
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	if r := s.arrives(thread, reply); len(s.Mailbox.Drafts()) != 1 || len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction {
		t.Errorf("%d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
}

// Staff cleared an item in the morning. A different message in the afternoon needs its own.
func TestNewProblemGetsItsOwnItem(t *testing.T) {
	needsPerson := func(evidence string) aifake.Answer {
		a := answer("no_reply", evidence, "", "We are following up on the contract.")
		a.Content = strings.Replace(a.Content, `"requires_human_review":false`, `"requires_human_review":true`, 1)
		return a
	}
	s := newScene(t, now)
	thread, _ := s.asked()
	last := s.sent(thread, "2026-12-21", "Please send the signed contract.")
	s.script(needsPerson(last))
	s.run(today)
	s.exec("update review_items set status = 'reviewed', decided_at = $1", s.Clock.Now())
	other := s.received(thread, "2026-12-23", "See my note from last week.", dana, true)
	s.script(needsPerson(other))
	s.arrives(thread, other)
	if n := s.count("select count(*) from review_items"); n != 2 || s.count("select count(*) from review_items where status = 'pending'") != 1 {
		t.Errorf("%d items", n)
	}
}

// The draft was made, and the look was cut off before it could write anything down. The person
// has answered by the next look. The draft cannot be told apart for sure, so staff are told.
func TestCutOffLookStillWarnsAboutItsDraft(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	s.exec("update follow_up_groups set status = 'waiting', outcome = null, draft_id = null, draft_hash = null, looked_at = null")
	s.exec("delete from reminder_events")
	reply := s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	r := s.arrives(thread, reply)
	if len(r.Responses) != 1 || !r.Responses[0].NeedsStaffAction || len(s.Mailbox.Drafts()) != 1 ||
		s.count("select count(*) from review_items where reason like '%left in place%'") != 1 {
		t.Errorf("%d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
}

// A message is judged once, however often the follow-up is looked at afterwards.
func TestMessagesAreJudgedOnce(t *testing.T) {
	calls := func(s *scene) int { return s.count("select count(*) from ai_calls") }
	t.Run("beside the point", func(t *testing.T) {
		s := newScene(t, now)
		thread, matterID := s.asked("2026-12-16", "2026-12-18")
		away := s.received(thread, "2026-12-21", "I am out of the office.", dana, true)
		s.script(answer("automatic", away, "", "We are following up on the contract. Could you let us know its status?"))
		if r := s.run(today); len(r.Reminders) != 1 {
			t.Fatalf("first look: %+v", r)
		}
		before := calls(s)
		s.edits(matterID, "waiting for the attorney")
		if r := s.later(today); len(r.Reminders) != 1 || calls(s) != before || len(s.Mailbox.Drafts()) != 1 {
			t.Errorf("second look: %d AI calls more, report %+v", calls(s)-before, r)
		}
	})
	t.Run("an answer", func(t *testing.T) {
		s := newScene(t, now)
		thread, matterID := s.asked("2026-12-21")
		s.received(thread, "2026-12-22", "Attached is the contract.", para, true)
		if r := s.run(today); len(r.Responses) != 1 {
			t.Fatalf("first look: %+v", r)
		}
		before := calls(s)
		s.edits(matterID, "contract arrived, to be filed")
		if r := s.later(today); len(r.Responses) != 1 || calls(s) != before || len(r.Reminders) != 0 {
			t.Errorf("second look: %d AI calls more, report %+v", calls(s)-before, r)
		}
	})
}

// Mail that keeps arriving does not have the follow-up looked at each time at once.
func TestArrivingMailKeepsADistance(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	first := s.received(thread, "2026-12-23", "I am out of the office.", dana, true)
	s.script(answer("automatic", first, "", ""))
	s.arrives(thread, first)
	looks := s.Jobs(t, "followup_group", "completed")
	second := s.received(thread, "2026-12-23", "I am still out of the office.", dana, true)
	s.script(answer("automatic", second, "", ""))
	s.record(thread, second)
	s.WaitForJobs(t)
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
	if s.status(today) != "running" || s.count("select count(*) from follow_up_groups where status = 'waiting'") != 1 {
		t.Error("the second message was looked at at once")
	}
	s.Clock.Advance(2 * time.Minute)
	s.settle(today)
	if r := s.report(today); len(r.Reminders) != 1 || s.count("select count(*) from follow_up_groups where status = 'waiting'") != 0 {
		t.Errorf("after two minutes: %+v", r)
	}
	_ = looks
}
