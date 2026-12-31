package review_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/review"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
	"luxora/backend/internal/testkit"
)

// newSender is a firm that sends its answers, with a doubtful answer that waits for a person: a draft
// in Gmail and its item, which names the email and carries the label as the reply workflow writes
// them. front puts something before the Gmail that the job uses.
func newSender(t *testing.T, now time.Time, front ...func(*scene, gmail.Client) gmail.Client) *scene {
	t.Helper()
	t.Parallel()
	return newProposal(t, now, func(s *scene, d *review.Deps) {
		ctx := context.Background()
		s.Mailbox.AddLabel("Email Replies")
		s.exec(t, "update integrations set send_answers = true")
		s.thread = s.Mailbox.AddThread()
		s.request = s.Mailbox.AddMessage(s.thread, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Survey",
			Text: "Which survey?", Headers: testkit.Verified(dana), SentAt: now.Add(-time.Hour)})
		read, err := s.gmail(t).Thread(ctx, s.thread)
		if err != nil {
			t.Fatal(err)
		}
		created, err := s.gmail(t).CreateReplyDraft(ctx, read.Messages[0], []core.Address{dana}, nil, draft)
		if err != nil {
			t.Fatal(err)
		}
		s.draftID = created.ID
		email := s.text(t, `insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, sender, received_at, processing_status)
			values ($1, $2, $3, $4, $5, now(), 'processed') returning id::text`, s.FirmID, s.MailboxID, s.request, s.thread, dana.Email)
		s.InFirm(t, func(tx pgx.Tx) (err error) {
			s.check, _, err = store.AddReviewItem(ctx, tx, store.ReviewItem{Kind: review.KindDraftCheck, Title: "A title", Reason: "A reason.",
				IntegrationID: s.MailboxID, ProviderThreadID: s.thread, EmailMessageID: email, GmailLabel: core.LabelEmailReplies,
				Payload: core.ReviewPayload{Draft: draft, GmailDraftID: s.draftID, ReplyToMessageID: s.request, DraftTo: []core.Address{dana}}})
			return err
		})
		open := d.Connectors.Gmail
		d.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
			client, err := open(ctx, firmID, id)
			for _, f := range front {
				client = f(s, client)
			}
			return client, err
		}
	})
}

// sentOnce checks that one email went out with this text, labelled, and is on record once, under
// the name of the person who approved it.
func (s *scene) sentOnce(t *testing.T, body string) {
	t.Helper()
	sent := s.Mailbox.Sent()
	if len(sent) != 1 || len(s.Mailbox.Drafts()) != 0 {
		t.Fatalf("%d sent, %d drafts left", len(sent), len(s.Mailbox.Drafts()))
	}
	m := sent[0]
	if m.Body != body || m.ThreadID != s.thread || !slices.Equal(m.To, []core.Address{dana}) || len(m.Cc) != 0 {
		t.Errorf("sent: %+v", m)
	}
	if !slices.Contains(s.Mailbox.MessageLabels(m.MessageID), "Email Replies") {
		t.Error("the sent message has no label")
	}
	if n := s.count(t, `select count(*) from action_executions e join approvals a on a.id = e.approval_id and a.review_item_id = e.review_item_id
		where e.action_type = 'gmail.send_answer' and e.execution_status = 'succeeded' and e.provider_response_reference = $1`, m.MessageID); n != 1 {
		t.Errorf("%d ledger entries of the sending", n)
	}
	if n := s.count(t, `select count(*) from audit_events where event_type = 'gmail.send_answer' and resource_id = $1 and actor_id = $2
		and summary = 'Sent the answer approved in ' || $3 || ' from Gmail.'`, m.MessageID, s.StaffID, s.check); n != 1 {
		t.Errorf("%d audit records of the sending", n)
	}
	if status, _ := s.item(t, s.check); status != "approved" {
		t.Errorf("the item is %s", status)
	}
	if n := s.count(t, "select count(*) from approvals where completed_at is null"); n != 0 {
		t.Error("the approval is still open")
	}
}

