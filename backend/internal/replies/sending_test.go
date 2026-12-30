package replies_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/review"
)

// answersSent counts the ledger's finished entries for answers that were sent.
func (s *scene) answersSent() int {
	return s.count("action_executions where action_type = $1 and execution_status = 'succeeded'", drafts.Answer)
}

// asked is a conversation in which the firm wrote to Marcus Harlow, who is the client on a
// matter, under a subject that names the matter.
func (s *scene) asked() (thread string) {
	s.matter("2026-0412", client(marcus, "Marcus Harlow"), attorney(dana, "Dana Pike"))
	return s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{marcus}, Subject: "2026-0412 closing",
		Text: "Please send the contract.", Labels: []string{"SENT"}, SentAt: s.Clock.Now().Add(-7 * 24 * time.Hour)})
}

// about is an email in that conversation. Its subject names the matter, so the matter is not
// found by the sender's address alone.
func about(from core.Address, text string) gmailfake.Message {
	m := email(from, text)
	m.Subject = "Re: 2026-0412 closing"
	return m
}

// PRD FR-09: for a firm whose administrator switched the sending of answers on, an answer that
// passed every check goes out, to the sender alone, in the conversation, with the label.
func TestACleanAnswerIsSentWhenSendingIsOn(t *testing.T) {
	s := newScene(t, morning)
	s.exec("update integrations set send_answers = true")
	thread := s.asked()
	m := about(marcus, "The signed contract is on its way. Is the title company ready?")
	m.Cc = []core.Address{other}
	messageID, id := s.receive(thread, m)
	s.expect(id, "processed", 0)

	sent := s.Mailbox.Sent()
	if len(sent) != 1 {
		t.Fatalf("%d sent", len(sent))
	}
	a := sent[0]
	if a.ThreadID != thread || !strings.Contains(a.InReplyTo, messageID) {
		t.Errorf("the sent message does not answer the email: %+v", a)
	}
	if len(a.To) != 1 || a.To[0].Email != marcus.Email || len(a.Cc) != 0 {
		t.Errorf("recipients %v, cc %v", a.To, a.Cc)
	}
	if !strings.HasPrefix(a.Body, "Dear Marcus Harlow,\n\n") || !strings.HasSuffix(strings.TrimSpace(a.Body), ending) {
		t.Errorf("body:\n%s", a.Body)
	}
	if labels := s.Mailbox.MessageLabels(a.MessageID); !slices.Contains(labels, "Email Replies") {
		t.Errorf("labels of the sent message: %v", labels)
	}
	if s.answersSent() != 1 || s.count("audit_events where event_type = $1 and summary like 'Sent an answer to an incoming email from Gmail. Instructions version %, model %.'", drafts.Answer) != 1 {
		t.Error("the sending is not on record once")
	}
	if s.count(`audit_events where event_type = 'email.processed' and resource_id = $1
		and summary = 'Sent an answer to an incoming email.' and metadata_redacted ->> 'sent' = $2`, id, a.MessageID) != 1 {
		t.Error("the email's own record does not say that its answer was sent")
	}
	if s.count("action_executions where action_type = $1 and sent_to = $2", drafts.Answer, marcus.Email) != 1 {
		t.Error("the ledger does not say whom the answer went to")
	}

	// The job once more, as a replay does: nothing more goes out.
	s.again(id)
	if len(s.Mailbox.Sent()) != 1 || len(s.Mailbox.Drafts()) != 0 || s.answersSent() != 1 {
		t.Errorf("after a replay: %d sent, %d drafts", len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()))
	}
}

// Sending is a firm's own decision. Until an administrator takes it, an answer stops as a draft,
// and the switch for reminders is not the switch for answers.
func TestAnAnswerIsNotSentUnlessTheFirmSwitchedItOn(t *testing.T) {
	for name, setting := range map[string]string{"both off": "", "only reminders on": "update integrations set send_reminders = true"} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, morning)
			if setting != "" {
				s.exec(setting)
			}
			_, id := s.receive(s.asked(), about(marcus, "The signed contract is on its way."))
			s.expect(id, "processed", 1)
			if len(s.Mailbox.Sent()) != 0 || s.answersSent() != 0 {
				t.Errorf("%d sent", len(s.Mailbox.Sent()))
			}
		})
	}
}

