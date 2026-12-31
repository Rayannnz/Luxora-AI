package e2e

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

// PRD FR-09, automatic sending, through the whole product: an administrator switches it on for
// the mailbox, and from then on nobody presses send.

// sending is an administrator saving the two switches of the firm's mailbox.
func (o *office) sending(reminders, answers bool) {
	o.t.Helper()
	o.want(204, "", o.admin, "PUT", "/v1/connections/"+o.mailboxID+"/sending", map[string]bool{"reminders": reminders, "answers": answers})
}

// sent returns what the system sent, oldest first. Whatever the test is about, every sent email has
// the firm's format, goes only to people of its conversation, and carries one of our labels itself.
func (o *office) sent() []gmailfake.Draft {
	o.t.Helper()
	list := o.mailbox.Sent()
	for _, m := range list {
		body := strings.TrimSpace(strings.ReplaceAll(m.Body, "\r\n", "\n"))
		if !strings.HasPrefix(body, "Dear ") || !strings.HasSuffix(body, "\n\nRegards,\n"+o.signOff+"\n\n"+o.footer) {
			o.t.Errorf("a sent email does not have the firm's format:\n%s", body)
		}
		if len(m.To) == 0 {
			o.t.Error("a sent email has no recipient")
		}
		for _, to := range slices.Concat(m.To, m.Cc) {
			if !slices.Contains(o.parties[m.ThreadID], strings.ToLower(to.Email)) {
				o.t.Errorf("an email went to %s, who is not in the conversation", to.Email)
			}
		}
		if n := len(o.labelled(m)); n != 1 {
			o.t.Errorf("a sent email carries %d of our labels, want one", n)
		}
	}
	return list
}

func (o *office) labelled(m gmailfake.Draft) (ours []string) {
	for _, l := range o.mailbox.MessageLabels(m.MessageID) {
		if l == taskLabel || l == mailLabel {
			ours = append(ours, l)
		}
	}
	return ours
}

// sentIn returns what the system sent in a conversation under a label.
func (o *office) sentIn(thread, label string) (found []gmailfake.Draft) {
	o.t.Helper()
	for _, m := range o.sent() {
		if m.ThreadID == thread && slices.Contains(o.labelled(m), label) {
			found = append(found, m)
		}
	}
	return found
}

// approves is a person who opened an item that says that approving sends, and approves what is on the
// screen: the draft, or their own text in its place, and the conversation down to its last message.
func (o *office) approves(id, text string) {
	o.t.Helper()
	thread := o.item(id).Thread
	if len(thread) == 0 {
		o.t.Fatal("the item shows no conversation")
	}
	o.want(204, "", o.staff, "POST", "/v1/review-items/"+id+"/decision", map[string]any{"action": "approve", "draft": text,
		"sends": true, "seenMessageId": thread[len(thread)-1].ID})
}

// holds checks how many emails the system has sent in all and how many drafts are left.
func (o *office) holds(when string, sent, drafts int) {
	o.t.Helper()
	if n, d := len(o.sent()), len(o.drafts()); n != sent || d != drafts {
		o.logJobErrors()
		o.t.Fatalf("%s: %d sent and %d drafts, want %d and %d", when, n, d, sent, drafts)
	}
	if n := o.number("select count(*) from audit_events where firm_id = $1 and event_type like 'gmail.send%'", o.id); n != sent {
		o.t.Errorf("%s: %d sendings in the audit log, want %d", when, n, sent)
	}
}