func (s *scene) notSent(t *testing.T, draftsLeft int) {
	t.Helper()
	if n, d := len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()); n != 0 || d != draftsLeft {
		t.Errorf("%d sent, %d drafts; want none sent and %d left", n, d, draftsLeft)
	}
	if n := s.count(t, "select count(*) from audit_events where event_type like 'gmail.send%'"); n != 0 {
		t.Errorf("%d records of a sending that did not happen", n)
	}
}

// nextRun lets what waits run now.
func (s *scene) nextRun(t *testing.T) {
	t.Helper()
	s.WaitForJobs(t)
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
}

func (s *scene) gmail(t *testing.T) gmail.Client {
	t.Helper()
	mailbox, err := s.Connectors.Gmail(context.Background(), s.FirmID, s.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	return mailbox
}

func (s *scene) personWrites(t *testing.T, cc []core.Address, body string) {
	t.Helper()
	thread, err := s.gmail(t).Thread(context.Background(), s.thread)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.gmail(t).UpdateDraft(context.Background(), s.draftID, thread.Messages[0], []core.Address{dana}, cc, body); err != nil {
		t.Fatal(err)
	}
}

// approvals are the two ways to approve: the text the person sends back, and what must go out.
var approvals = map[string]struct{ edit, body string }{
	"as it stands": {"", draft},
	"with edits":   {rewrite, rewrite},
}

// approve is a person who was told that approving sends the email, and who had the conversation on
// the screen as it was when the item was raised.
func (s *scene) approve(edit string) review.Decision {
	return review.Decision{Action: review.ActionApprove, Draft: edit, Sends: true, SeenMessageID: s.request}
}

// Many people press Approve at once, the job runs again, and a worker dies before it can close the
// approval: one email goes out.
func TestAnApprovedDraftIsSentOnce(t *testing.T) {
	for name, c := range approvals {
		t.Run(name, func(t *testing.T) {
			s := newSender(t, morning)
			var accepted, refused atomic.Int32
			var people sync.WaitGroup
			for range 8 {
				people.Go(func() {
					switch err := s.decide(s.check, s.approve(c.edit)); {
					case err == nil:
						accepted.Add(1)
					case errors.Is(err, review.ErrAlreadyDecided):
						refused.Add(1)
					default:
						t.Error(err)
					}
				})
			}
			people.Wait()
			s.WaitForJobs(t)
			if accepted.Load() != 1 || refused.Load() != 7 {
				t.Errorf("%d accepted, %d refused", accepted.Load(), refused.Load())
			}
			s.sentOnce(t, c.body)
			s.runAgain(t)
			s.exec(t, "update approvals set completed_at = null")
			s.runAgain(t)
			s.sentOnce(t, c.body)
		})
	}
}

// The switch for reminders is not the switch for answers, and with both off an approval changes the
// draft at most.
func TestAnApprovalSendsOnlyWhenAnswersAreOn(t *testing.T) {
	for name, setting := range map[string]string{"both off": "send_answers = false", "only reminders": "send_answers = false, send_reminders = true"} {
		for how, c := range approvals {
			t.Run(name+", "+how, func(t *testing.T) {
				s := newSender(t, morning)
				s.exec(t, "update integrations set "+setting)
				s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: c.edit})
				s.WaitForJobs(t)
				s.notSent(t, 1)
				if b := s.Mailbox.Drafts()[0].Body; b != c.body {
					t.Errorf("the draft reads %q", b)
				}
			})
		}
	}
}