// What a person would have noticed when reading the draft keeps it a draft: who wrote, about
// which matter, whether the email is what it seems, and what the answer says. Each reason is on
// the item that staff see.
func TestWhatKeepsAnAnswerFromBeingSent(t *testing.T) {
	none := func(*scene, *gmailfake.Message) {}
	for name, tc := range map[string]struct {
		change func(s *scene, m *gmailfake.Message)
		answer string // what the AI writes, when the case is about the answer
		reason string
	}{
		"the matter is known by the sender's address alone": {func(_ *scene, m *gmailfake.Message) { m.Subject = "A question" }, "",
			"found by the sender's address alone"},
		// A client's own name under their own email says who wrote, which the address said already.
		"the client signs with their own name": {func(_ *scene, m *gmailfake.Message) {
			m.Subject, m.Text = "A question", "Is everything ready?\n\nRegards,\nMarcus Harlow"
		}, "", "found by the sender's address alone"},
		"attachments nobody opened": {func(_ *scene, m *gmailfake.Message) {
			m.Attachments = []core.Attachment{{Filename: "contract.pdf", MimeType: "application/pdf", Size: 4096}}
		}, "", "has attachments"},
		"not addressed to the firm": {func(_ *scene, m *gmailfake.Message) { m.To, m.Cc = []core.Address{other}, []core.Address{office} }, "",
			"not addressed to the firm"},
		"an email about a wire": {func(_ *scene, m *gmailfake.Message) { m.Text = "Please confirm the wire instructions for the deposit." }, "",
			"payments or bank details"},
		"an answer with an amount":     {none, "The closing funds of $412,000 are expected on Friday.", "holds an amount or a long number"},
		"an answer with a long number": {none, "Please call (555) 010-9999 about it.", "holds an amount or a long number"},
		"an old email": {func(s *scene, m *gmailfake.Message) { m.SentAt = s.Clock.Now().Add(-72 * time.Hour) }, "",
			"more than two days old"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, morning)
			s.exec("update integrations set send_answers = true")
			thread := s.asked()
			m := about(marcus, "The signed contract is on its way. Is the title company ready?")
			tc.change(s, &m)
			messageID := s.Mailbox.AddMessage(thread, m)
			if tc.answer != "" {
				s.script(nil, answer(messageID, fields{"text": tc.answer}))
			}
			id := s.arrive(thread, messageID, m.From)
			s.WaitForJobs(t)
			if len(s.Mailbox.Sent()) != 0 || s.answersSent() != 0 {
				t.Fatalf("%d sent", len(s.Mailbox.Sent()))
			}
			s.expect(id, "processed", 1, "draft_check")
			if _, reason, _ := s.item(); !strings.Contains(reason, tc.reason) {
				t.Errorf("reason %q, want it to say %q", reason, tc.reason)
			}
		})
	}
}

// The matter's own number has eight digits and is no account number: an answer that quotes it is
// sent like any other.
func TestAnAnswerMayQuoteTheMattersNumber(t *testing.T) {
	s := newScene(t, morning)
	s.exec("update integrations set send_answers = true")
	thread := s.asked()
	messageID := s.Mailbox.AddMessage(thread, about(marcus, "The signed contract is on its way."))
	s.script(nil, answer(messageID, fields{"text": "Thank you. We have noted it for matter 2026-0412."}))
	id := s.arrive(thread, messageID, marcus)
	s.WaitForJobs(t)
	s.expect(id, "processed", 0)
	if sent := s.Mailbox.Sent(); len(sent) != 1 || !strings.Contains(sent[0].Body, "2026-0412") {
		t.Fatalf("sent: %+v", sent)
	}
}

// A matter that the firm set aside in Clio as a bank closing, or whose field for it is not
// clear, gets no answer from the system itself.
func TestAnAnswerAboutAMatterThatIsSetAsideIsNotSent(t *testing.T) {
	for name, value := range map[string]string{"a bank closing": "Yes", "not clear": "ask Jordan"} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, morning)
			s.exec("update integrations set send_answers = true")
			m := core.Matter{DisplayNumber: "2026-0412", Description: "Harlow purchase", Status: "Open",
				CustomFields: []core.CustomField{{Name: "BANK CLOSING", Value: value}}}
			m.ProviderID = s.Clio.AddMatter(m)
			s.save(m, []core.Contact{client(marcus, "Marcus Harlow")})
			thread := s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{marcus}, Subject: "2026-0412 closing",
				Text: "Please send the contract.", Labels: []string{"SENT"}, SentAt: s.Clock.Now().Add(-7 * 24 * time.Hour)})
			_, id := s.receive(thread, about(marcus, "The signed contract is on its way."))
			if len(s.Mailbox.Sent()) != 0 || s.answersSent() != 0 {
				t.Fatalf("%d sent", len(s.Mailbox.Sent()))
			}
			s.expect(id, "processed", 1, "draft_check")
			if _, reason, _ := s.item(); !strings.Contains(reason, "set aside in Clio") {
				t.Errorf("reason %q", reason)
			}
		})
	}
}