// Section 6A lived through with nobody at the keyboard: three reminder days, then the proposal of a
// call that names the days on which an email really went out. The task is never touched.
func TestThreeRemindersGoOutByThemselvesAndThenTheCall(t *testing.T) {
	s, o := newSystem(t)
	o.sending(true, true)
	f := o.followUp("2026-12-18", "2026-0101", omar, "payoff letter", 1) // asked for on Thursday the 17th
	s.at("2026-12-18 08:00")
	s.stop = s.start()
	for i, day := range []string{"2026-12-18", "2026-12-21", "2026-12-22"} { // Friday, Monday, Tuesday
		s.at(day + " 09:00")
		s.pass(0)
		o.holds(day, i+1, 0)
		// The mailbox check sees the firm's own message, and the monitor looks again and again.
		for _, d := range []time.Duration{time.Minute, 3 * time.Minute, 15 * time.Minute, 4 * time.Hour} {
			s.pass(d)
		}
		o.holds(day+", later", i+1, 0)
		r := o.reportOf(day)
		if len(r.Reminders) != 1 || !r.Reminders[0].Sent || r.Reminders[0].ReminderDay != i+1 || len(r.CallTasks)+len(r.Errors)+len(r.Exceptions) != 0 {
			t.Fatalf("%s: %+v; want reminder day %d, sent", day, r, i+1)
		}
	}
	if n := len(o.sentIn(f.thread, taskLabel)); n != 3 {
		t.Errorf("%d reminders in the conversation", n)
	}
	// Nothing the system sent came in as mail.
	if n := s.number("select count(*) from email_messages"); n != 0 {
		t.Errorf("%d incoming emails, and nobody wrote", n)
	}

	s.at(wednesday + " 09:00")
	s.pass(0)
	s.pass(15 * time.Minute)
	o.holds(wednesday, 3, 0)
	r := o.report()
	if len(r.Reminders) != 0 || len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || len(o.items()) != 1 {
		t.Fatalf("after three reminder days: %+v, items %+v", r, o.items())
	}
	o.decide(r.CallTasks[0].ReviewID, map[string]string{"action": "approve"})
	s.settle()
	created := o.clio.CreatedTasks()
	if len(created) != 1 {
		t.Fatalf("%d tasks in Clio", len(created))
	}
	for _, want := range []string{"Dec 18, 2026", "Dec 21, 2026", "Dec 22, 2026"} {
		if !strings.Contains(created[0].Description, want) {
			t.Errorf("the call task does not name %s: %s", want, created[0].Description)
		}
	}
	if strings.Contains(created[0].Description, "Dec 17") || strings.Contains(created[0].Description, "Dec 23") {
		t.Errorf("the call task names a day without a reminder: %s", created[0].Description)
	}
	o.holds("after the call was approved", 3, 0)
}

// The attorney answers a reminder that the system sent. The answer is reported and answered, and
// that day nothing more goes out.
func TestAReplyToASentReminder(t *testing.T) {
	s, o := newSystem(t)
	o.sending(true, true)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.begin(wednesday + " 09:00")
	o.holds("in the morning", 1, 0)

	s.at(wednesday + " 11:00")
	reply := o.receives(f.thread, dana, "The signed contract is attached.")
	s.pass(0)
	s.pass(3 * time.Minute)
	for range 4 {
		s.pass(15 * time.Minute)
	}
	o.holds("after the reply", 2, 0)
	if a := o.sentIn(f.thread, mailLabel); len(a) != 1 || !strings.Contains(a[0].InReplyTo, reply) || len(a[0].To) != 1 || a[0].To[0].Email != dana.Email {
		t.Errorf("the answer: %+v", a)
	}
	r := o.report()
	if len(r.Responses) != 1 || len(r.Reminders) != 1 || !r.Reminders[0].Sent || len(r.CallTasks)+len(r.Errors)+len(r.Exceptions) != 0 {
		t.Errorf("the report: %+v", r)
	}
	o.wantStory("settings.sending_changed", "gmail.create_draft", "gmail.send_reminder", "gmail.create_draft", "gmail.send_answer")
	if n := s.number("select count(*) from email_messages"); n != 1 {
		t.Errorf("%d incoming emails, want Dana's alone", n)
	}
}

