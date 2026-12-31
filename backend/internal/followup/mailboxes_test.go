package followup_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

// PRD section 16, question 23: bank-closing matters get reminders, from the mailbox that the firm
// set to handle them. These tests give the firm a second mailbox for them.

const bankAddress = "bankclosings@firm.example"

var bankOffice = core.Address{Name: "Example Law", Email: bankAddress}

// bankScene is a firm whose second mailbox handles the matters with Yes in BANK CLOSING.
type bankScene struct {
	*scene
	bank   *gmailfake.Server
	bankID string
}

func newBankScene(t *testing.T) *bankScene {
	s := newScene(t, now)
	bank, id := s.AddMailbox(t, "Bank Closings mailbox", bankAddress, "Bank Closing")
	bank.AddLabel(string(core.LabelTaskDraft))
	return &bankScene{scene: s, bank: bank, bankID: id}
}

// bankClosing adds a bank-closing matter with one follow-up task and returns Clio's id of the matter.
func (s *bankScene) bankClosing() string {
	id := s.matter("2026-0502", "BANK CLOSING", "Yes")
	s.task(id, "Follow up with seller attorney re: payoff letter")
	return id
}

// askedFrom adds the firm's request about the bank closing to a mailbox, as sent from it.
func askedFrom(mailbox *gmailfake.Server, from core.Address) string {
	thread := mailbox.AddThread()
	mailbox.AddMessage(thread, gmailfake.Message{From: from, To: []core.Address{dana}, Subject: "2026-0502 closing",
		Text: "Please send the payoff letter.", Labels: []string{"SENT"}, SentAt: at("2026-12-21")})
	return thread
}

// share returns a mailbox's part of the report's counts.
func (s *scene) share(r core.DailyReport, mailboxID string) core.ReportMailbox {
	for _, m := range r.Mailboxes {
		if m.MailboxID == mailboxID {
			return m
		}
	}
	return core.ReportMailbox{}
}

func (s *bankScene) mailboxOf(matterID string) (id string) {
	s.t.Helper()
	if err := s.DB.Owner.QueryRow(s.ctx, "select coalesce(integration_id::text, '') from follow_up_groups where provider_matter_id = $1", matterID).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	return id
}

func TestAMatterIsFollowedUpFromTheMailboxThatHandlesIt(t *testing.T) {
	s := newBankScene(t)
	bankMatter := s.bankClosing()
	bankThread := askedFrom(s.bank, bankOffice)
	thread, matterID := s.asked("2026-12-21")

	r := s.run(today)
	if len(r.Reminders) != 2 || len(r.Exceptions)+len(r.Errors) != 0 || r.Counts.FollowUpsSkipped != 0 {
		t.Fatalf("report: %+v", r)
	}
	if d := s.bank.Drafts(); len(d) != 1 || d[0].ThreadID != bankThread {
		t.Errorf("the mailbox for bank closings: %+v", d)
	}
	if d := s.Mailbox.Drafts(); len(d) != 1 || d[0].ThreadID != thread {
		t.Errorf("the default mailbox: %+v", d)
	}
	if s.mailboxOf(bankMatter) != s.bankID || s.mailboxOf(matterID) != s.MailboxID {
		t.Errorf("mailboxes: the bank closing %s, the other matter %s", s.mailboxOf(bankMatter), s.mailboxOf(matterID))
	}
	// Every line of the report names its mailbox, and each mailbox has its own counts.
	for _, reminder := range r.Reminders {
		want := s.MailboxID
		if strings.HasPrefix(reminder.Matter, "2026-0502") {
			want = s.bankID
		}
		if reminder.MailboxID != want {
			t.Errorf("the reminder of %s names mailbox %q", reminder.Matter, reminder.MailboxID)
		}
	}
	one := core.ReportCounts{FollowUpsKept: 1}
	if len(r.Mailboxes) != 2 || s.share(r, s.bankID).Counts != one || s.share(r, s.MailboxID).Counts != one {
		t.Errorf("the counts of each mailbox: %+v", r.Mailboxes)
	}
	// A later look of the day writes nothing more.
	if r := s.later(today); len(r.Reminders) != 2 || len(s.bank.Drafts()) != 1 || len(s.Mailbox.Drafts()) != 1 {
		t.Errorf("after the next look: %+v", r)
	}
}