// PRD FR-10: an approval given after closing is carried out at the next opening, on a Monday when it
// was given on a Friday.
func TestAnApprovalAfterClosingIsSentAtTheNextOpening(t *testing.T) {
	for name, c := range map[string]struct{ approved, asleep, opens string }{
		"overnight":        {"2026-12-23 19:00", "2026-12-24 08:59", "2026-12-24 09:00"},
		"over the weekend": {"2026-12-18 19:00", "2026-12-20 12:00", "2026-12-21 09:00"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t, at(t, c.approved))
			s.mustDecide(t, s.check, s.approve(""))
			s.nextRun(t)
			s.Clock.Advance(at(t, c.asleep).Sub(s.Clock.Now()))
			s.nextRun(t)
			s.notSent(t, 1)
			s.Clock.Advance(at(t, c.opens).Sub(s.Clock.Now()))
			s.nextRun(t)
			s.sentOnce(t, draft)
		})
	}
}

// slowUpdate is a mailbox in which something happens right after the edited text was written.
type slowUpdate struct {
	gmail.Client
	then func()
}

func (m slowUpdate) UpdateDraft(ctx context.Context, id string, replyTo core.Message, to, cc []core.Address, body string) (gmail.Draft, error) {
	d, err := m.Client.UpdateDraft(ctx, id, replyTo, to, cc, body)
	m.then()
	return d, err
}

// The firm closes between the edit and the sending. The edit stays, and the email goes out in the
// morning.
func TestTheFirmClosesBetweenTheEditAndTheSending(t *testing.T) {
	s := newSender(t, at(t, "2026-12-23 18:59"), func(s *scene, m gmail.Client) gmail.Client {
		return slowUpdate{m, func() { s.Clock.Advance(2 * time.Minute) }}
	})
	s.mustDecide(t, s.check, s.approve(rewrite))
	s.nextRun(t)
	s.notSent(t, 1)
	if b := s.Mailbox.Drafts()[0].Body; b != rewrite {
		t.Errorf("the draft reads %q", b)
	}
	s.Clock.Advance(14 * time.Hour)
	s.nextRun(t)
	s.sentOnce(t, rewrite)
}

// The job dies or Gmail refuses at any request between the approval and the end. The next attempt
// goes on where it stopped: one edit, one email.
func TestAnApprovalThatIsCutOffIsFinishedByTheNextAttempt(t *testing.T) {
	for name, f := range map[string]gmailfake.Failure{
		"the conversation cannot be read": {Method: "threads.get", Status: 500},
		"the edit fails":                  {Method: "drafts.update", Status: 500},
		"before the sending":              {Method: "drafts.send", Status: 500},
		"too many requests":               {Method: "drafts.send", Status: 429, RetryAfter: 10 * time.Minute},
		"the access is withdrawn":         {Method: "drafts.send", Status: 401},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t, morning)
			s.Mailbox.FailNext(1, f)
			s.mustDecide(t, s.check, s.approve(rewrite))
			if f.Status == 429 {
				s.WaitForJobs(t)
				s.notSent(t, 1)
				if wait := s.waitsFor(t); wait != 10*time.Minute {
					t.Errorf("it waits %s, want the 10 minutes Gmail asked for", wait)
				}
			}
			s.nextRun(t)
			s.sentOnce(t, rewrite)
			if n := s.count(t, "select count(*) from audit_events where event_type = 'gmail.update_draft'"); n != 1 {
				t.Errorf("%d records of the edit", n)
			}
			s.runAgain(t)
			s.sentOnce(t, rewrite)
		})
	}
}

// PRD FR-08: without its label the email does not go out. The job fails until an administrator has
// made the label, and is on the failed-jobs screen by then.
func TestAnApprovedDraftWaitsForTheLabel(t *testing.T) {
	s := newSender(t, morning)
	s.Mailbox.DeleteLabel("Email Replies")
	s.mustDecide(t, s.check, s.approve(""))
	for range 6 {
		s.nextRun(t)
	}
	s.notSent(t, 1)
	if s.Jobs(t, job, "discarded") != 1 {
		t.Error("the job is not among the failed jobs")
	}
	s.Mailbox.AddLabel("Email Replies")
	s.runAgain(t)
	s.sentOnce(t, draft)
}