// An answer the checks have a doubt about is never sent by the system. It waits as a draft with
// its item, and the person who approves it there sends it: edited or as it stands.
func TestAnAnswerWithADoubtIsSentOnlyWhenAPersonApprovesIt(t *testing.T) {
	const edited = "Dear Marcus Harlow,\n\nWe close on Friday at ten." + ending
	for name, tc := range map[string]struct {
		action, edited string
		sent           int
	}{
		"approved":            {review.ActionApprove, "", 1},
		"approved with edits": {review.ActionApprove, edited, 1},
		"rejected":            {review.ActionReject, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, morning)
			s.exec("update integrations set send_answers = true")
			s.matter("2026-0412", client(marcus, "Marcus Harlow"))
			thread := s.Mailbox.AddThread()
			messageID := s.Mailbox.AddMessage(thread, email(marcus, "When do we close, and is the title company ready?"))
			s.script(nil, answer(messageID, fields{"missing_or_conflicting": []string{"closing date"}, "confidence": 0.4}))
			id := s.arrive(thread, messageID, marcus)
			s.WaitForJobs(t)
			s.expect(id, "processed", 1, "draft_check")
			if len(s.Mailbox.Sent()) != 0 {
				t.Fatalf("%d sent before a person looked", len(s.Mailbox.Sent()))
			}

			number, _, _ := s.item()
			written := s.Mailbox.Drafts()[0].Body
			s.decide(review.Decision{Number: number, Action: tc.action, Draft: tc.edited, Sends: tc.action == review.ActionApprove, SeenMessageID: messageID})
			sent := s.Mailbox.Sent()
			if len(sent) != tc.sent || len(s.Mailbox.Drafts()) != 0 || s.answersSent() != tc.sent {
				t.Fatalf("%d sent, %d drafts left", len(sent), len(s.Mailbox.Drafts()))
			}
			if tc.sent == 0 {
				return
			}
			want := written
			if tc.edited != "" {
				want = tc.edited
			}
			if strings.TrimSpace(sent[0].Body) != strings.TrimSpace(want) || sent[0].ThreadID != thread ||
				len(sent[0].To) != 1 || sent[0].To[0].Email != marcus.Email {
				t.Errorf("sent: %+v", sent[0])
			}
			if !slices.Contains(s.Mailbox.MessageLabels(sent[0].MessageID), "Email Replies") {
				t.Error("the sent message has no label")
			}
			// Who approved it is on the record of the sending.
			if s.count(`audit_events where event_type = $1 and actor_id = $2 and summary like 'Sent the answer approved in R-%'`,
				drafts.Answer, s.StaffID) != 1 {
				t.Error("the sending does not name the person who approved it")
			}
			if s.count("approvals where completed_at is not null and sends") != 1 {
				t.Error("the approval was not ended, or does not say that it sends")
			}
		})
	}
}