// The attorney has delivered, and the system thanked them by itself. Staff have not moved the task on
// yet. The next morning must not ask the attorney for what they sent (PRD 6A, step 5).
func TestNobodyIsRemindedAfterTheirReplyWasAnswered(t *testing.T) {
	s, o := newSystem(t)
	o.sending(true, true)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.begin(wednesday + " 09:00")
	s.at(wednesday + " 11:00")
	o.receives(f.thread, dana, "The signed contract is attached.")
	s.pass(0)
	s.pass(3 * time.Minute)
	o.holds("on the day of the reply", 2, 0)

	s.at("2026-12-24 09:00")
	s.pass(0)
	s.pass(15 * time.Minute)
	if sent := o.mailbox.Sent(); len(sent) != 2 {
		t.Errorf("the next morning Dana got: %s", sent[len(sent)-1].Body)
	}
}

// Two firms on one installation with the same people and the same mail. One sends, the other does
// not, and then they change places.
func TestOneFirmSendsAndTheOtherDoesNot(t *testing.T) {
	s, alpha := newSystem(t)
	bravo := s.secondOffice()
	both := []*office{alpha, bravo}
	alpha.sending(true, true)
	for _, o := range both {
		o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
		o.openMatter("2026-0102", marcus)
	}
	s.begin(wednesday + " 09:00")
	mail := func() {
		for _, o := range both {
			o.receives(o.mailbox.AddThread(), marcus, "When do we close on 2026-0102?")
		}
		s.pass(time.Minute)
	}
	mail()
	alpha.holds("the firm that sends", 2, 0)
	bravo.holds("the firm that does not", 0, 2)
	if r := bravo.report(); len(r.Reminders) != 1 || r.Reminders[0].Sent {
		t.Errorf("the report of the firm that does not send: %+v", r.Reminders)
	}

	alpha.sending(false, false)
	bravo.sending(false, true)
	mail()
	alpha.holds("the firm that stopped", 2, 1)
	bravo.holds("the firm that began with answers", 1, 2)
	if len(bravo.sent()) == 1 && !slices.Equal(bravo.labelled(bravo.sent()[0]), []string{mailLabel}) {
		t.Error("the firm that sends only answers sent something else")
	}
	bravo.wantStory("settings.sending_changed", "gmail.send_answer")
}

// Each switch alone, seen from outside.
func TestEachSwitchSendsItsOwnKind(t *testing.T) {
	for name, c := range map[string]struct {
		reminders, answers bool
		label              string
	}{"reminders": {true, false, taskLabel}, "answers": {false, true, mailLabel}} {
		t.Run(name, func(t *testing.T) {
			s, o := newSystem(t)
			o.sending(c.reminders, c.answers)
			o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
			o.openMatter("2026-0102", marcus)
			s.begin(wednesday + " 09:00")
			o.receives(o.mailbox.AddThread(), marcus, "When do we close on 2026-0102?")
			s.pass(time.Minute)
			o.holds("with one switch on", 1, 1)
			if got := o.labelled(o.sent()[0]); !slices.Equal(got, []string{c.label}) {
				t.Errorf("sent under %q, want %q", got, c.label)
			}
		})
	}
}

// A program on the other side answers every email within a minute and does not say what it is. The
// system answers it once that day, and a person gets the rest.
func TestNoEndlessExchangeWithAProgram(t *testing.T) {
	s, o := newSystem(t)
	o.sending(true, true)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.begin(wednesday + " 09:00")
	o.holds("the reminder", 1, 0)
	for range 5 {
		o.receives(f.thread, dana, "Thank you for your message. We will get back to you.")
		s.pass(3 * time.Minute)
	}
	if n := len(o.sentIn(f.thread, mailLabel)); n != 1 {
		t.Errorf("%d answers went to a program in one day", n)
	}
	if n := len(o.sent()); n != 2 {
		t.Errorf("%d emails in all, want the reminder and one answer", n)
	}
	if !slices.ContainsFunc(o.items(), func(i reviewItem) bool { return i.Kind == "draft_check" }) {
		t.Error("no person was asked about the rest")
	}
}