// What happened in the conversation while the approval waited for the opening.
func TestWhatChangedBeforeAnApprovedDraftIsSent(t *testing.T) {
	ctx := context.Background()
	message := func(m gmailfake.Message) func(*testing.T, *scene) {
		return func(t *testing.T, s *scene) { s.Mailbox.AddMessage(s.thread, m) }
	}
	for name, c := range map[string]struct {
		change         func(t *testing.T, s *scene)
		status, reason string
		drafts         int
	}{
		"another email arrived": {message(gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Survey", Text: "Found it.", Headers: testkit.Verified(dana)}),
			"pending", "A message arrived in the conversation after you looked at it, so nothing was sent.", 1},
		"staff answered by hand": {message(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Survey", Text: "The new one.", Labels: []string{"SENT"}}),
			"pending", "A message arrived in the conversation after you looked at it, so nothing was sent.", 1},
		"the draft was changed": {func(t *testing.T, s *scene) { s.personWrites(t, nil, "My own words.") },
			"superseded", "The draft was changed in Gmail", 1},
		"the draft was deleted": {func(t *testing.T, s *scene) {
			if err := s.gmail(t).DeleteDraft(ctx, s.draftID); err != nil {
				t.Fatal(err)
			}
		}, "superseded", "The draft is no longer in Gmail: it was sent or deleted.", 0},
		"the approver has left": {func(t *testing.T, s *scene) { s.exec(t, "update users set role = 'none' where id = $1", s.StaffID) },
			"pending", "The person who approved this may no longer approve, so nothing was done.", 1},
		"the email was deleted": {func(t *testing.T, s *scene) {
			s.exec(t, `update review_items set payload = jsonb_set(payload, '{replyToMessageId}', '"ffff"') where kind = 'draft_check'`)
		}, "superseded", "The message this draft replies to is no longer in Gmail, so nothing was sent.", 1},
		"the conversation was deleted": {func(t *testing.T, s *scene) {
			s.exec(t, "update review_items set provider_thread_id = 'ffff' where kind = 'draft_check'")
		}, "superseded", "The conversation is no longer in Gmail, so nothing was sent.", 1},
	} {
		for how, a := range approvals {
			t.Run(name+", "+how, func(t *testing.T) {
				s := newSender(t, evening)
				s.mustDecide(t, s.check, s.approve(a.edit))
				s.WaitForJobs(t)
				s.Clock.Advance(13 * time.Hour)
				c.change(t, s)
				s.nextRun(t)
				s.notSent(t, c.drafts)
				if status, reason := s.item(t, s.check); status != c.status || !strings.HasPrefix(reason, c.reason) {
					t.Errorf("%s: %q, want %s with %q", status, reason, c.status, c.reason)
				}
				if n := s.count(t, "select count(*) from audit_events where event_type = 'gmail.update_draft'"); n != 0 {
					t.Error("the draft was edited")
				}
			})
		}
	}
}

// A person sent the approved draft from Gmail during the night. It is not sent again.
func TestAnApprovedDraftThatAPersonSent(t *testing.T) {
	s := newSender(t, evening)
	s.mustDecide(t, s.check, s.approve(""))
	s.WaitForJobs(t)
	if _, err := s.gmail(t).SendDraft(context.Background(), s.draftID); err != nil {
		t.Fatal(err)
	}
	s.Clock.Advance(13 * time.Hour)
	s.nextRun(t)
	if n := len(s.Mailbox.Sent()); n != 1 {
		t.Errorf("%d sent", n)
	}
	if status, _ := s.item(t, s.check); status != "superseded" || s.count(t, "select count(*) from audit_events where event_type like 'gmail.send%'") != 0 {
		t.Errorf("the item is %s, and the sending is on record as the system's", status)
	}
}

// A change to the draft in the moment between the edit and the sending: it is the person's again.
func TestADraftChangedBetweenTheEditAndTheSending(t *testing.T) {
	s := newSender(t, morning, func(s *scene, m gmail.Client) gmail.Client {
		return slowUpdate{m, func() { s.personWrites(t, nil, "My own words.") }}
	})
	s.mustDecide(t, s.check, s.approve(rewrite))
	s.nextRun(t)
	s.notSent(t, 1)
	if status, reason := s.item(t, s.check); status != "superseded" || !strings.HasPrefix(reason, "The draft was changed, sent or deleted in Gmail after it was approved, so nothing was sent.") {
		t.Errorf("%s: %q", status, reason)
	}
}

// PRD FR-09: what a person changed is left to that person. A blind copy and a file do not show in the
// words, nor in the recipients that the screen names, and the item is closed.
func TestAnApprovedDraftWithSomethingAddedIsNotSent(t *testing.T) {
	for name, change := range map[string]func(s *scene){
		"a blind copy": func(s *scene) { s.Mailbox.ChangeDraft(s.draftID, map[string]string{"Bcc": "<robin@vale.example>"}) },
		"a copy":       func(s *scene) { s.Mailbox.ChangeDraft(s.draftID, map[string]string{"Cc": "<robin@vale.example>"}) },
		"a file": func(s *scene) {
			s.Mailbox.ChangeDraft(s.draftID, nil, core.Attachment{Filename: "deed.pdf", MimeType: "application/pdf", Size: 900})
		},
	} {
		for how, a := range approvals {
			t.Run(name+", "+how, func(t *testing.T) {
				s := newSender(t, morning)
				change(s)
				s.mustDecide(t, s.check, s.approve(a.edit))
				s.nextRun(t)
				s.notSent(t, 1)
				if status, reason := s.item(t, s.check); status != "superseded" || !strings.HasPrefix(reason, "The draft was changed in Gmail") {
					t.Errorf("%s: %q", status, reason)
				}
				if s.Mailbox.Drafts()[0].Body != draft {
					t.Error("a person's draft was overwritten")
				}
			})
		}
	}
}

// An administrator switches sending off after the approval and before the morning. Nothing is sent,
// the draft stays as it was, and the item comes back for another decision.
func TestSendingIsSwitchedOffAfterTheApproval(t *testing.T) {
	for how, c := range approvals {
		t.Run(how, func(t *testing.T) {
			s := newSender(t, evening)
			s.mustDecide(t, s.check, s.approve(c.edit))
			s.WaitForJobs(t)
			s.exec(t, "update integrations set send_answers = false")
			s.Clock.Advance(13 * time.Hour)
			s.nextRun(t)
			s.notSent(t, 1)
			if b := s.Mailbox.Drafts()[0].Body; b != draft {
				t.Errorf("the draft reads %q", b)
			}
			if status, reason := s.item(t, s.check); status != "pending" || !strings.HasPrefix(reason, "Automatic sending was switched off after this was approved") {
				t.Errorf("%s: %q", status, reason)
			}
		})
	}
}

// Sending is switched off in the moment between the edit and the sending.
func TestSendingIsSwitchedOffBetweenTheEditAndTheSending(t *testing.T) {
	s := newSender(t, morning, func(s *scene, m gmail.Client) gmail.Client {
		return slowUpdate{m, func() { s.exec(t, "update integrations set send_answers = false") }}
	})
	s.mustDecide(t, s.check, s.approve(rewrite))
	s.nextRun(t)
	s.notSent(t, 1)
	if status, reason := s.item(t, s.check); status != "pending" || !strings.HasPrefix(reason, "Automatic sending was switched off after this was approved") {
		t.Errorf("%s: %q", status, reason)
	}
}

// The firm's hours are shortened in Settings between the edit and the sending. The job still knows the
// old ones, and the sending reads the new ones: nothing goes out, and it does at the next opening.
func TestTheHoursAreShortenedBetweenTheEditAndTheSending(t *testing.T) {
	s := newSender(t, morning, func(s *scene, m gmail.Client) gmail.Client {
		return slowUpdate{m, func() { s.exec(t, "update firms set opens_at = '14:00'") }}
	})
	s.mustDecide(t, s.check, s.approve(rewrite))
	s.nextRun(t)
	s.notSent(t, 1)
	if status, _ := s.item(t, s.check); status != "approved" || s.count(t, "select count(*) from approvals where completed_at is null") != 1 {
		t.Errorf("the item is %s, or its approval was closed without the sending", status)
	}
	s.Clock.Advance(5 * time.Hour)
	s.nextRun(t)
	s.sentOnce(t, rewrite)
}

// The approval sends under the key of the answer itself, which the job that wrote the draft uses
// too. With a key of its own the same answer could go out once more.
func TestAnApprovalUsesTheKeyOfTheAnswer(t *testing.T) {
	s := newSender(t, morning)
	s.mustDecide(t, s.check, s.approve(""))
	s.nextRun(t)
	s.sentOnce(t, draft)
	thread, err := s.gmail(t).Thread(context.Background(), s.thread)
	if err != nil {
		t.Fatal(err)
	}
	key, err := rules.AnswerSendKey(s.FirmID, thread.Messages[0].MessageIDHeader)
	if err != nil {
		t.Fatal(err)
	}
	if thread.Messages[0].ID != s.request || s.count(t, "select count(*) from action_executions where action_type = 'gmail.send_answer' and idempotency_key = $1", key) != 1 {
		t.Error("the sending has another key")
	}
}

// A person decides about what was on their screen. An approval that names another message than the
// newest one, or a message of nowhere, sends nothing, although nothing has come since the decision.
func TestAnApprovalNamesTheNewestMessage(t *testing.T) {
	for name, seen := range map[string]func(s *scene) string{
		"an older message": func(s *scene) string {
			old := s.request
			s.Mailbox.AddMessage(s.thread, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Survey", Text: "Found it.", Headers: testkit.Verified(dana), SentAt: s.Clock.Now().Add(-time.Minute)})
			return old
		},
		"a message of nowhere": func(*scene) string { return "ffff" },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t, morning)
			d := s.approve("")
			d.SeenMessageID = seen(s)
			s.mustDecide(t, s.check, d)
			s.nextRun(t)
			s.notSent(t, 1)
			if status, _ := s.item(t, s.check); status != "pending" {
				t.Errorf("the item is %s", status)
			}
		})
	}
}