// An approval sends only what the person saw: the draft as the item showed it, in a
// conversation in which nothing has come since they looked.
func TestAnApprovalDoesNotSendWhatThePersonDidNotSee(t *testing.T) {
	type setup struct {
		s                 *scene
		thread, messageID string
		number            int64
		draftID           string
	}
	start := func(t *testing.T) setup {
		s := newScene(t, morning)
		s.exec("update integrations set send_answers = true")
		s.matter("2026-0412", client(marcus, "Marcus Harlow"))
		thread := s.Mailbox.AddThread()
		messageID := s.Mailbox.AddMessage(thread, email(marcus, "When do we close, and is the title company ready?"))
		s.script(nil, answer(messageID, fields{"confidence": 0.4}))
		id := s.arrive(thread, messageID, marcus)
		s.WaitForJobs(t)
		s.expect(id, "processed", 1, "draft_check")
		number, _, p := s.item()
		return setup{s, thread, messageID, number, p.GmailDraftID}
	}
	pending := func(x setup) int { return x.s.count("review_items where number = $1 and status = 'pending'", x.number) }

	t.Run("without the newest message the person saw, the approval is refused", func(t *testing.T) {
		x := start(t)
		var err error
		x.s.InFirm(t, func(tx pgx.Tx) error {
			err = review.Decide(x.s.ctx, tx, review.Decision{Number: x.number, Action: review.ActionApprove, Sends: true, Now: x.s.Clock.Now(),
				User: core.User{ID: x.s.StaffID, FirmID: x.s.FirmID, Name: "Sam Lee", Role: core.RoleStaff}})
			return nil
		})
		var wrong *review.InvalidError
		if !errors.As(err, &wrong) || wrong.Field != "seenMessageId" || len(x.s.Mailbox.Sent()) != 0 || pending(x) != 1 {
			t.Errorf("error %v, %d sent, %d pending", err, len(x.s.Mailbox.Sent()), pending(x))
		}
	})
	// The screen said "Approve draft", and sending has been switched on since; or it said
	// "Approve and send", and sending has been switched off since. Either way the person was
	// asked something else than what would happen.
	for name, told := range map[string]bool{"switched on after": false, "switched off after": true} {
		t.Run("the setting was "+name+" the screen was drawn", func(t *testing.T) {
			x := start(t)
			if told {
				x.s.exec("update integrations set send_answers = false")
			}
			var err error
			x.s.InFirm(t, func(tx pgx.Tx) error {
				err = review.Decide(x.s.ctx, tx, review.Decision{Number: x.number, Action: review.ActionApprove, Sends: told,
					SeenMessageID: x.messageID, Now: x.s.Clock.Now(),
					User: core.User{ID: x.s.StaffID, FirmID: x.s.FirmID, Name: "Sam Lee", Role: core.RoleStaff}})
				return nil
			})
			var wrong *review.InvalidError
			if !errors.As(err, &wrong) || wrong.Field != "action" || !strings.Contains(wrong.Message, name) ||
				len(x.s.Mailbox.Sent()) != 0 || pending(x) != 1 {
				t.Errorf("error %v, %d sent, %d pending", err, len(x.s.Mailbox.Sent()), pending(x))
			}
		})
	}
	t.Run("a message came after the person looked", func(t *testing.T) {
		x := start(t)
		x.s.Mailbox.AddMessage(x.thread, email(marcus, "Forget my question, I withdraw from the purchase."))
		x.s.decide(review.Decision{Number: x.number, Action: review.ActionApprove, Sends: true, SeenMessageID: x.messageID})
		if len(x.s.Mailbox.Sent()) != 0 || len(x.s.Mailbox.Drafts()) != 1 {
			t.Fatalf("%d sent, %d drafts", len(x.s.Mailbox.Sent()), len(x.s.Mailbox.Drafts()))
		}
		if pending(x) != 1 {
			t.Error("the item did not come back to the queue")
		}
	})
	t.Run("the draft got another recipient in Gmail", func(t *testing.T) {
		x := start(t)
		x.s.Mailbox.ChangeDraft(x.draftID, map[string]string{"To": "<kim@elsewhere.example>", "Cc": "<marcus@harlow.example>"})
		x.s.decide(review.Decision{Number: x.number, Action: review.ActionApprove, Sends: true, SeenMessageID: x.messageID})
		if len(x.s.Mailbox.Sent()) != 0 || len(x.s.Mailbox.Drafts()) != 1 {
			t.Fatalf("%d sent, %d drafts", len(x.s.Mailbox.Sent()), len(x.s.Mailbox.Drafts()))
		}
		if x.s.count("review_items where number = $1 and status = 'superseded'", x.number) != 1 {
			t.Error("the item was not closed as overtaken")
		}
	})
	t.Run("sending was switched off after the approval", func(t *testing.T) {
		x := start(t)
		x.s.Clock.Advance(10 * time.Hour) // 8 PM: the approval waits for the morning
		x.s.decide(review.Decision{Number: x.number, Action: review.ActionApprove, Sends: true, SeenMessageID: x.messageID})
		x.s.exec("update integrations set send_answers = false")
		x.s.Clock.Advance(14 * time.Hour)
		x.s.RunWaitingJobsNow(t)
		x.s.WaitForJobs(t)
		if len(x.s.Mailbox.Sent()) != 0 || len(x.s.Mailbox.Drafts()) != 1 || pending(x) != 1 {
			t.Errorf("%d sent, %d drafts, %d pending", len(x.s.Mailbox.Sent()), len(x.s.Mailbox.Drafts()), pending(x))
		}
	})
	t.Run("an approval given while sending was off does not send later", func(t *testing.T) {
		x := start(t)
		x.s.exec("update integrations set send_answers = false")
		x.s.Clock.Advance(10 * time.Hour)
		x.s.decide(review.Decision{Number: x.number, Action: review.ActionApprove,
			Draft: "Dear Marcus Harlow,\n\nWe close on Friday at ten." + ending})
		x.s.exec("update integrations set send_answers = true")
		x.s.Clock.Advance(14 * time.Hour)
		x.s.RunWaitingJobsNow(t)
		x.s.WaitForJobs(t)
		if len(x.s.Mailbox.Sent()) != 0 || len(x.s.Mailbox.Drafts()) != 1 {
			t.Errorf("%d sent, %d drafts", len(x.s.Mailbox.Sent()), len(x.s.Mailbox.Drafts()))
		}
		if !strings.Contains(x.s.Mailbox.Drafts()[0].Body, "We close on Friday at ten.") {
			t.Error("the approved edit was not written to the draft")
		}
	})
}