func TestAMatterThatTwoMailboxesClaimGoesToAPerson(t *testing.T) {
	s := newBankScene(t)
	refinance, _ := s.AddMailbox(t, "Refinance mailbox", "refinance@firm.example", "REFINANCE")
	refinance.AddLabel(string(core.LabelTaskDraft))
	s.task(s.matter("2026-0502", "BANK CLOSING", "Yes", "REFINANCE", "Yes"), "Follow up with seller attorney re: payoff letter")
	askedFrom(s.bank, bankOffice)

	r := s.run(today)
	if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "missing_clio_data" || r.Exceptions[0].ReviewID == "" ||
		!strings.Contains(r.Exceptions[0].Detail, "Bank Closings mailbox and Refinance mailbox") {
		t.Fatalf("report: %+v", r)
	}
	if r.Counts.FollowUpsKept != 1 || r.Counts.FollowUpsSkipped != 0 || len(r.Reminders) != 0 {
		t.Errorf("counts: %+v", r)
	}
	// It is nobody's until a person has decided, and so is its item in the review queue.
	if r.Exceptions[0].MailboxID != "" || s.count("select count(*) from review_items where integration_id is not null") != 0 {
		t.Errorf("the line names mailbox %q", r.Exceptions[0].MailboxID)
	}
	if len(s.bank.Drafts())+len(refinance.Drafts())+len(s.Mailbox.Drafts()) != 0 {
		t.Error("a draft was written for a matter that two mailboxes claim")
	}
}

func TestAReplyBringsBackTheFollowUpOfItsOwnMailbox(t *testing.T) {
	s := newBankScene(t)
	s.bankClosing()
	thread := askedFrom(s.bank, bankOffice)
	if r := s.run(today); len(r.Reminders) != 1 || len(s.bank.Drafts()) != 1 {
		t.Fatalf("morning: %+v", r)
	}
	wanted := func() int { return s.count("select wanted from follow_up_groups") }
	before := wanted()

	// A message with the same conversation id in the other mailbox is another conversation.
	s.Clock.Advance(3 * time.Minute)
	s.recordIn(s.MailboxID, thread, "elsewhere")
	if wanted() != before {
		t.Error("mail in another mailbox brought the follow-up back")
	}

	reply := s.bank.AddMessage(thread, gmailfake.Message{From: dana, To: []core.Address{bankOffice}, Subject: "Re: 2026-0502 closing",
		Text: "Attached is the payoff letter.", Headers: testkit.Verified(dana), SentAt: s.Clock.Now()})
	s.recordIn(s.bankID, thread, reply)
	s.settle(today)
	if r := s.report(today); len(r.Responses) != 1 || len(r.Reminders) != 0 || len(s.bank.Drafts()) != 0 {
		t.Errorf("after the reply: %d drafts, report %+v", len(s.bank.Drafts()), r)
	}
}