// afterSending is a mailbox in which something fails once Gmail has sent the email.
type afterSending struct {
	gmail.Client
	then func() error
}

func (m afterSending) SendDraft(ctx context.Context, id string) (string, error) {
	sent, err := m.Client.SendDraft(ctx, id)
	if err == nil {
		err = m.then()
	}
	return sent, err
}

func behind(how func(*scene) error) func(*scene, gmail.Client) gmail.Client {
	return func(s *scene, m gmail.Client) gmail.Client {
		return afterSending{m, func() error { return how(s) }}
	}
}

// PRD FR-08 and FR-09: Gmail sent the approved email and its answer was lost. The next attempt labels
// it and writes down that it was sent, and who approved it. It never goes out a second time.
func TestAnApprovedEmailIsOnRecordAfterALostAnswer(t *testing.T) {
	s := newSender(t, morning, behind(func(*scene) error { return errors.New("gmail: the connection was lost") }))
	s.mustDecide(t, s.check, s.approve(""))
	s.nextRun(t)
	s.sentOnce(t, draft)
	s.runAgain(t)
	s.exec(t, "update approvals set completed_at = null")
	s.runAgain(t)
	s.sentOnce(t, draft)
}

// The same failure, and what holds today: the email does not go out again, and is on record once.
func TestAnApprovedEmailIsNotSentAgainAfterTheLabelFailed(t *testing.T) {
	s := newSender(t, morning, behind(func(s *scene) error {
		s.Mailbox.FailNext(1, gmailfake.Failure{Method: "messages.modify", Status: 500})
		return nil
	}))
	s.mustDecide(t, s.check, s.approve(""))
	s.nextRun(t)
	s.runAgain(t)
	if n, d := len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()); n != 1 || d != 0 {
		t.Errorf("%d sent, %d drafts", n, d)
	}
	if n := s.count(t, "select count(*) from audit_events where event_type = 'gmail.send_answer'"); n != 1 {
		t.Errorf("%d audit records of the sending", n)
	}
}

