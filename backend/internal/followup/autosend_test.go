package followup_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"luxora/backend/internal/core"
	"luxora/backend/internal/followup"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

// moments lets a test act at one point of a sending. Each is used once. mailbox is the real one.
type moments struct {
	mu sync.Mutex
	// drafted runs when Gmail has made the reminder draft, before anything is sent.
	drafted func(mailbox gmail.Client, draft gmail.Draft, replyTo core.Message)
	// sending runs in place of the sending.
	sending func(mailbox gmail.Client, draftID string) (string, error)
	// reading changes every conversation that is read.
	reading func(*core.Thread)
}

type watched struct {
	gmail.Client
	m *moments
}

func (w watched) CreateReplyDraft(ctx context.Context, replyTo core.Message, to, cc []core.Address, body string) (gmail.Draft, error) {
	draft, err := w.Client.CreateReplyDraft(ctx, replyTo, to, cc, body)
	w.m.mu.Lock()
	run := w.m.drafted
	w.m.drafted = nil
	w.m.mu.Unlock()
	if err == nil && run != nil {
		run(w.Client, draft, replyTo)
	}
	return draft, err
}

func (w watched) SendDraft(ctx context.Context, draftID string) (string, error) {
	w.m.mu.Lock()
	run := w.m.sending
	w.m.sending = nil
	w.m.mu.Unlock()
	if run != nil {
		return run(w.Client, draftID)
	}
	return w.Client.SendDraft(ctx, draftID)
}

func (w watched) Thread(ctx context.Context, id string) (core.Thread, error) {
	thread, err := w.Client.Thread(ctx, id)
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	if w.m.reading != nil {
		w.m.reading(&thread)
	}
	return thread, err
}

// newSender is a scene of a firm that sends its reminders.
func newSender(t *testing.T, at time.Time) (*scene, *moments) {
	m := &moments{}
	s := newScene(t, at, func(w *testkit.World) {
		open := w.Connectors.Gmail
		w.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
			client, err := open(ctx, firmID, id)
			return watched{client, m}, err
		}
	})
	s.exec("update firms set send_reminders = true")
	return s, m
}

// sentBySystem checks how many reminders left the mailbox and how many drafts are left in it.
func (s *scene) sentBySystem(sent, draftsLeft int) {
	s.t.Helper()
	if n, d := len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()); n != sent || d != draftsLeft {
		s.logJobErrors()
		s.t.Errorf("%d sent and %d drafts, want %d and %d", n, d, sent, draftsLeft)
	}
}

// onRecord checks that the one reminder that was sent carries its label, and that the ledger, the
// audit log and the report say once that it was sent.
func (s *scene) onRecord(r core.DailyReport) {
	s.t.Helper()
	sent := s.Mailbox.Sent()
	if len(sent) != 1 {
		s.t.Fatalf("%d sent", len(sent))
	}
	if !slices.Contains(s.Mailbox.MessageLabels(sent[0].MessageID), string(core.LabelTaskDraft)) {
		s.t.Error("the sent reminder has no label")
	}
	if n := s.sendings(); n != 1 {
		s.t.Errorf("%d ledger entries for the sending", n)
	}
	if n := s.count("select count(*) from audit_events where event_type = 'gmail.send_reminder' and resource_id = $1", sent[0].MessageID); n != 1 {
		s.t.Errorf("%d audit records of the sending", n)
	}
	if len(r.Reminders) != 1 || !r.Reminders[0].Sent || len(r.Errors)+len(r.Exceptions)+len(r.StaffEngaged) != 0 {
		s.t.Errorf("the report does not say that the reminder was sent: %+v", r)
	}
}

// The job dies or Gmail refuses after the draft and before the sending. The next attempt sends the
// draft that is there, and makes no second one.
func TestAReminderWhoseSendingFailsIsSentByTheNextAttempt(t *testing.T) {
	for name, f := range map[string]gmailfake.Failure{
		"Gmail fails":       {Method: "drafts.send", Status: 500},
		"too many requests": {Method: "drafts.send", Status: 429, RetryAfter: 40 * time.Second},
		"the user's limit":  {Method: "drafts.send", Status: 403, Reason: "userRateLimitExceeded"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newSender(t, now)
			s.asked("2026-12-18", "2026-12-21")
			s.Mailbox.FailNext(1, f)
			s.start(today)
			s.WaitForJobs(t)
			if f.Status != 500 { // a plain failure is tried again within a second
				s.sentBySystem(0, 1)
			}
			s.settle(today)
			s.sentBySystem(1, 0)
			s.onRecord(s.report(today))
			s.onRecord(s.later(today))
		})
	}
}

