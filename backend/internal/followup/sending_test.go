package followup_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

// sendings counts the ledger's finished entries for reminders that were sent.
func (s *scene) sendings() int {
	return s.count("select count(*) from action_executions where action_type = $1 and execution_status = 'succeeded'", drafts.Reminder)
}

// PRD FR-09: for a firm whose administrator switched the sending of reminders on, the reminder
// goes out: to the people of the firm's last message, in the conversation, with the label.
func TestAReminderIsSentWhenSendingIsOn(t *testing.T) {
	s := newScene(t, now)
	s.exec("update integrations set send_reminders = true")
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
	if n := s.count("select count(*) from audit_events where event_type = 'gmail.create_draft' and summary like 'Drafted a follow-up reminder in Gmail to be sent.%'"); n != 1 {
		t.Errorf("%d records of a draft that was written to be sent", n)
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
	s.exec("update integrations set send_answers = true")
	s.Clock.Advance(24 * time.Hour)
	s.run(core.MustDate("2026-12-24"))
	if len(s.Mailbox.Sent()) != 0 {
		t.Errorf("%d sent with only the answers switched on", len(s.Mailbox.Sent()))
	}
}

// A draft that the system wrote for staff to send stays theirs, also after the switch is turned
// on. Only a reminder that was written to be sent is ever sent.
func TestADraftWrittenForStaffIsNeverSent(t *testing.T) {
	s := newScene(t, now)
	s.asked("2026-12-18", "2026-12-21")
	s.run(today)
	if len(s.Mailbox.Drafts()) != 1 {
		t.Fatalf("%d drafts", len(s.Mailbox.Drafts()))
	}
	s.exec("update integrations set send_reminders = true")
	s.Clock.Advance(24 * time.Hour)
	r := s.run(core.MustDate("2026-12-24"))
	if len(s.Mailbox.Sent()) != 0 || len(s.Mailbox.Drafts()) != 1 || s.sendings() != 0 {
		t.Fatalf("%d sent, %d drafts", len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()))
	}
	if len(r.Reminders) != 1 || r.Reminders[0].Sent || !strings.Contains(r.Reminders[0].Reason, "is still waiting in Gmail") {
		t.Errorf("report: %+v", r.Reminders)
	}
}

// A reminder that was written to be sent and was not, because the job died in between, is sent
// at the next look when it still reads as the system wrote it. One that a person changed since
// is theirs.
func TestAReminderLeftUnsentIsSentAtTheNextLookUnlessAPersonChangedIt(t *testing.T) {
	for name, changed := range map[string]bool{"as it was written": false, "changed by a person": true} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			thread, _ := s.asked("2026-12-18", "2026-12-21")
			s.run(today)
			waiting := s.Mailbox.Drafts()
			if len(waiting) != 1 {
				t.Fatalf("%d drafts", len(waiting))
			}
			// The state the job leaves when it dies after the draft and before the sending.
			s.exec("update integrations set send_reminders = true")
			s.exec("update follow_up_groups set draft_to_send = true where draft_id is not null")
			if changed {
				s.Mailbox.ChangeDraft(waiting[0].ID, map[string]string{"Cc": "<kim@elsewhere.example>"})
			}
			s.Clock.Advance(24 * time.Hour)
			r := s.run(core.MustDate("2026-12-24"))
			if changed {
				if len(s.Mailbox.Sent()) != 0 || len(s.Mailbox.Drafts()) != 1 || s.sendings() != 0 {
					t.Fatalf("%d sent, %d drafts", len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()))
				}
				if len(r.Reminders) != 1 || r.Reminders[0].Sent {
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

// A look that wrote its draft and then could not finish, because its job failed or the firm
// closed, left no record of a reminder. The next day must still know the draft: it is sent, and
// no second draft is written beside it.
func TestADraftOfALookThatCouldNotFinishIsNotWrittenTwice(t *testing.T) {
	s := newScene(t, now)
	thread, _ := s.asked("2026-12-18", "2026-12-21")
	s.run(today)
	waiting := s.Mailbox.Drafts()
	if len(waiting) != 1 {
		t.Fatalf("%d drafts", len(waiting))
	}
	// What such a look leaves: the draft and its mark, and nothing else.
	s.exec("delete from reminder_events where event_type = 'reminder_drafted'")
	s.exec("update integrations set send_reminders = true")
	s.exec("update follow_up_groups set draft_to_send = true where draft_id is not null")
	s.Clock.Advance(24 * time.Hour)
	r := s.run(core.MustDate("2026-12-24"))

	sent := s.Mailbox.Sent()
	if len(sent) != 1 || sent[0].ThreadID != thread || sent[0].Body != waiting[0].Body || len(s.Mailbox.Drafts()) != 0 {
		t.Fatalf("sent %+v, %d drafts left", sent, len(s.Mailbox.Drafts()))
	}
	if len(r.Reminders) != 1 || !r.Reminders[0].Sent {
		t.Errorf("report: %+v", r.Reminders)
	}
}

// The only conversation with a person is not proof that it is about this matter. A reminder
// goes out by itself only into a conversation that names the matter or the client.
func TestAReminderIsNotSentIntoAConversationThatDoesNotNameTheMatter(t *testing.T) {
	s := newScene(t, now)
	s.exec("update integrations set send_reminders = true")
	matterID := s.matter("2026-0412")
	s.task(matterID, "Follow up with seller attorney re: signed contract")
	thread := s.Mailbox.AddThread()
	s.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: []core.Address{dana, {Email: "kim@elsewhere.example"}},
		Subject: "Bar association lunch", Text: "Are you both coming on Thursday?", Labels: []string{"SENT"}, SentAt: at("2026-12-21")})
	r := s.run(today)
	if len(s.Mailbox.Sent()) != 0 || s.sendings() != 0 {
		t.Fatalf("%d sent into a conversation about lunch", len(s.Mailbox.Sent()))
	}
	if len(r.Reminders) != 1 || r.Reminders[0].Sent || !strings.Contains(r.Reminders[0].Reason, "names neither the matter nor the client") {
		t.Errorf("report: %+v", r.Reminders)
	}
}