func TestOneMailboxDownDoesNotStopTheOther(t *testing.T) {
	s := newBankScene(t)
	s.bankClosing()
	askedFrom(s.bank, bankOffice)
	s.asked("2026-12-21")
	s.bank.SetRevoked(true)

	r := s.run(today)
	if len(r.Errors) != 1 || r.Errors[0].Source != "Gmail" || !strings.HasPrefix(r.Errors[0].Message, "Bank Closings mailbox: Gmail is not connected") ||
		r.Errors[0].MailboxID != s.bankID {
		t.Fatalf("errors: %+v", r.Errors)
	}
	if got := s.share(r, s.bankID).Counts; got != (core.ReportCounts{FollowUpsNotProcessed: 1}) {
		t.Errorf("the counts of the mailbox that is down: %+v", got)
	}
	if len(r.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 || r.Counts.FollowUpsNotProcessed != 1 {
		t.Errorf("the default mailbox: %d drafts, report %+v", len(s.Mailbox.Drafts()), r)
	}
	s.bank.SetRevoked(false)
	if r := s.later(today); len(r.Errors) != 0 || len(r.Reminders) != 2 || len(s.bank.Drafts()) != 1 {
		t.Errorf("after the repair: %+v", r)
	}
}

// The firm moves its bank closings to another mailbox during the day. A follow-up that has its
// reminder stays where it is until tomorrow: one person, one reminder. One without moves at once.
func TestAChangedMailboxNeverGivesASecondReminder(t *testing.T) {
	s := newBankScene(t)
	matterID := s.bankClosing()
	askedFrom(s.bank, bankOffice)
	askedFrom(s.Mailbox, office) // the firm had written from both
	if r := s.run(today); len(r.Reminders) != 1 || len(s.bank.Drafts()) != 1 {
		t.Fatalf("morning: %+v", r)
	}
	s.exec("update integrations set handles_fields = case when id = $1 then '{BANK CLOSING}'::text[] else '{}' end where provider = 'gmail'", s.MailboxID)
	r := s.later(today)
	if len(r.Reminders) != 1 || len(s.bank.Drafts()) != 1 || len(s.Mailbox.Drafts()) != 0 || s.mailboxOf(matterID) != s.bankID {
		t.Errorf("after the change: %d and %d drafts, report %+v", len(s.bank.Drafts()), len(s.Mailbox.Drafts()), r)
	}
}

func TestAFollowUpWithoutAReminderMovesWithItsMatter(t *testing.T) {
	s := newBankScene(t)
	matterID := s.bankClosing()
	thread := askedFrom(s.Mailbox, office) // the conversation is in the default mailbox only
	r := s.run(today)
	if len(r.Reminders) != 0 || len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "no_thread" || s.mailboxOf(matterID) != s.bankID {
		t.Fatalf("in the mailbox for bank closings: %+v", r)
	}
	s.exec("update integrations set handles_fields = case when id = $1 then '{BANK CLOSING}'::text[] else '{}' end where provider = 'gmail'", s.MailboxID)
	r = s.later(today)
	if d := s.Mailbox.Drafts(); len(r.Reminders) != 1 || len(r.Exceptions) != 0 || len(d) != 1 || d[0].ThreadID != thread || s.mailboxOf(matterID) != s.MailboxID {
		t.Errorf("after the move: %+v, report %+v", d, r)
	}
	if len(s.bank.Drafts()) != 0 {
		t.Error("a draft was left in the mailbox the matter moved away from")
	}
}

// Without a mailbox for them, bank closings are skipped as before, and the report says what to do.
func TestBankClosingsWithoutAMailboxAreSkipped(t *testing.T) {
	s := newScene(t, now)
	s.task(s.matter("2026-0502", "BANK CLOSING", "Yes"), "Follow up with seller attorney re: payoff letter")
	r := s.run(today)
	if r.Counts.FollowUpsSkipped != 1 || len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "excluded_matter" ||
		!strings.Contains(r.Exceptions[0].Detail, "no mailbox is set to handle bank-closing matters") {
		t.Errorf("report: %+v", r)
	}
	// What is skipped is listed with the default mailbox, where it would be followed up from.
	if r.Exceptions[0].MailboxID != s.MailboxID || len(r.Mailboxes) != 1 || r.Mailboxes[0] != (core.ReportMailbox{MailboxID: s.MailboxID, Counts: core.ReportCounts{FollowUpsSkipped: 1}}) {
		t.Errorf("the mailbox of what was skipped: %+v, %+v", r.Exceptions[0], r.Mailboxes)
	}
	s.noDrafts()
}

// PRD FR-17: the follow-up is about one conversation, but the firm writes to the same attorney
// about the same matter many times. Every conversation that the monitor reads and that names
// the matter is kept as the matter's, so that the Conversations screen can list them.
func TestEveryConversationOfTheMatterWithThePersonIsNoted(t *testing.T) {
	s := newScene(t, at("2026-12-23"))
	thread, _ := s.asked("2026-12-21")
	other := func(subject, text string) string {
		id := s.Mailbox.AddThread()
		s.Mailbox.AddMessage(id, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: subject, Text: text,
			Labels: []string{"SENT"}, SentAt: at("2026-12-14")})
		return id
	}
	closing := other("2026-0412 closing date", "Is January 8 possible?")
	elsewhere := other("2026-0999 closing", "Please send the deed.") // names another matter's number
	lunch := other("Lunch", "Are you free on Friday?")               // names no matter

	if r := s.run(today); len(r.Reminders) != 1 || len(r.Exceptions)+len(r.Errors) != 0 {
		t.Fatalf("report: %+v", r)
	}
	if d := s.Mailbox.Drafts(); len(d) != 1 || d[0].ThreadID != thread {
		t.Errorf("the reminder was drafted in %+v, want the conversation that asks for the contract", d)
	}
	var kept string
	err := s.DB.Owner.QueryRow(s.ctx, `select string_agg(provider_thread_id || ' ' || link_method || ' ' || message_count, ', ' order by provider_thread_id)
		from matter_threads where firm_id = $1`, s.FirmID).Scan(&kept)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{thread + " matter_number 1", closing + " matter_number 1"}
	slices.Sort(want)
	if kept != strings.Join(want, ", ") {
		t.Errorf("kept as the matter's: %s\nwant %s (not %s or %s)", kept, strings.Join(want, ", "), elsewhere, lunch)
	}
	// The next look keeps the same two, and no email text.
	s.later(today)
	var rows, withText int
	err = s.DB.Owner.QueryRow(s.ctx, "select count(*), count(*) filter (where t::text like '%January 8%' or t::text like '%signed contract%') from matter_threads t").
		Scan(&rows, &withText)
	if err != nil || rows != 2 || withText != 0 {
		t.Errorf("after the next look: %d rows, %d with email text, %v", rows, withText, err)
	}
}