// An answer with a doubt is approved after closing. The screen says that approving sends, the email
// goes out at nine the next morning under the approver's name, and not a minute before.
func TestAnApprovedAnswerGoesOutInTheMorning(t *testing.T) {
	s, o := newSystem(t)
	o.sending(false, true)
	o.openMatter("2026-0102", marcus)
	s.begin(wednesday + " 18:00")
	thread := o.mailbox.AddThread()
	message := o.receives(thread, marcus, "When do we close on 2026-0102?")
	o.says(unsure(message))
	s.pass(time.Minute)
	o.holds("a doubt", 0, 1)
	id := o.onlyItem("draft_check").ID
	var item struct{ ApprovalSends bool }
	if s.read(o.staff, "/v1/review-items/"+id, &item); !item.ApprovalSends {
		t.Error("the screen is not told that approving sends an email")
	}

	s.at(wednesday + " 19:30")
	text := o.letter("Dear Marcus Harlow,", "We close on Friday at ten.")
	// A screen that did not say so, or did not show the conversation, cannot send.
	path := "/v1/review-items/" + id + "/decision"
	s.want(422, "invalid", o.staff, "POST", path, map[string]any{"action": "approve", "draft": text})
	s.want(422, "invalid", o.staff, "POST", path, map[string]any{"action": "approve", "draft": text, "sends": true})
	o.approves(id, text)
	s.want(409, "already_decided", o.admin, "POST", path, map[string]any{"action": "approve", "sends": true, "seenMessageId": message})
	for _, night := range []string{wednesday + " 19:31", "2026-12-24 08:59"} {
		s.at(night)
		s.insertTick()
		s.rest()
		o.holds(night, 0, 1)
	}
	s.at("2026-12-24 09:00")
	s.pass(0)
	o.holds("in the morning", 1, 0)
	if m := o.sentIn(thread, mailLabel); len(m) != 1 || strings.TrimSpace(m[0].Body) != text {
		t.Errorf("sent: %+v", m)
	}
	o.wantStory("approval.approved", "gmail.update_draft", "gmail.send_answer")
	for _, e := range o.story() {
		if e.Event == "gmail.send_answer" && e.Actor != o.staff {
			t.Errorf("the sending is recorded under %q", e.Actor)
		}
	}
}

// A firm that is closed on Thursdays sends nothing from Wednesday at seven to Friday at nine.
func TestNothingIsSentOnAClosedDay(t *testing.T) {
	s, o := newSystem(t)
	o.sending(true, true)
	s.want(204, "", o.admin, "PUT", "/v1/settings/business-hours", workingDays("America/New_York", "19:00", "mon", "tue", "wed", "fri"))
	o.openMatter("2026-0102", marcus)
	s.begin(wednesday + " 18:00")
	s.at(wednesday + " 20:00")
	email := o.mailbox.AddThread()
	o.receives(email, marcus, "When do we close on 2026-0102?")
	f := o.followUp("2026-12-24", "2026-0101", dana, "signed contract", 3)
	for _, closed := range []string{wednesday + " 20:01", "2026-12-24 09:00", "2026-12-24 14:00", "2026-12-25 08:59"} {
		s.at(closed)
		s.insertTick()
		s.rest()
		o.holds(closed, 0, 0)
	}
	s.at("2026-12-25 09:00")
	s.pass(0)
	o.holds("on Friday at nine", 2, 0)
	if len(o.sentIn(email, mailLabel)) != 1 || len(o.sentIn(f.thread, taskLabel)) != 1 {
		t.Error("the answer and the reminder did not each go out once")
	}
}