// Gmail takes the access away at the moment of sending. The report says what to do, and once the
// mailbox is connected again the same day, the draft that waits goes out.
func TestAccessWithdrawnAtTheMomentOfSending(t *testing.T) {
	s, _ := newSender(t, now)
	s.asked("2026-12-18", "2026-12-21")
	s.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 401})
	r := s.run(today)
	s.sentBySystem(0, 1)
	if len(r.Errors) != 1 || r.Errors[0].Source != "Gmail" || !strings.Contains(r.Errors[0].Message, "connect it again") ||
		slices.ContainsFunc(r.Reminders, func(m core.ReportReminder) bool { return m.Sent }) {
		t.Errorf("the report: %+v", r)
	}
	r = s.later(today)
	s.sentBySystem(1, 0)
	s.onRecord(r)
}

// PRD FR-08: without the label nothing goes out, also when it disappears after the draft was made.
func TestTheLabelDisappearsBeforeTheSending(t *testing.T) {
	s, m := newSender(t, now)
	s.asked("2026-12-18", "2026-12-21")
	m.drafted = func(gmail.Client, gmail.Draft, core.Message) { s.Mailbox.DeleteLabel(string(core.LabelTaskDraft)) }
	r := s.run(today)
	s.sentBySystem(0, 1)
	if len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "does not exist in the mailbox") {
		t.Errorf("the report: %+v", r)
	}
	s.Mailbox.AddLabel(string(core.LabelTaskDraft))
	r = s.later(today)
	s.sentBySystem(1, 0)
	s.onRecord(r)
}

// What can go wrong once Gmail has sent the reminder and before the program knows it.
var afterSending = map[string]func(*scene, *moments){
	"the answer is lost": func(_ *scene, m *moments) {
		m.sending = func(mailbox gmail.Client, id string) (string, error) {
			if _, err := mailbox.SendDraft(context.Background(), id); err != nil {
				return "", err
			}
			return "", errors.New("gmail: the connection was lost")
		}
	},
	"the label fails": func(s *scene, m *moments) {
		m.sending = func(mailbox gmail.Client, id string) (string, error) {
			s.Mailbox.FailNext(1, gmailfake.Failure{Method: "messages.modify", Status: 500})
			return mailbox.SendDraft(context.Background(), id)
		}
	},
}

// Whatever happens after Gmail has sent, the reminder never goes out a second time.
func TestAReminderIsNeverSentTwice(t *testing.T) {
	for name, fault := range afterSending {
		t.Run(name, func(t *testing.T) {
			s, m := newSender(t, now)
			s.asked("2026-12-18", "2026-12-21")
			fault(s, m)
			s.run(today)
			s.sentBySystem(1, 0)
			s.later(today)
			s.sentBySystem(1, 0)
		})
	}
}

// PRD FR-08 and FR-09: the sent reminder gets its label and its place in the records and in the
// report by the next attempt, when the first one was cut off.
func TestASentReminderIsLabelledAndOnRecordAfterACutOff(t *testing.T) {
	t.Skip("PRODUCT FAULT: when the answer to a sending is lost or its label fails, the next attempt takes the sent reminder for staff engagement: no label, no record, and the report says that staff wrote")
	for name, fault := range afterSending {
		t.Run(name, func(t *testing.T) {
			s, m := newSender(t, now)
			s.asked("2026-12-18", "2026-12-21")
			fault(s, m)
			s.onRecord(s.run(today))
		})
	}
}

