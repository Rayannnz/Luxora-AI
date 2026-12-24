package followup_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
)

// sendings counts the ledger's finished entries for reminders that were sent.
func (s *scene) sendings() int {
	return s.count("select count(*) from action_executions where action_type = $1 and execution_status = 'succeeded'", drafts.Reminder)
}

// PRD FR-09: for a firm whose administrator switched the sending of reminders on, the reminder
// goes out: to the people of the firm's last message, in the conversation, with the label.
func TestAReminderIsSentWhenSendingIsOn(t *testing.T) {
	s := newScene(t, now)
	s.exec("update firms set send_reminders = true")
	thread, matterID := s.asked("2026-12-18", "2026-12-21")
	s.task(matterID, "Follow-Up with seller's attorney re: deposit receipt")
	r := s.run(today)

	sent := s.Mailbox.Sent()
	if len(sent) != 1 || sent[0].ThreadID != thread || len(s.Mailbox.Drafts()) != 0 {
		t.Fatalf("sent %+v, %d drafts left", sent, len(s.Mailbox.Drafts()))
	}
	m := sent[0]
	if len(m.To) != 1 || m.To[0].Email != dana.Email || len(m.Cc) != 1 || m.Cc[0].Email != para.Email {
		t.Errorf("recipients: %v, cc %v", m.To, m.Cc)
	}
	if !strings.HasPrefix(m.Body, "Dear Counsel,\n\n") || !strings.Contains(m.Body, "\n\nRegards,\nExample Law Closing") {
		t.Errorf("body:\n%s", m.Body)
	}
	if !slices.Contains(s.Mailbox.MessageLabels(m.MessageID), string(core.LabelTaskDraft)) {
		t.Error("the sent reminder has no label")
	}
	if len(r.Reminders) != 1 || !r.Reminders[0].Sent || r.Reminders[0].ReminderDay != 2 || len(r.Errors)+len(r.Exceptions) != 0 {
		t.Errorf("report: %+v", r)
	}
	if n := s.sendings(); n != 1 {
		t.Errorf("%d ledger entries for the sending", n)
	}
	if n := s.count(`select count(*) from audit_events where event_type = $1
		and summary like 'Sent a follow-up reminder from Gmail. Instructions version %'`, drafts.Reminder); n != 1 {
		t.Errorf("%d audit records of the sending", n)
	}

	// The monitor looks again when the sent message shows up in the mailbox. It sends nothing
	// more, and the day's line goes on saying that the reminder was sent.
	r = s.arrives(thread, m.MessageID)
	if len(s.Mailbox.Sent()) != 1 || len(s.Mailbox.Drafts()) != 0 || s.sendings() != 1 {
		t.Errorf("after the next look: %d sent, %d drafts", len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()))
	}
	if len(r.Reminders) != 1 || !r.Reminders[0].Sent {
		t.Errorf("report after the next look: %+v", r.Reminders)
	}
}

// Sending is a firm's own decision. Until an administrator takes it, a reminder stops as a draft.
func TestNothingIsSentUnlessTheFirmSwitchedItOn(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-18", "2026-12-21")
	r := s.run(today)
	if len(s.Mailbox.Drafts()) != 1 || len(s.Mailbox.Sent()) != 0 || s.sendings() != 0 {
		t.Fatalf("%d drafts, %d sent", len(s.Mailbox.Drafts()), len(s.Mailbox.Sent()))
	}
	if len(r.Reminders) != 1 || r.Reminders[0].Sent {
		t.Errorf("report: %+v", r.Reminders)
	}
	// The other switch is not this one.
	s.exec("update firms set send_answers = true")
	s.Clock.Advance(24 * time.Hour)
	s.run(core.MustDate("2026-12-24"))
	if len(s.Mailbox.Sent()) != 0 {
		t.Errorf("%d sent with only the answers switched on", len(s.Mailbox.Sent()))
	}
}

// A draft that waits from an earlier day is sent at the next look once sending is on, when it
// still reads as the system wrote it. One that a person changed is theirs.
func TestADraftThatWaitsIsSentUnlessAPersonChangedIt(t *testing.T) {
	for name, changed := range map[string]bool{"as it was written": false, "changed by a person": true} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			thread, _ := s.asked("2026-12-18", "2026-12-21")
			s.run(today)
			waiting := s.Mailbox.Drafts()
			if len(waiting) != 1 {
				t.Fatalf("%d drafts", len(waiting))
			}
			if changed {
				read, err := s.mailbox().Thread(s.ctx, thread)
				if err != nil {
					t.Fatal(err)
				}
				var last core.Message
				for _, m := range read.Messages {
					if !m.IsDraft {
						last = m
					}
				}
				if _, err := s.mailbox().UpdateDraft(s.ctx, waiting[0].ID, last, waiting[0].To, waiting[0].Cc,
					"Dear Counsel,\n\nPlease call me about the contract before Friday.\n\nRegards,\nExample Law Closing"); err != nil {
					t.Fatal(err)
				}
			}

			s.exec("update firms set send_reminders = true")
			s.Clock.Advance(24 * time.Hour)
			r := s.run(core.MustDate("2026-12-24"))
			if changed {
				if len(s.Mailbox.Sent()) != 0 || len(s.Mailbox.Drafts()) != 1 || s.sendings() != 0 {
					t.Fatalf("%d sent, %d drafts", len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()))
				}
				if len(r.Reminders) != 1 || r.Reminders[0].Sent || !strings.Contains(r.Reminders[0].Reason, "is still waiting in Gmail") {
					t.Errorf("report: %+v", r.Reminders)
				}
				return
			}
			sent := s.Mailbox.Sent()
			if len(sent) != 1 || sent[0].ThreadID != thread || sent[0].Body != waiting[0].Body || len(s.Mailbox.Drafts()) != 0 {
				t.Fatalf("sent %+v, %d drafts", sent, len(s.Mailbox.Drafts()))
			}
			if len(r.Reminders) != 1 || !r.Reminders[0].Sent {
				t.Errorf("report: %+v", r.Reminders)
			}
		})
	}
}