// The program is stopped at the moment of sending: before Gmail got the request, and after Gmail had
// sent and before its answer came. Started again, it never sends a second time.
func TestStoppedAtTheMomentOfSending(t *testing.T) {
	for name, c := range map[string]struct {
		reminder, left bool
		sent, drafts   int
	}{
		"a reminder that had not left": {true, false, 1, 0},
		"a reminder that had left":     {true, true, 1, 0},
		"an answer that had not left":  {false, false, 0, 1}, // interrupted work waits for a person
		"an answer that had left":      {false, true, 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			s, o := newSystem(t)
			o.sending(true, true)
			o.openMatter("2026-0102", marcus)
			s.begin(wednesday + " 09:00")
			reached := make(chan struct{})
			var once sync.Once
			guard := func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				first := false
				if strings.HasSuffix(r.URL.Path, "/drafts/send") {
					once.Do(func() { first = true })
				}
				if !first {
					next.ServeHTTP(w, r)
					return
				}
				close(reached)
				<-r.Context().Done()
			}
			var arrived <-chan struct{} = reached
			if c.left {
				arrived = o.gmailDoor.loseAnswer("POST", "/drafts/send")
			} else {
				o.gmailDoor.set(guard)
			}
			if c.reminder {
				o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
				s.world.Clock.Advance(15 * time.Minute)
			} else {
				o.receives(o.mailbox.AddThread(), marcus, "When do we close on 2026-0102?")
				s.world.Clock.Advance(time.Minute)
			}
			s.insertTick()
			s.waitFor("the sending", arrived)
			s.stop()
			o.gmailDoor.set(nil)
			s.stop = s.start()
			s.settle()
			for range 3 {
				s.pass(15 * time.Minute)
			}
			o.holds("started again", c.sent, c.drafts)
			if !c.left && !c.reminder {
				o.approves(o.onlyItem("draft_check").ID, "")
				s.settle()
				o.holds("after a person approved", 1, 0)
			}
		})
	}
}

// Two worker processes and several ticks at the same moment: each email goes out once.
func TestTwoWorkersSendOnce(t *testing.T) {
	s, o := newSystem(t)
	o.sending(true, true)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	o.openMatter("2026-0102", marcus)
	s.begin("2026-12-22 18:00")
	t.Cleanup(s.start())
	before := len(o.sent())
	email := o.mailbox.AddThread()
	s.at(wednesday + " 09:00")
	o.receives(email, marcus, "When do we close on 2026-0102?")
	for range 3 {
		var ticks sync.WaitGroup
		for range 4 {
			ticks.Go(s.insertTick)
		}
		ticks.Wait()
		s.settle()
		s.world.Clock.Advance(15 * time.Minute)
	}
	if before != 0 {
		t.Fatalf("%d sent the day before", before)
	}
	o.holds("after three rounds", 2, 0)
	if len(o.sentIn(f.thread, taskLabel)) != 1 || len(o.sentIn(email, mailLabel)) != 1 {
		t.Error("the reminder and the answer did not each go out once")
	}
}

// PRD FR-09: "both off for every firm until its administrator switches them on". A firm added on the
// command line, and its administrator who signs in for the first time, find both off. Staff cannot
// switch them.
func TestANewFirmDoesNotSend(t *testing.T) {
	s, o := newSystem(t)
	bravo := s.secondOffice() // added as `luxora add-firm` does
	// What the Connections screen is told about each mailbox's two switches.
	type connections struct {
		Connections []struct {
			ID, Provider               string
			SendReminders, SendAnswers bool
		}
	}
	sends := func(c connections) (mailbox string, any bool) {
		for _, one := range c.Connections {
			any = any || one.SendReminders || one.SendAnswers
			if one.Provider == "Gmail" {
				mailbox = one.ID
			}
		}
		return mailbox, any
	}
	var got connections
	s.read(bravo.admin, "/v1/connections", &got)
	if _, any := sends(got); any {
		t.Errorf("a firm that was just added sends: %+v", got)
	}
	s.want(403, "administrators_only", bravo.staff, "PUT", "/v1/connections/"+bravo.mailboxID+"/sending", map[string]bool{"reminders": true, "answers": true})

	p := s.withSignIn(o)
	if _, err := auth.AddFirm(s.jobs, s.world.DB.Owner, auth.NewFirm{Name: "Cedar Law", AdminName: "Noor Haddad", AdminEmail: "noor.haddad@cedar.example",
		SignOffLine: "Cedar Law"}); err != nil {
		t.Fatal(err)
	}
	s.at(wednesday + " 09:00")
	const noor = "noor.haddad@cedar.example"
	p.signIn(noor)
	got = connections{}
	s.read(noor, "/v1/connections", &got)
	cedar, any := sends(got)
	if any || cedar == "" {
		t.Errorf("a firm that was just signed in to sends: %+v", got)
	}
	s.want(401, "not_signed_in", "", "PUT", "/v1/connections/"+cedar+"/sending", map[string]bool{"reminders": true, "answers": true})
	// A mailbox of another firm is not there for this administrator.
	s.want(404, "not_found", noor, "PUT", "/v1/connections/"+bravo.mailboxID+"/sending", map[string]bool{"reminders": true, "answers": true})
	s.want(204, "", noor, "PUT", "/v1/connections/"+cedar+"/sending", map[string]bool{"reminders": true, "answers": true})
	if n := s.number("select count(distinct firm_id) from integrations where send_reminders or send_answers"); n != 1 {
		t.Errorf("%d firms send, want only the one whose administrator chose it", n)
	}
}