// Where the AI was not sure how to read the conversation, the reminder waits for a person, as
// an answer with a doubt does.
func TestAReminderTheAIWasNotSureOfIsNotSent(t *testing.T) {
	for name, change := range map[string][2]string{
		"low confidence":       {`"confidence":0.9`, `"confidence":0.4`},
		"something is unclear": {`"missing_or_conflicting":[]`, `"missing_or_conflicting":["whether the contract was attached"]`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, now)
			s.exec("update integrations set send_reminders = true")
			thread, _ := s.asked("2026-12-18", "2026-12-21")
			reply := s.received(thread, "2026-12-22", "Here it is, see attached.", dana, true)
			s.script(swap(answer("unrelated", reply, "", "We are still waiting for the signed contract."), change[0], change[1]))
			r := s.run(today)
			if len(s.Mailbox.Sent()) != 0 || len(s.Mailbox.Drafts()) != 1 || s.sendings() != 0 {
				t.Fatalf("%d sent, %d drafts", len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()))
			}
			if len(r.Reminders) != 1 || r.Reminders[0].Sent || !strings.Contains(r.Reminders[0].Reason, "the AI was not sure") {
				t.Errorf("report: %+v", r.Reminders)
			}
			if n := s.count("select count(*) from review_items where status = 'pending' and title = 'Check a reminder before it is sent'"); n != 1 {
				t.Errorf("%d items for a person", n)
			}
			// The draft was written for a person. It is not sent later either.
			s.Clock.Advance(24 * time.Hour)
			s.run(core.MustDate("2026-12-24"))
			if len(s.Mailbox.Sent()) != 0 {
				t.Errorf("%d sent the next day", len(s.Mailbox.Sent()))
			}
		})
	}
}

func swap(a aifake.Answer, from, to string) aifake.Answer {
	a.Content = strings.Replace(a.Content, from, to, 1)
	return a
}