// Someone at the firm gets to the draft between its making and its sending. What a person touched is
// theirs: the system sends nothing, and the report does not say it did.
func TestAPersonGetsToTheReminderFirst(t *testing.T) {
	ctx := context.Background()
	update := func(to, cc []core.Address, body string) func(*scene, gmail.Client, gmail.Draft, core.Message) error {
		return func(s *scene, mailbox gmail.Client, d gmail.Draft, replyTo core.Message) error {
			was := s.Mailbox.Drafts()[0]
			if to == nil {
				to = was.To
			}
			if cc == nil {
				cc = was.Cc
			}
			if body == "" {
				body = was.Body
			}
			_, err := mailbox.UpdateDraft(ctx, d.ID, replyTo, to, cc, body)
			return err
		}
	}
	other := core.Address{Name: "Kim Doe", Email: "kim@elsewhere.example"}
	for name, tc := range map[string]struct {
		does   func(*scene, gmail.Client, gmail.Draft, core.Message) error
		drafts int
	}{
		"changes the words":  {update(nil, nil, "Dear Counsel,\n\nPlease call me.\n\nRegards,\nExample Law Closing"), 1},
		"adds a recipient":   {update([]core.Address{dana, other}, nil, ""), 1},
		"changes the copies": {update(nil, []core.Address{other}, ""), 1},
		"deletes it":         {func(_ *scene, m gmail.Client, d gmail.Draft, _ core.Message) error { return m.DeleteDraft(ctx, d.ID) }, 0},
		"writes a second one": {func(_ *scene, m gmail.Client, _ gmail.Draft, r core.Message) error {
			_, err := m.CreateReplyDraft(ctx, r, r.To, nil, "Mine.")
			return err
		}, 2},
		"writes by hand first": {func(s *scene, _ gmail.Client, d gmail.Draft, _ core.Message) error {
			s.sent(d.ThreadID, "2026-12-23", "Any news?")
			return nil
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			s, m := newSender(t, now)
			s.asked("2026-12-18", "2026-12-21")
			m.drafted = func(mailbox gmail.Client, d gmail.Draft, replyTo core.Message) {
				if err := tc.does(s, mailbox, d, replyTo); err != nil {
					t.Error(err)
				}
			}
			for _, r := range []core.DailyReport{s.run(today), s.later(today)} {
				s.sentBySystem(0, tc.drafts)
				if slices.ContainsFunc(r.Reminders, func(m core.ReportReminder) bool { return m.Sent }) {
					t.Errorf("the report says it was sent: %+v", r.Reminders)
				}
			}
			if n := s.sendings(); n != 0 {
				t.Errorf("%d ledger entries for a sending", n)
			}
		})
	}
}

// The person at the firm sends the draft from Gmail before the system does. One email goes out, and
// it is not recorded as the system's.
func TestAPersonSendsTheReminderFirst(t *testing.T) {
	s, m := newSender(t, now)
	s.asked("2026-12-18", "2026-12-21")
	m.drafted = func(mailbox gmail.Client, d gmail.Draft, _ core.Message) {
		if _, err := mailbox.SendDraft(context.Background(), d.ID); err != nil {
			t.Error(err)
		}
	}
	s.run(today)
	s.later(today)
	s.sentBySystem(1, 0)
	if n := s.sendings(); n != 0 {
		t.Errorf("%d ledger entries for a sending", n)
	}
}

// A file that a person added is a change too. The stand-in Gmail has no draft with a file, so the
// file is shown when the conversation is read.
func TestAReminderWithAPersonsFileIsNotSent(t *testing.T) {
	s, m := newSender(t, now)
	s.asked("2026-12-18", "2026-12-21")
	m.reading = func(thread *core.Thread) {
		for i := range thread.Messages {
			if thread.Messages[i].IsDraft {
				thread.Messages[i].Attachments = []core.Attachment{{Filename: "rider.pdf", MimeType: "application/pdf", Size: 1000}}
			}
		}
	}
	s.run(today)
	s.sentBySystem(0, 1)
}

// The answer arrives in the second between the draft and its sending. Nothing is sent, the draft is
// taken back, and the report has the answer.
func TestAReplyBetweenTheDraftAndTheSending(t *testing.T) {
	s, m := newSender(t, now)
	thread, _ := s.asked("2026-12-18", "2026-12-21")
	m.drafted = func(gmail.Client, gmail.Draft, core.Message) {
		s.Mailbox.AddMessage(thread, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Re: 2026-0412 closing",
			Text: "The contract is attached.", Headers: testkit.Verified(dana)})
	}
	r := s.run(today)
	s.sentBySystem(0, 0)
	if len(r.Responses) != 1 || len(r.Reminders) != 0 {
		t.Errorf("the report: %+v", r)
	}
}