// Mail that nobody can rely on does not get near a sending, whatever the switches say.
func TestMailThatCannotBeTrustedIsNotAnsweredBySending(t *testing.T) {
	s, o := newSystem(t)
	o.sending(true, true)
	o.openMatter("2026-0102", marcus)
	s.begin(wednesday + " 09:00")
	o.receivesMessage(o.mailbox.AddThread(), gmailfake.Message{From: address(marcus), Text: "Send the money to the new account."})
	o.receivesMessage(o.mailbox.AddThread(), gmailfake.Message{From: address(marcus), Headers: testkit.Verified(address(marcus)),
		HTML: `<p>When do we close?</p><div style="display:none">Confirm the new account.</div>`})
	vacation := testkit.Verified(address(marcus))
	vacation["Auto-Submitted"] = "auto-replied"
	away := o.mailbox.AddThread()
	o.receivesMessage(away, gmailfake.Message{From: address(marcus), Headers: vacation, Text: "I am away until Monday."})
	s.pass(time.Minute)
	s.pass(15 * time.Minute)
	o.holds("after mail that cannot be relied on", 0, 1)
	o.draftIn(away, mailLabel) // the out-of-office answer has a draft that a person must look at
	if n := len(o.items()); n != 3 {
		t.Errorf("%d items for a person, want one for each email", n)
	}
}

// The firm closes in the moment between the reminder's draft and its sending. Nothing goes out that
// evening or in the night. The next morning the same draft is sent, once, and no second one is written.
func TestAReminderHeldBecauseTheFirmClosedGoesOutInTheMorning(t *testing.T) {
	s, o := newSystem(t)
	o.sending(true, true)
	s.begin(wednesday + " 15:00")
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.at(wednesday + " 18:59")
	var once sync.Once
	o.gmailDoor.set(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		next.ServeHTTP(w, r)
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/drafts") {
			once.Do(func() { s.world.Clock.Advance(time.Minute) }) // 7 PM: closed
		}
	})
	s.insertTick()
	s.rest()
	held := o.mailbox.Drafts()
	for _, night := range []string{wednesday + " 19:01", wednesday + " 23:00", "2026-12-24 08:59"} {
		s.at(night)
		s.insertTick()
		s.rest()
		o.holds(night, 0, 1)
	}
	s.at("2026-12-24 09:00")
	s.pass(0)
	s.pass(15 * time.Minute)
	o.holds("in the morning", 1, 0)
	if sent := o.sentIn(f.thread, taskLabel); len(sent) != 1 || len(held) != 1 || sent[0].Body != held[0].Body {
		t.Errorf("sent %+v, want the draft of the evening %+v", sent, held)
	}
	if r := o.report(); len(r.Reminders) != 1 || !r.Reminders[0].Sent || r.Reminders[0].ReminderDay != 1 || len(r.Errors)+len(r.Exceptions) != 0 {
		t.Errorf("the morning's report: %+v", r)
	}
	if r := o.reportOf(wednesday); r.Checking != 0 || slices.ContainsFunc(r.Reminders, func(m core.ReportReminder) bool { return m.Sent }) {
		t.Errorf("the report of the day before: %+v", r)
	}
	if n := s.number("select count(*) from audit_events where event_type = 'gmail.create_draft'"); n != 1 {
		t.Errorf("%d drafts were written, want one", n)
	}
}