// Two programs must not answer each other for ever. Mail that a program wrote gets no answer
// from the system itself: the answer waits for a person, and the item says why.
func TestAutomaticMailIsNotAnsweredByTheSystemItself(t *testing.T) {
	for name, headers := range map[string]map[string]string{
		"out of office":       {"Auto-Submitted": "auto-replied"},
		"mailing list":        {"List-Id": "<news.harlow.example>"},
		"bulk":                {"Precedence": "bulk"},
		"asks for no answers": {"X-Auto-Response-Suppress": "All"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, morning)
			s.exec("update integrations set send_answers = true")
			thread := s.asked()
			m := about(marcus, "I am out of the office until Monday.")
			for name, value := range headers {
				m.Headers[name] = value
			}
			_, id := s.receive(thread, m)
			s.expect(id, "processed", 1, "draft_check")
			if _, reason, _ := s.item(); !strings.Contains(reason, "The email looks automatic") {
				t.Errorf("reason %q", reason)
			}
			if len(s.Mailbox.Sent()) != 0 || s.answersSent() != 0 {
				t.Errorf("%d sent", len(s.Mailbox.Sent()))
			}
		})
	}
}

// The second guard holds against a program that does not say what it is: in one conversation
// the system sends one answer a day by itself. The next one waits for a person.
func TestOneAnswerADayIsSentInAConversation(t *testing.T) {
	s := newScene(t, morning)
	s.exec("update integrations set send_answers = true")
	thread := s.asked()
	_, first := s.receive(thread, about(marcus, "The signed contract is on its way."))
	s.expect(first, "processed", 0)
	if len(s.Mailbox.Sent()) != 1 {
		t.Fatalf("%d sent", len(s.Mailbox.Sent()))
	}

	s.Clock.Advance(10 * time.Minute)
	_, second := s.receive(thread, about(marcus, "Thank you. Is the title company ready as well?"))
	s.expect(second, "processed", 1, "draft_check")
	if _, reason, _ := s.item(); !strings.Contains(reason, "already sent an answer in this conversation today") {
		t.Errorf("reason %q", reason)
	}
	if len(s.Mailbox.Sent()) != 1 || s.answersSent() != 1 {
		t.Errorf("%d sent", len(s.Mailbox.Sent()))
	}

	// The next working day it answers again.
	s.Clock.Advance(24 * time.Hour)
	_, third := s.receive(thread, about(marcus, "Good morning. Any news on the survey?"))
	s.expect(third, "processed", 1, "draft_check")
	if len(s.Mailbox.Sent()) != 2 {
		t.Errorf("%d sent on the second day", len(s.Mailbox.Sent()))
	}
}

// Whatever the mail looks like, one address gets three answers from the system in 24 hours,
// each in a conversation of its own. The fourth waits for a person.
func TestOneAddressGetsThreeAnswersADay(t *testing.T) {
	s := newScene(t, morning)
	s.exec("update integrations set send_answers = true")
	s.matter("2026-0412", client(marcus, "Marcus Harlow"))
	var last string
	for i := range 4 {
		thread := s.Mailbox.AddThread()
		_, last = s.receive(thread, about(marcus, "A new question, number "+string(rune('1'+i))+"."))
	}
	if len(s.Mailbox.Sent()) != 3 || s.answersSent() != 3 {
		t.Fatalf("%d sent", len(s.Mailbox.Sent()))
	}
	s.expect(last, "processed", 1, "draft_check")
	if _, reason, _ := s.item(); !strings.Contains(reason, "3 answers to this address in the last 24 hours") {
		t.Errorf("reason %q", reason)
	}
}

