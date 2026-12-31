package e2e

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

// The email dashboard (PRD FR-18) and the email replies (FR-19), from an email's arrival to the
// moment it leaves, through the worker's own check of the mailbox and the API.

type waitingEmail struct {
	ID, MailboxID, FromName, FromEmail, Subject string
	AgeMinutes                                  int
	Kinds                                       []string
	FollowUp                                    bool
	GmailURL                                    string
}

type dashboard struct {
	ResponseMinutes, WindowHours int
	Counts                       struct{ Staff, Priority, VIP, Lead int }
	Mailboxes                    []struct {
		Name          string
		Connected     bool
		LastCheckedAt *time.Time
		Count         int
	}
	Alerts []waitingEmail
}

func (o *office) dashboard() (d dashboard) {
	o.t.Helper()
	o.read(o.staff, "/v1/email-alerts", &d)
	return d
}

// waiting is what the dashboard lists, as "subject [lists] age", by subject: emails that arrived
// in the same moment have no order of their own.
func (o *office) waiting() string {
	o.t.Helper()
	var lines []string
	for _, a := range o.dashboard().Alerts {
		lines = append(lines, fmt.Sprintf("%s %v %dm", a.Subject, a.Kinds, a.AgeMinutes))
	}
	slices.Sort(lines)
	return strings.Join(lines, "; ")
}

func (d dashboard) alert(t *testing.T, subject string) waitingEmail {
	t.Helper()
	i := slices.IndexFunc(d.Alerts, func(a waitingEmail) bool { return a.Subject == subject })
	if i < 0 {
		t.Fatalf("the dashboard does not list %q: %+v", subject, d.Alerts)
	}
	return d.Alerts[i]
}