// PRD FR-09, version 1.5: the switch is each mailbox's own. The mailbox that may send does, and the
// other's reminder stays a draft, whichever of the two it is.
func TestOnlyTheMailboxWithItsSwitchOnSends(t *testing.T) {
	for name, bankSends := range map[string]bool{"the bank closings": true, "the default mailbox": false} {
		t.Run(name, func(t *testing.T) {
			s := newBankScene(t)
			bankMatter := s.bankClosing()
			askedFrom(s.bank, bankOffice)
			s.asked("2026-12-21")
			on, sends, waits := s.MailboxID, s.Mailbox, s.bank
			if bankSends {
				on, sends, waits = s.bankID, s.bank, s.Mailbox
			}
			s.exec("update integrations set send_reminders = true where id = $1", on)
			for _, r := range []core.DailyReport{s.run(today), s.later(today)} {
				if len(sends.Sent()) != 1 || len(sends.Drafts()) != 0 || len(waits.Sent()) != 0 || len(waits.Drafts()) != 1 {
					t.Fatalf("the mailbox that may send: %d sent, %d drafts; the other: %d sent, %d drafts",
						len(sends.Sent()), len(sends.Drafts()), len(waits.Sent()), len(waits.Drafts()))
				}
				if len(r.Reminders) != 2 {
					t.Fatalf("report: %+v", r)
				}
				for _, m := range r.Reminders {
					if m.Sent != (m.MailboxID == on) {
						t.Errorf("the report says of %s: sent %t", m.Matter, m.Sent)
					}
				}
			}
			if s.mailboxOf(bankMatter) != s.bankID || s.sendings() != 1 {
				t.Errorf("%d sendings on record", s.sendings())
			}
		})
	}
}

// DECISIONS 2.14: Gmail's ids are unique within one mailbox only, and the first conversations of two
// mailboxes have the same id here. A draft that an unfinished look left in one mailbox is known the
// next day also when the other mailbox has such a draft in a conversation of the same id.
func TestAnUnfinishedDraftIsKnownByItsMailbox(t *testing.T) {
	s := newBankScene(t)
	s.bankClosing()
	bankThread := askedFrom(s.bank, bankOffice)
	thread, _ := s.asked("2026-12-21")
	if thread != bankThread {
		t.Fatal("the conversations have different ids, so this test does not prove what it says")
	}
	s.run(today)
	s.exec("delete from reminder_events where event_type = 'reminder_drafted'") // what looks that could not finish leave
	s.Clock.Advance(24 * time.Hour)
	r := s.run(today.AddDays(1))
	if len(s.Mailbox.Drafts()) != 1 || len(s.bank.Drafts()) != 1 || len(r.Reminders) != 2 {
		t.Errorf("the next day: %d and %d drafts, report %+v", len(s.Mailbox.Drafts()), len(s.bank.Drafts()), r)
	}
}

// PRD 6A steps 1 and 11: the task of a bank closing waits for its custom day in the report of the
// mailbox that handles it, and is reminded from there.
func TestACustomReminderInAnotherMailbox(t *testing.T) {
	s := newBankScene(t)
	id := s.matter("2026-0502", "BANK CLOSING", "Yes")
	task := s.task(id, "Follow up with seller attorney re: payoff letter")
	askedFrom(s.bank, bankOffice)
	s.reminds(task, monday)
	r := s.run(today)
	if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "custom_reminder" || r.Exceptions[0].MailboxID != s.bankID ||
		s.share(r, s.bankID).Counts != (core.ReportCounts{FollowUpsSkipped: 1}) || s.share(r, s.MailboxID).Counts != (core.ReportCounts{}) {
		t.Errorf("before the day: %+v", r)
	}
	r = s.on(monday)
	if len(s.bank.Drafts()) != 1 || len(s.Mailbox.Drafts()) != 0 || len(r.Reminders) != 1 || r.Reminders[0].MailboxID != s.bankID || s.open() != 0 {
		t.Errorf("on the day: %d and %d drafts, %+v", len(s.bank.Drafts()), len(s.Mailbox.Drafts()), r)
	}
}