// Gmail sends the answer and its reply to us is lost. The next attempt sends nothing more, and
// what was sent is on record once, labelled, and the email says that it was answered by the
// system, not by "someone at the firm".
func TestALostAnswerFromGmailStillLeavesARecordOfTheAnswer(t *testing.T) {
	s := newScene(t, morning)
	s.exec("update integrations set send_answers = true")
	thread := s.asked()
	s.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500, Reason: "backendError", After: true})
	_, id := s.receive(thread, about(marcus, "The signed contract is on its way."))
	s.retry()

	sent := s.Mailbox.Sent()
	if len(sent) != 1 || len(s.Mailbox.Drafts()) != 0 || s.answersSent() != 1 {
		t.Fatalf("%d sent, %d drafts, %d on record", len(sent), len(s.Mailbox.Drafts()), s.answersSent())
	}
	if !slices.Contains(s.Mailbox.MessageLabels(sent[0].MessageID), "Email Replies") {
		t.Error("the sent answer has no label")
	}
	if s.count("audit_events where event_type = $1", drafts.Answer) != 1 {
		t.Error("the sending is not in the audit log once")
	}
	if s.count(`audit_events where event_type = 'email.processed' and resource_id = $1 and summary = 'Sent an answer to an incoming email.'`, id) != 1 {
		t.Error("the email's own record does not say that the system answered it")
	}
	s.expect(id, "processed", 0)
}

// What the system sent itself answers one email only. A second email that arrived while the
// answer to the first was on its way has not been answered by anybody, and must not be put
// aside as if it had.
func TestTheSystemsOwnAnswerDoesNotSilenceAnotherEmail(t *testing.T) {
	for name, own := range map[string]bool{"sent by the system": true, "sent by a person": false} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, morning)
			thread := s.asked()
			first := about(marcus, "The signed contract is on its way.")
			first.MessageID = "<first@harlow.example>"
			s.Mailbox.AddMessage(thread, first)
			secondID := s.Mailbox.AddMessage(thread, about(marcus, "Stop: do not release the deposit yet."))
			answer := s.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: []core.Address{marcus}, Subject: "Re: 2026-0412 closing",
				Text: "Dear Marcus Harlow,\n\nThank you for your email." + ending, Labels: []string{"SENT"}, References: []string{"<first@harlow.example>"}})
			if own {
				s.exec(`insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key, execution_status, provider_response_reference, executed_at)
					values ($1, $2, 'gmail', $3, 'answer-to-the-first', 'succeeded', $4, now())`, s.FirmID, drafts.Answer, thread, answer)
			}
			id := s.arrive(thread, secondID, marcus)
			s.WaitForJobs(t)
			if own {
				// Nobody has read it: it is handled, here with a draft for staff.
				s.expect(id, "processed", 1)
				return
			}
			// A person answered after it arrived, and has seen it.
			s.expect(id, "skipped", 0)
		})
	}
}

// Where nobody reads an answer before it leaves, the firm's own words about its work are not
// given to the AI: the task's name and dates, and the matter's description and status.
func TestTheAIIsGivenLessWhereNobodyReadsTheAnswerFirst(t *testing.T) {
	for name, on := range map[string]bool{"sending on": true, "sending off": false} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, morning)
			if on {
				s.exec("update integrations set send_answers = true")
			}
			thread := s.asked()
			fake := s.script(nil)
			s.receive(thread, about(marcus, "The signed contract is on its way. Is the title company ready?"))
			requests := fake.Requests()
			if len(requests) != 1 {
				t.Fatalf("%d AI requests", len(requests))
			}
			given := requests[0].User
			for _, private := range []string{"Follow up with client re: signed contract", "Harlow purchase", "Due status", "Status: Open"} {
				if strings.Contains(given, private) == on {
					t.Errorf("with sending on = %t, the AI was given %q: %t", on, private, strings.Contains(given, private))
				}
			}
			if !strings.Contains(given, "2026-0412") || !strings.Contains(given, "Summit Title") {
				t.Error("the matter's number and its chosen field are missing")
			}
		})
	}
}