// PRD FR-08: every sent message is labelled. The label call failed right after the sending, and the
// next attempt has to catch up with it.
func TestAnApprovedEmailIsLabelledAfterTheLabelFailed(t *testing.T) {
	s := newSender(t, morning, behind(func(s *scene) error {
		s.Mailbox.FailNext(1, gmailfake.Failure{Method: "messages.modify", Status: 500})
		return nil
	}))
	s.mustDecide(t, s.check, s.approve(""))
	s.nextRun(t)
	s.sentOnce(t, draft)
	s.runAgain(t)
	s.exec(t, "update approvals set completed_at = null")
	s.runAgain(t)
	s.sentOnce(t, draft)
}

// Without a conversation or the email it answers, a draft cannot be sent from the review queue. The
// person is told at once, and the item goes on waiting.
func TestAnItemWithoutAConversationCannotBeSent(t *testing.T) {
	for name, change := range map[string]string{
		"no conversation":    "provider_thread_id = null",
		"no mailbox":         "integration_id = null",
		"no email to answer": "payload = payload - 'replyToMessageId'",
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t, morning)
			s.exec(t, "update review_items set "+change+" where kind = 'draft_check'")
			var wrong *review.InvalidError
			if err := s.decide(s.check, s.approve("")); !errors.As(err, &wrong) || !strings.Contains(wrong.Message, "cannot be sent from here") {
				t.Errorf("the person is told %v", err)
			}
			s.WaitForJobs(t)
			s.notSent(t, 1)
			if status, _ := s.item(t, s.check); status != "pending" {
				t.Errorf("the item is %s", status)
			}
		})
	}
}