// Gmail sends the reminder and its answer is lost. The next attempt sends nothing more, and
// what was sent is on record once, labelled, and in the report as the reminder it is.
func TestALostAnswerFromGmailStillLeavesARecordOfTheReminder(t *testing.T) {
	s := newScene(t, now)
	s.exec("update integrations set send_reminders = true")
	thread, _ := s.asked("2026-12-18", "2026-12-21")
	s.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.send", Status: 500, Reason: "backendError", After: true})
	r := s.run(today)

	sent := s.Mailbox.Sent()
	if len(sent) != 1 || sent[0].ThreadID != thread || len(s.Mailbox.Drafts()) != 0 {
		t.Fatalf("sent %+v, %d drafts", sent, len(s.Mailbox.Drafts()))
	}
	if s.sendings() != 1 {
		t.Errorf("%d finished ledger entries for the sending", s.sendings())
	}
	if n := s.count("select count(*) from audit_events where event_type = $1", drafts.Reminder); n != 1 {
		t.Errorf("%d audit records of the sending", n)
	}
	if !slices.Contains(s.Mailbox.MessageLabels(sent[0].MessageID), string(core.LabelTaskDraft)) {
		t.Error("the sent reminder has no label")
	}
	if len(r.Reminders) != 1 || !r.Reminders[0].Sent || len(r.StaffEngaged) != 0 {
		t.Errorf("the report calls the system's own reminder something else: reminders %+v, staff engaged %+v", r.Reminders, r.StaffEngaged)
	}
}

// An answer that the system sent to a reply is not the firm asking again. The reply it answers
// stays the person's answer, and no reminder follows.
func TestTheSystemsOwnAnswerIsNotAReminder(t *testing.T) {
	s := newScene(t, now)
	s.exec("update integrations set send_reminders = true")
	thread, _ := s.asked("2026-12-18", "2026-12-21")
	reply := s.received(thread, "2026-12-22", "The signed contract is attached.", dana, true)
	// What the reply workflow leaves when it has answered by itself: a sent message, and its
	// entry in the ledger.
	thanks := s.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Re: 2026-0412 closing",
		Text: "Dear Counsel,\n\nThank you for your email.\n\nRegards,\nExample Law Closing", Labels: []string{"SENT"}, SentAt: at("2026-12-22").Add(2 * time.Hour)})
	s.exec(`insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key, execution_status, provider_response_reference, executed_at)
		values ($1, $2, 'gmail', $3, 'an-answer', 'succeeded', $4, now())`, s.FirmID, drafts.Answer, thread, thanks)
	s.script(answer("replied", reply, "The signed contract is attached.", ""))
	r := s.run(today)
	if len(r.Responses) != 1 || len(r.Reminders) != 0 || len(r.StaffEngaged) != 0 {
		t.Fatalf("report: responses %+v, reminders %+v, staff engaged %+v", r.Responses, r.Reminders, r.StaffEngaged)
	}
	if len(s.Mailbox.Sent()) != 0 || len(s.Mailbox.Drafts()) != 0 {
		t.Errorf("%d sent, %d drafts although the person had replied", len(s.Mailbox.Sent()), len(s.Mailbox.Drafts()))
	}
}

// without is a mailbox in which a person deleted some messages.
type without struct {
	gmail.Client
	deleted *[]string
}

func (w without) Thread(ctx context.Context, id string) (core.Thread, error) {
	thread, err := w.Client.Thread(ctx, id)
	thread.Messages = slices.DeleteFunc(thread.Messages, func(m core.Message) bool { return slices.Contains(*w.deleted, m.ID) })
	return thread, err
}

// Someone deletes a message in Gmail after the system sent the day's reminder: the reminder itself,
// or the request it answered. The day has had its reminder: no second email goes out, and the report
// goes on saying that it was sent.
func TestAMessageIsDeletedAfterTheReminderWasSent(t *testing.T) {
	for _, what := range []string{"the reminder", "the request it answered"} {
		t.Run(what, func(t *testing.T) {
			var deleted []string
			s := newScene(t, now, func(w *testkit.World) {
				open := w.Connectors.Gmail
				w.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
					client, err := open(ctx, firmID, id)
					return without{client, &deleted}, err
				}
			})
			s.exec("update integrations set send_reminders = true")
			thread, matterID := s.asked("2026-12-18")
			last := s.sent(thread, "2026-12-21", "Please send the signed contract.")
			s.onRecord(s.run(today))
			if deleted = []string{last}; what == "the reminder" {
				deleted = []string{s.Mailbox.Sent()[0].MessageID}
			}
			s.edits(matterID, "waiting") // has the follow-up looked at again
			r := s.later(today)
			s.sentBySystem(1, 0)
			s.onRecord(r)
			if n := s.jobErrors(); n != 0 {
				t.Errorf("%d attempts ended in an error", n)
			}
			if n := s.count("select count(*) from river.river_job where kind = 'followup_group' and state = 'completed'"); n != 2 {
				t.Errorf("%d looks at the follow-up, want 2", n)
			}
		})
	}
}
