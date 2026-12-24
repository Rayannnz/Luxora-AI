package replies_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/review"
)

// answersSent counts the ledger's finished entries for answers that were sent.
func (s *scene) answersSent() int {
	return s.count("action_executions where action_type = $1 and execution_status = 'succeeded'", drafts.Answer)
}

// asked is a conversation in which the firm wrote to Marcus Harlow, who is the client on a matter.
func (s *scene) asked() (thread string) {
	s.matter("2026-0412", client(marcus, "Marcus Harlow"), attorney(dana, "Dana Pike"))
	return s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{marcus}, Subject: "Closing",
		Text: "Please send the contract.", Labels: []string{"SENT"}})
}

// PRD FR-09: for a firm whose administrator switched the sending of answers on, an answer that
// passed every check goes out, to the sender alone, in the conversation, with the label.
func TestACleanAnswerIsSentWhenSendingIsOn(t *testing.T) {
	s := newScene(t, morning)
	s.exec("update firms set send_answers = true")
	thread := s.asked()
	m := email(marcus, "The signed contract is attached. Is the title company ready?")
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
	if s.answersSent() != 1 || s.count("audit_events where event_type = $1 and summary = 'Sent an answer to an incoming email from Gmail.'", drafts.Answer) != 1 {
		t.Error("the sending is not on record once")
	}
	if s.count(`audit_events where event_type = 'email.processed' and resource_id = $1
		and summary = 'Sent an answer to an incoming email.' and metadata_redacted ->> 'sent' = $2`, id, a.MessageID) != 1 {
		t.Error("the email's own record does not say that its answer was sent")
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
	for name, setting := range map[string]string{"both off": "", "only reminders on": "update firms set send_reminders = true"} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, morning)
			if setting != "" {
				s.exec(setting)
			}
			_, id := s.receive(s.asked(), email(marcus, "The signed contract is attached."))
			s.expect(id, "processed", 1)
			if len(s.Mailbox.Sent()) != 0 || s.answersSent() != 0 {
				t.Errorf("%d sent", len(s.Mailbox.Sent()))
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
			s.exec("update firms set send_answers = true")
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
			s.decide(review.Decision{Number: number, Action: tc.action, Draft: tc.edited})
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
			if s.count("approvals where completed_at is not null") != 1 {
				t.Error("the approval was not ended")
			}
		})
	}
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
			s.exec("update firms set send_answers = true")
			thread := s.asked()
			m := email(marcus, "I am out of the office until Monday.")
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
	s.exec("update firms set send_answers = true")
	thread := s.asked()
	_, first := s.receive(thread, email(marcus, "The signed contract is attached."))
	s.expect(first, "processed", 0)
	if len(s.Mailbox.Sent()) != 1 {
		t.Fatalf("%d sent", len(s.Mailbox.Sent()))
	}

	s.Clock.Advance(10 * time.Minute)
	_, second := s.receive(thread, email(marcus, "Thank you. Is the title company ready as well?"))
	s.expect(second, "processed", 1, "draft_check")
	if _, reason, _ := s.item(); !strings.Contains(reason, "already sent an answer in this conversation today") {
		t.Errorf("reason %q", reason)
	}
	if len(s.Mailbox.Sent()) != 1 || s.answersSent() != 1 {
		t.Errorf("%d sent", len(s.Mailbox.Sent()))
	}

	// The next working day it answers again.
	s.Clock.Advance(24 * time.Hour)
	_, third := s.receive(thread, email(marcus, "Good morning. Any news on the survey?"))
	s.expect(third, "processed", 1, "draft_check")
	if len(s.Mailbox.Sent()) != 2 {
		t.Errorf("%d sent on the second day", len(s.Mailbox.Sent()))
	}
}