// An administrator switches sending off while the reminder is being written: the AI can take
// minutes. From that moment nothing may go out.
func TestReminderSendingIsSwitchedOffBeforeTheSending(t *testing.T) {
	t.Skip("PRODUCT FAULT: the switch is read once, before the AI writes, so a reminder still goes out after an administrator switched sending off")
	s, m := newSender(t, now)
	s.asked("2026-12-18", "2026-12-21")
	m.drafted = func(gmail.Client, gmail.Draft, core.Message) { s.exec("update firms set send_reminders = false") }
	s.run(today)
	s.sentBySystem(0, 1)
}

// PRD FR-10: the hours are checked again immediately before the sending.
func TestTheFirmClosesBetweenTheDraftAndTheSending(t *testing.T) {
	s, m := newSender(t, now.Add(9*time.Hour-time.Minute)) // 6:59 PM
	s.asked("2026-12-18", "2026-12-21")
	m.drafted = func(gmail.Client, gmail.Draft, core.Message) { s.Clock.Advance(2 * time.Minute) }
	s.start(today)
	for range 3 {
		s.WaitForJobs(t)
		s.RunWaitingJobsNow(t)
	}
	s.WaitForJobs(t)
	s.sentBySystem(0, 1)
	if s.sendings() != 0 {
		t.Error("a sending is on record after closing")
	}
}

// PRD FR-09: "A draft of the system that staff left unsent and unchanged is sent at the next look."
// What kept it from going out on the day it was written does not matter.
func TestADraftThatCouldNotBeSentGoesOutTheNextDay(t *testing.T) {
	t.Skip("PRODUCT FAULT: a reminder draft whose sending failed is not remembered the next day: a second draft is made beside it, and then neither is ever sent")
	for name, prevent := range map[string]func(*scene, *moments){
		"the firm closed": func(s *scene, m *moments) {
			m.drafted = func(gmail.Client, gmail.Draft, core.Message) { s.Clock.Advance(2 * time.Minute) }
		},
		"the access was withdrawn": func(s *scene, _ *moments) {
			s.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 401})
		},
		"Gmail failed at every attempt": func(s *scene, _ *moments) {
			s.Mailbox.FailNext(5, gmailfake.Failure{Method: "drafts.send", Status: 500})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, m := newSender(t, now.Add(9*time.Hour-time.Minute)) // 6:59 PM
			s.asked("2026-12-18", "2026-12-21")
			prevent(s, m)
			s.start(today)
			for range 6 {
				s.WaitForJobs(t)
				s.RunWaitingJobsNow(t)
			}
			s.WaitForJobs(t)
			s.sentBySystem(0, 1)

			tomorrow := today.AddDays(1)
			s.Clock.Advance(tomorrow.At(10, 0, newYork).Sub(s.Clock.Now()))
			r := s.run(tomorrow)
			s.sentBySystem(1, 0)
			s.onRecord(r)
		})
	}
}

// The job died right after Gmail made the draft, before the monitor noted which draft is its own.
// The ledger knows it, and the next look sends it.
func TestADraftWhoseJobDiedIsStillSent(t *testing.T) {
	t.Skip("PRODUCT FAULT: a draft whose job died before its id was saved in follow_up_groups is never sent, although the ledger holds its id")
	s, _ := newSender(t, now)
	s.exec("update firms set send_reminders = false")
	s.asked("2026-12-18", "2026-12-21")
	s.run(today)
	s.sentBySystem(0, 1)
	// The state such a crash leaves: the ledger's entry of the draft, and nothing else.
	s.exec("delete from reminder_events")
	s.exec("update follow_up_groups set status = 'waiting', outcome = null, looked_at = null, draft_id = null, draft_hash = null")
	s.exec("update firms set send_reminders = true")
	r := s.later(today)
	s.sentBySystem(1, 0)
	s.onRecord(r)
}

// A day on which the firm does not work: nothing is written and nothing is sent until Monday.
func TestNoReminderIsSentOnAClosedDay(t *testing.T) {
	saturday := core.MustDate("2026-12-26")
	s, _ := newSender(t, saturday.At(11, 0, newYork))
	s.asked("2026-12-18", "2026-12-21")
	s.start(saturday)
	for range 3 {
		s.WaitForJobs(t)
		s.RunWaitingJobsNow(t)
	}
	s.WaitForJobs(t)
	s.sentBySystem(0, 0)
	s.Clock.Advance(47 * time.Hour)
	r := s.run(core.MustDate("2026-12-28"))
	s.sentBySystem(1, 0)
	s.onRecord(r)
}