// An item without a label would go out without it. It is not sent.
func TestAnItemWithoutALabelIsNotSent(t *testing.T) {
	s := newSender(t, morning)
	s.exec(t, "update review_items set gmail_label = null where kind = 'draft_check'")
	s.mustDecide(t, s.check, s.approve(""))
	for range 6 {
		s.nextRun(t)
	}
	s.notSent(t, 1)
	if s.Jobs(t, job, "discarded") != 1 {
		t.Error("the job is not among the failed jobs")
	}
}

// Rejecting removes the draft and sends nothing, with sending on as well.
func TestARejectedDraftIsNotSent(t *testing.T) {
	s := newSender(t, morning)
	s.mustDecide(t, s.check, review.Decision{Action: review.ActionReject})
	s.nextRun(t)
	s.notSent(t, 0)
}

// The audit log says what the person decided: that the email is to be sent. Neither the text nor the
// edit is in the records.
func TestTheRecordsOfAnApprovedSending(t *testing.T) {
	for how, summary := range map[string]string{"as it stands": "Approved an email draft, to be sent.", "with edits": "Approved an email draft after editing it, to be sent."} {
		t.Run(how, func(t *testing.T) {
			s := newSender(t, morning)
			s.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500})
			s.mustDecide(t, s.check, s.approve(approvals[how].edit))
			s.nextRun(t)
			s.sentOnce(t, approvals[how].body)
			if n := s.count(t, "select count(*) from audit_events where event_type = 'approval.approved' and summary = $1", summary); n != 1 {
				t.Errorf("the decision is not in the audit log as %q", summary)
			}
			stored := s.text(t, `select concat((select string_agg(concat(args::text, errors::text), ' ') from river.river_job),
				(select string_agg(concat(error, ' ', provider_response_reference), ' ') from action_executions),
				(select string_agg(concat(summary, metadata_redacted::text), ' ') from audit_events))`)
			for _, private := range []string{"survey", "Dear Counsel", "pike-law", "Dana", "confidential"} {
				if strings.Contains(stored, private) {
					t.Errorf("a job, the ledger or the audit log holds %q", private)
				}
			}
		})
	}
}