// replies is what the Email Replies screen says of each conversation, as "subject: state".
func (o *office) replies() string {
	o.t.Helper()
	var answer struct {
		Replies []struct {
			Subject, State string
			Unread         bool
			RepliedBy      *struct{ How, Name string }
		}
	}
	o.read(o.staff, "/v1/email-replies", &answer)
	var lines []string
	for _, r := range answer.Replies {
		line := r.Subject + ": " + r.State
		if r.Unread {
			line += ", unread"
		}
		if r.RepliedBy != nil {
			line += ", answered " + r.RepliedBy.How
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return strings.Join(lines, "; ")
}

func (o *office) arrives(from core.Contact, subject, text string) (thread, message string) {
	thread = o.mailbox.AddThread()
	return thread, o.receivesMessage(thread, gmailfake.Message{From: address(from), Subject: subject, Text: text, Headers: testkit.Verified(address(from))})
}

func TestAnEmailOnTheDashboardFromItsArrivalUntilItLeaves(t *testing.T) {
	s, o := newSystem(t)
	// Nobody here has a matter in Clio, so the answering of email leaves these conversations to
	// the staff and writes no draft of its own.
	vip := core.Contact{Name: "Morgan Ellis", Email: "morgan.ellis@ellis-family.example"}
	form := core.Contact{Name: "Website enquiry form", Email: "enquiries@forms.example"}
	stranger := core.Contact{Name: "Riley Stone", Email: "riley@stone-title.example"}
	// A VIP client is taken from Clio's address book, where the address stands in capitals, as a
	// lead source's is typed: a list of contacts does not care.
	inClio := o.clio.AddContact(core.Contact{Name: vip.Name, Email: strings.ToUpper(vip.Email)})
	s.want(204, "", o.staff, "POST", "/v1/contacts", map[string]string{"kind": "vip", "clioContactId": inClio})
	s.want(204, "", o.staff, "POST", "/v1/contacts", map[string]string{"kind": "lead", "name": form.Name, "email": strings.ToUpper(form.Email)})
	s.begin(wednesday + " 09:00")
	if d := o.dashboard(); d.ResponseMinutes != 60 || d.WindowHours != 24 || len(d.Alerts) != 0 || len(d.Mailboxes) != 1 || !d.Mailboxes[0].Connected {
		t.Fatalf("an empty morning: %+v", d)
	}

	// Three emails arrive. For an hour they are the staff's to answer in peace: nothing is late.
	asked, _ := o.arrives(stranger, "Payoff letter", "Could you send the payoff letter? Private words.")
	_, vipMessage := o.arrives(vip, "Our closing date", "Is the closing still on the 8th?")
	o.arrives(form, "New enquiry", "A visitor asks for a call.")
	s.pass(time.Minute)
	if got := o.waiting(); got != "" {
		t.Errorf("after a minute the dashboard lists: %s", got)
	}
	if got, want := o.replies(), "New enquiry: awaiting, unread; Our closing date: awaiting, unread; Payoff letter: awaiting, unread"; got != want {
		t.Errorf("the replies after a minute:\n got %s\nwant %s", got, want)
	}
	s.pass(58 * time.Minute)
	if got := o.waiting(); got != "" {
		t.Errorf("a minute before the hour the dashboard lists: %s", got)
	}

	// After the hour all three are listed: each once, with the lists its sender is on.
	s.pass(2 * time.Minute)
	if got, want := o.waiting(), "New enquiry [lead] 61m; Our closing date [vip] 61m; Payoff letter [] 61m"; got != want {
		t.Errorf("after the hour:\n got %s\nwant %s", got, want)
	}
	d := o.dashboard()
	if d.Counts.Staff != 3 || d.Counts.VIP != 1 || d.Counts.Lead != 1 || d.Counts.Priority != 0 || d.Mailboxes[0].Count != 3 {
		t.Errorf("the counts: %+v, in the mailbox %d", d.Counts, d.Mailboxes[0].Count)
	}
	if at := d.Mailboxes[0].LastCheckedAt; at == nil || !at.Equal(s.world.Clock.Now()) {
		t.Errorf("the mailbox was last checked at %v, and it is %v", at, s.world.Clock.Now())
	}
	for _, a := range d.Alerts {
		if a.MailboxID != o.mailboxID || !strings.HasPrefix(a.GmailURL, "https://accounts.google.com/AccountChooser?Email=") || a.FollowUp {
			t.Errorf("an alert: %+v", a)
		}
	}
	// The preview reads the one email from the mailbox, and Gmail still counts it as unread.
	preview := string(s.want(200, "", o.staff, "GET", "/v1/email-alerts/"+d.alert(t, "Our closing date").ID+"/preview", nil))
	if !strings.Contains(preview, "Is the closing still on the 8th?") || strings.Contains(preview, "Private words") {
		t.Errorf("the preview: %s", preview)
	}
	s.pass(time.Minute)
	if n := len(o.dashboard().Alerts); n != 3 {
		t.Errorf("%d emails are listed after a preview, want all three", n)
	}

	// A person begins an answer. A draft answers nothing: the email stays, and the replies say
	// that work is in progress.
	mailbox, err := o.conns.Gmail(context.Background(), o.id, o.mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := mailbox.Thread(context.Background(), asked)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := mailbox.CreateReplyDraft(context.Background(), conversation.Messages[0], []core.Address{address(stranger)}, nil, "It is attached.")
	if err != nil {
		t.Fatal(err)
	}
	s.pass(time.Minute)
	if got := o.waiting(); !strings.Contains(got, "Payoff letter [] ") {
		t.Errorf("with a draft the dashboard lists: %s", got)
	}
	if got := o.replies(); !strings.Contains(got, "Payoff letter: in_progress, unread") {
		t.Errorf("the replies with a draft: %s", got)
	}

	// The answer is sent: the email leaves the dashboard, and the replies say who answered.
	o.mailbox.PersonSends(draft.ID)
	s.pass(time.Minute)
	if got, want := o.waiting(), "New enquiry [lead] 64m; Our closing date [vip] 64m"; got != want {
		t.Errorf("after the answer:\n got %s\nwant %s", got, want)
	}
	if got := o.replies(); !strings.Contains(got, "Payoff letter: completed") || strings.Contains(got, "Payoff letter: completed, unread, answered \"\"") {
		t.Errorf("the replies after the answer: %s", got)
	}

	// The VIP client's email is read and not answered. It leaves the dashboard too, and the
	// replies still wait for an answer: reading is not answering.
	o.mailbox.PersonReads(vipMessage)
	s.pass(time.Minute)
	if got, want := o.waiting(), "New enquiry [lead] 65m"; got != want {
		t.Errorf("after the reading:\n got %s\nwant %s", got, want)
	}
	if got := o.replies(); !strings.Contains(got, "Our closing date: awaiting;") && !strings.HasSuffix(got, "Our closing date: awaiting") {
		t.Errorf("the replies after the reading: %s", got)
	}
	if d := o.dashboard(); d.Counts.Staff != 1 || d.Counts.VIP != 0 || d.Counts.Lead != 1 {
		t.Errorf("the counts after the reading: %+v", d.Counts)
	}

	// The same person writes again in the answered conversation: it waits again, and after the
	// hour it is listed as a follow-up to the firm's answer.
	o.receivesMessage(asked, gmailfake.Message{From: address(stranger), Subject: "Re: Payoff letter", Text: "Thank you. One more question.",
		Headers: testkit.Verified(address(stranger))})
	s.pass(61 * time.Minute)
	if again := o.dashboard().alert(t, "Re: Payoff letter"); !again.FollowUp || again.AgeMinutes != 61 {
		t.Errorf("a newer email in an answered conversation: %+v", again)
	}

	// The mailbox loses its access. What was listed is as old as the last check: the dashboard
	// lists nothing of that mailbox and says that it is not checked, and so do the replies.
	o.mailbox.SetRevoked(true)
	s.pass(time.Minute)
	d = o.dashboard()
	if len(d.Alerts) != 0 || d.Counts.Staff != 0 || len(d.Mailboxes) != 1 || d.Mailboxes[0].Connected {
		t.Errorf("without access the dashboard says: %+v", d)
	}
	if got := o.replies(); got != "" {
		t.Errorf("without access the replies list: %s", got)
	}
}

// Nobody touches an email. It is listed for a day and then let go: the dashboard is for what can
// still be answered in time, and the replies keep saying that nobody answered.
func TestAnEmailThatNobodyTouchesLeavesTheDashboardAfterADay(t *testing.T) {
	s, o := newSystem(t)
	stranger := core.Contact{Name: "Riley Stone", Email: "riley@stone-title.example"}
	s.begin(wednesday + " 08:59") // the worker's first two ticks take a minute: it arrives at 09:00
	o.arrives(stranger, "Payoff letter", "Could you send the payoff letter?")
	s.pass(time.Minute)

	s.at(wednesday + " 17:00")
	s.pass(0)
	if got, want := o.waiting(), "Payoff letter [] 480m"; got != want {
		t.Errorf("at the end of the day:\n got %s\nwant %s", got, want)
	}
	// The day is counted to the minute: listed at 24 hours, and gone a minute later.
	s.at("2026-12-24 09:00")
	s.pass(0)
	if got, want := o.waiting(), "Payoff letter [] 1440m"; got != want {
		t.Errorf("when the day is over:\n got %s\nwant %s", got, want)
	}
	s.pass(time.Minute)
	if got := o.waiting(); got != "" {
		t.Errorf("after a day the dashboard lists: %s", got)
	}
	if got, want := o.replies(), "Payoff letter: awaiting, unread"; got != want {
		t.Errorf("the replies after a day:\n got %s\nwant %s", got, want)
	}
}

// PRD FR-18: a client of Clio is a priority contact without anybody adding it. An email from that
// client carries the mark on the dashboard, from each address Clio has for the client, for as long as
// Clio says so, and only at the firm whose client it is.
func TestAClientOfClioIsAPriorityContactOnTheDashboard(t *testing.T) {
	s, o := newSystem(t)
	bravo := s.secondOffice()
	rosa := core.Contact{ProviderID: "700", Name: "Rosa Ibarra", IsClient: true, Email: "Rosa@Ibarra.example"}
	o.clio.AddContact(rosa)
	o.clio.SetMoreEmails(rosa.ProviderID, "rosa.ibarra@work.example")
	fromWork := core.Contact{Name: rosa.Name, Email: "rosa.ibarra@work.example"}
	stranger := core.Contact{Name: "Riley Stone", Email: "riley@stone-title.example"}
	s.begin(wednesday + " 09:00")
	type listed struct {
		Contacts []struct {
			ID, Email string
			Automatic bool
		}
	}
	var list listed
	if s.read(o.staff, "/v1/contacts?kind=priority", &list); len(list.Contacts) != 2 || !list.Contacts[0].Automatic || !list.Contacts[1].Automatic {
		t.Fatalf("after the first reading of Clio the priority contacts are %+v, want Rosa's two addresses", list)
	}

	o.arrives(rosa, "Our closing date", "Is the closing still on the 8th?")
	o.arrives(fromWork, "From my office", "Please use this address.")
	o.arrives(stranger, "Payoff letter", "Could you send the payoff letter?")
	bravo.arrives(rosa, "Our closing date", "Is the closing still on the 8th?")
	s.pass(time.Minute)
	s.pass(60 * time.Minute)
	if got, want := o.waiting(), "From my office [priority] 61m; Our closing date [priority] 61m; Payoff letter [] 61m"; got != want {
		t.Errorf("after the hour:\n got %s\nwant %s", got, want)
	}
	if d := o.dashboard(); d.Counts.Staff != 3 || d.Counts.Priority != 2 || d.Counts.VIP != 0 || d.Counts.Lead != 0 {
		t.Errorf("the counts: %+v", d.Counts)
	}
	if got, want := bravo.waiting(), "Our closing date [] 61m"; got != want {
		t.Errorf("at the firm whose client she is not:\n got %s\nwant %s", got, want)
	}

	// Clio cannot be read: the list and the marks stay. Then she is no client any more, and with the
	// next reading of Clio her emails lose the mark. They still wait for an answer.
	o.clio.Forbid("contacts")
	rosa.IsClient = false
	o.clio.AddContact(rosa)
	// The monitor goes first at a quarter of an hour, and our copy of Clio is read a minute later.
	nextReading := func() { s.pass(15 * time.Minute); s.pass(time.Minute) }
	nextReading()
	if d := o.dashboard(); d.Counts.Priority != 2 {
		t.Errorf("while Clio refuses its contacts %d emails are marked, want both", d.Counts.Priority)
	}
	if n := s.number("select count(*) from river.river_job where kind = 'clio_clients' and args ->> 'firm_id' = $1 and errors is not null", o.id); n != 1 {
		t.Errorf("%d readings of the address book failed, want the one that Clio refused", n)
	}
	o.clio.Forbid()
	nextReading()
	if got, want := o.waiting(), "From my office [] 93m; Our closing date [] 93m; Payoff letter [] 93m"; got != want {
		t.Errorf("after she is no client any more:\n got %s\nwant %s", got, want)
	}
	list = listed{}
	if s.read(o.staff, "/v1/contacts?kind=priority", &list); len(list.Contacts) != 0 {
		t.Errorf("the priority contacts are still %+v", list)
	}
}