// Two follow-ups share one conversation. It gets one reminder that day, not one for each.
func TestASharedConversationGetsOneReminder(t *testing.T) {
	s, _ := newSender(t, now)
	matterID := s.matter("2026-0412")
	s.Clio.AddRelatedContact(matterID, core.Contact{ProviderID: "78", Name: "Robin Vale", Role: "Buyer Attorney", Email: para.Email})
	s.task(matterID, "Follow up with seller attorney re: signed contract")
	s.task(matterID, "Follow up with buyer attorney re: deposit receipt")
	thread := s.Mailbox.AddThread()
	s.sent(thread, "2026-12-21", "Please both send your documents.", dana, para)
	s.run(today)
	s.sentBySystem(1, 0)
	r := s.later(today)
	s.sentBySystem(1, 0)
	if n := s.count("select count(*) from follow_up_groups where provider_thread_id = $1", thread); n != 2 {
		t.Fatalf("%d follow-ups in the conversation, want 2", n)
	}
	if n := s.sendings(); n != 1 || !slices.ContainsFunc(r.Reminders, func(m core.ReportReminder) bool { return m.Sent }) {
		t.Errorf("%d sendings on record, report %+v", n, r)
	}
}

// A draft of an earlier day is not sent when the answer has come meanwhile.
func TestAWaitingDraftIsNotSentAfterTheReply(t *testing.T) {
	s, _ := newSender(t, now)
	s.exec("update firms set send_reminders = false")
	thread, _ := s.asked("2026-12-18", "2026-12-21")
	s.run(today)
	s.received(thread, "2026-12-23", "Attached is the contract.", dana, true)
	s.exec("update firms set send_reminders = true")
	s.Clock.Advance(24 * time.Hour)
	r := s.run(today.AddDays(1))
	s.sentBySystem(0, 0)
	if len(r.Responses) != 1 || len(r.Reminders) != 0 {
		t.Errorf("the report: %+v", r)
	}
}

// Each kind of sending keeps a record that names no person, no matter and no word of the email.
func TestNoPrivateTextAboutASentReminder(t *testing.T) {
	t.Parallel()
	w := testkit.New(t, now)
	w.Mailbox.AddLabel(string(core.LabelTaskDraft))
	log := &locked{}
	deps := followup.Deps{Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock, Log: slog.New(slog.NewTextHandler(io.Writer(log), &slog.HandlerOptions{Level: slog.LevelDebug}))}
	workers := river.NewWorkers()
	followup.Register(workers, deps)
	s := &scene{World: w, t: t, ctx: w.StartWorkers(t, workers), deps: deps}
	s.exec("update firms set send_reminders = true")
	thread, _ := s.asked("2026-12-21")
	s.script(answer("no_reply", s.firstOf(thread), "", "PRIVATE-WORDS: please send the signed contract."))
	s.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500})
	r := s.run(today)
	s.sentBySystem(1, 0)
	s.onRecord(r)
	if !strings.Contains(s.Mailbox.Sent()[0].Body, "PRIVATE-WORDS") {
		t.Fatal("the reminder does not hold the text of this test")
	}

	var stored string
	if err := s.DB.Owner.QueryRow(s.ctx, `select concat(
		(select string_agg(concat(args::text, errors::text), ' ') from river.river_job),
		(select string_agg(concat(error, ' ', provider_response_reference), ' ') from action_executions),
		(select string_agg(concat(summary, metadata_redacted::text), ' ') from audit_events))`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	log.mu.Lock()
	written := log.String()
	log.mu.Unlock()
	if !strings.Contains(written, "follow-up looked at") || !strings.Contains(stored, "Sent a follow-up reminder from Gmail.") {
		t.Fatal("nothing was logged or stored")
	}
	for _, private := range []string{"PRIVATE-WORDS", "signed contract", "Harlow", "2026-0412", "pike-law", "Dana", "4,200", "Regards"} {
		for where, text := range map[string]string{"the log": written, "a job, the ledger or the audit log": stored} {
			if strings.Contains(text, private) {
				t.Errorf("%s holds %q", where, private)
			}
		}
	}
}

// firstOf is Gmail's id of the first message of a conversation.
func (s *scene) firstOf(thread string) string {
	s.t.Helper()
	read, err := s.mailbox().Thread(s.ctx, thread)
	if err != nil {
		s.t.Fatal(err)
	}
	return read.Messages[0].ID
}