// An answer in the firm's second mailbox: the approval sends it from there, by that mailbox's own
// switch. When an administrator moves the switch to the first mailbox before the sending, nothing goes out.
func TestAnApprovalInTheSecondMailbox(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(map[bool]string{false: "switched on", true: "switched off, and the first one on"}[moved], func(t *testing.T) {
			t.Parallel()
			var secondID string
			s := newProposal(t, morning, func(s *scene, d *review.Deps) {
				open := d.Connectors.Gmail
				d.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
					client, err := open(ctx, firmID, id)
					return slowUpdate{client, func() {
						if moved {
							s.exec(t, "update integrations set send_answers = (id <> $1)", secondID)
						}
					}}, err
				}
			})
			second, id := s.AddMailbox(t, "Second mailbox", "second@firm.example")
			secondID = id
			second.AddLabel("Email Replies")
			s.exec(t, "update integrations set send_answers = (id = $1)", secondID)
			ctx := context.Background()
			thread := second.AddThread(gmailfake.Message{From: dana, To: []core.Address{{Email: "second@firm.example"}}, Subject: "Survey",
				Text: "Which survey?", Headers: testkit.Verified(dana), SentAt: morning.Add(-time.Hour)})
			client, err := s.Connectors.Gmail(ctx, s.FirmID, secondID)
			if err != nil {
				t.Fatal(err)
			}
			read, err := client.Thread(ctx, thread)
			if err != nil {
				t.Fatal(err)
			}
			request := read.Messages[0]
			created, err := client.CreateReplyDraft(ctx, request, []core.Address{dana}, nil, draft)
			if err != nil {
				t.Fatal(err)
			}
			email := s.text(t, `insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, sender, received_at, processing_status)
				values ($1, $2, $3, $4, $5, now(), 'processed') returning id::text`, s.FirmID, secondID, request.ID, thread, dana.Email)
			s.InFirm(t, func(tx pgx.Tx) (err error) {
				s.check, _, err = store.AddReviewItem(ctx, tx, store.ReviewItem{Kind: review.KindDraftCheck, Title: "A title", Reason: "A reason.",
					IntegrationID: secondID, ProviderThreadID: thread, EmailMessageID: email, GmailLabel: core.LabelEmailReplies,
					Payload: core.ReviewPayload{Draft: draft, GmailDraftID: created.ID, ReplyToMessageID: request.ID, DraftTo: []core.Address{dana}}})
				return err
			})
			s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: rewrite, Sends: true, SeenMessageID: request.ID})
			s.nextRun(t)
			sent, drafts := second.Sent(), second.Drafts()
			status, reason := s.item(t, s.check)
			if !moved && (len(sent) != 1 || sent[0].Body != rewrite || len(drafts) != 0 || status != "approved") {
				t.Errorf("%d sent and %d drafts in the second mailbox, the item is %s", len(sent), len(drafts), status)
			}
			if moved && (len(sent) != 0 || len(drafts) != 1 || status != "pending" || !strings.HasPrefix(reason, "Automatic sending was switched off")) {
				t.Errorf("%d sent and %d drafts in the second mailbox, the item is %s: %s", len(sent), len(drafts), status, reason)
			}
			if len(s.Mailbox.Sent()) != 0 {
				t.Error("something was sent from the first mailbox")
			}
		})
	}
}
