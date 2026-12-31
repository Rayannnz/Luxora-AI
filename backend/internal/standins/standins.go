// Package standins serves the stand-in Gmail, Clio and AI servers together, filled with an
// invented scenario for the sample firm, so the whole product can be shown with no real account.
//
// The scenario's dates are counted back from today. On the first request of a new day, today's
// scenario is added on new matters and yesterday's follow-ups are moved out of the way, so
// the follow-up monitor finds one follow-up of each kind every day:
//
//	Harlow purchase    a request and one reminder, no reply: the next reminder is drafted
//	Okafor sale        the attorney replied yesterday
//	Ibarra sale        a note in Clio says staff called today
//	Whitcombe sale     the matter is dead, so it is left out
//	Delgado purchase   three reminder days without a reply: a call task is proposed
//	Tran purchase      the task does not say who must answer: a person decides
//
// POST /demo/reply makes the Harlow attorney answer now. The message arrives like any other
// mail, so it shows what the product does when a reply comes in during the day.
//
// POST /demo/send-new-conversation is a person pressing Send in Gmail on the draft of a new
// conversation (PRD FR-17): the product never sends that draft itself.
//
// Everything is kept in memory. After a restart today's scenario is there again, with the same
// ids, and what was drafted or created is gone.
package standins

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/seed"
)

// Servers are the three stand-ins.
type Servers struct {
	Mailbox *gmailfake.Server
	Clio    *cliofake.Server
	AI      *aifake.Server

	clock core.Clock
	loc   *time.Location

	mu    sync.Mutex
	day   core.Date   // the day of the latest scenario
	tasks []core.Task // its Clio tasks
	// open is today's conversation that waits for an answer, and its subject.
	open, subject string
	// enquiry is the unread email from the website's form, which nobody has answered.
	enquiry string
}

// New returns stand-ins with today's scenario. loc is the firm's timezone.
func New(clock core.Clock, loc *time.Location) *Servers {
	s := &Servers{Mailbox: gmailfake.New(seed.DemoMailbox, clock), Clio: cliofake.New(clock), AI: aifake.New(), clock: clock, loc: loc}
	s.Mailbox.AddLabel(string(core.LabelTaskDraft))
	s.Mailbox.AddLabel(string(core.LabelEmailReplies))
	// The database remembers how far the mailbox was read. After a restart the position must
	// be past that, never before it.
	s.Mailbox.AdvanceHistory(uint64(max(clock.Now().Sub(epoch)/time.Second, 0)))
	// Clio's address book holds the contacts that the sample firm's lists were taken from.
	for _, c := range seed.DemoContacts {
		if c.ClioID != "" {
			s.Clio.AddContact(core.Contact{ProviderID: c.ClioID, Name: c.Name, Email: c.Email, IsClient: c.Client})
		}
	}
	s.refresh()
	s.waiting()
	return s
}

// waiting adds two emails that arrived a few hours ago and that nobody has read or answered:
// one of a VIP client and one from the address new client inquiries come from (seed.DemoContacts).
// The email dashboard lists them for a day. They are added once, after the scenario, so the ids
// of the scenario's conversations stay what they are.
func (s *Servers) waiting() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	for i, m := range []struct{ subject, text string }{
		{"Question about our closing date", "Good morning, could you tell us whether the closing is still planned for the 8th?"},
		{"New enquiry: purchase of 14 Alder Lane", "A visitor of the website asks for a call about the purchase of a house."},
	} {
		who := seed.DemoContacts[i+1]
		from := core.Address{Name: who.Name, Email: who.Email}
		s.enquiry = s.Mailbox.AddThread(gmailfake.Message{From: from, To: []core.Address{office}, Subject: m.subject,
			Text: m.text + "\n\n" + who.Name, SentAt: now.Add(-time.Duration(3-i) * time.Hour),
			Headers: verified(core.Contact{Email: who.Email})})
	}
}

// ReadEnquiry is a person opening the website's enquiry in Gmail. Nobody answers it.
func (s *Servers) ReadEnquiry() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Mailbox.PersonOpens(s.enquiry)
}

// Handler serves all three on one address. Their paths do not overlap.
func (s *Servers) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/gmail/", s.Mailbox)
	mux.Handle("/upload/gmail/", s.Mailbox) // a draft with files
	mux.Handle("/api/v4/", s.Clio)
	mux.Handle("/v1/", s.AI)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("POST /demo/reply", func(w http.ResponseWriter, _ *http.Request) {
		s.Reply()
		_, _ = io.WriteString(w, "Dana Reyes has answered in the Harlow conversation. The mailbox check finds the message within a minute.\n")
	})
	mux.HandleFunc("POST /demo/read-enquiry", func(w http.ResponseWriter, _ *http.Request) {
		s.ReadEnquiry()
		_, _ = io.WriteString(w, "The enquiry from the website was read, as a person does in Gmail. It leaves the dashboard within a minute.\n")
	})
	mux.HandleFunc("POST /demo/send-new-conversation", func(w http.ResponseWriter, _ *http.Request) {
		// A draft that answers no message begins a conversation: the product writes no other such draft.
		for _, draft := range s.Mailbox.Drafts() {
			if draft.InReplyTo == "" && s.Mailbox.PersonSends(draft.ID) != "" {
				_, _ = io.WriteString(w, "The draft of the new conversation was sent, as a person does in Gmail. The product notices within two minutes.\n")
				return
			}
		}
		http.Error(w, "No draft of a new conversation waits in the mailbox.", http.StatusNotFound)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.refresh()
		mux.ServeHTTP(w, r)
	})
}

// Reply makes the attorney of today's Harlow conversation answer now.
func (s *Servers) Reply() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Mailbox.AddMessage(s.open, gmailfake.Message{From: address(danaReyes), To: []core.Address{office}, Subject: "Re: " + s.subject,
		Text:    "Good afternoon, the signed contract went out to you by courier today. Could you confirm when it arrives?\n\n" + danaReyes.Name,
		Headers: verified(danaReyes)})
}

func address(c core.Contact) core.Address { return core.Address{Name: c.Name, Email: c.Email} }

// alreadyRead is the labels of a reply of an earlier day: in the inbox, and read by staff that
// day. Left unread, a reply of yesterday at 11:00 is inside the dashboard's 24 hours until
// 11:00 today, so the demo's dashboard held three waiting emails in the morning and two after it.
var alreadyRead = []string{"INBOX"}

// verified is Gmail's own record that the sender is who they say.
func verified(c core.Contact) map[string]string {
	domain := c.Email[strings.Index(c.Email, "@")+1:]
	return map[string]string{"Authentication-Results": "mx.google.com; dkim=pass header.i=@" + domain +
		"; dmarc=pass (p=REJECT) header.from=" + domain}
}

func (s *Servers) refresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	today := core.On(s.clock.Now(), s.loc)
	if !today.After(s.day) {
		return
	}
	// Yesterday's follow-ups are not completed: the call task proposed yesterday can then still
	// be approved. They are due so late that no run finds them.
	for _, t := range s.tasks {
		later := today.AddDays(3650)
		t.DueDate, t.ETag, t.UpdatedAt = &later, "", time.Time{}
		s.Clio.AddTask(t)
	}
	s.day, s.tasks = today, nil
	s.add(today)
}

// epoch is where the ids of the scenarios start.
var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// idsPerDay is more than a day of a demo uses.
const idsPerDay = 1000

var (
	office = core.Address{Name: "Baksh Law Closing", Email: seed.DemoMailbox}

	danaReyes   = core.Contact{ProviderID: "71", Name: "Dana Reyes", Role: "Seller Attorney", Email: "dana.reyes@reyes-law.example"}
	priyaNair   = core.Contact{ProviderID: "72", Name: "Priya Nair", Role: "Buyer Attorney", Email: "priya.nair@nair-law.example"}
	tomasVarga  = core.Contact{ProviderID: "73", Name: "Tomas Varga", Role: "Buyer Attorney", Email: "tomas.varga@varga-law.example"}
	helenBrandt = core.Contact{ProviderID: "74", Name: "Helen Brandt", Role: "Seller Attorney", Email: "helen.brandt@brandt-law.example"}
)

// followUp is one matter of the scenario with its task and its conversation.
type followUp struct {
	matter   string
	client   core.Contact // of the matter; one has no email address in Clio
	attorney core.Contact
	task     string
	asks     string // what the firm wrote
	sent     []int  // the days on which it wrote, counted back from today; the first is the request
	reply    string // came yesterday
	called   bool   // staff noted a call today
	dead     string
	also     []conversation
}

// conversation is another conversation of a matter with its attorney, which no task follows up.
type conversation struct {
	topic, asks string
	sent        int    // days before today
	delegate    string // the user who sent it from the firm's mailbox as a delegate, if any
	reply       string // came a day later
}

var scenario = []followUp{
	{matter: "Harlow purchase", client: core.Contact{Name: "Nina Harlow", Email: "nina@harlow-family.example"}, attorney: danaReyes, task: "Follow up with seller attorney re: signed contract",
		asks: "Would you please send us the signed contract?", sent: []int{4, 1}},
	{matter: "Okafor sale", client: core.Contact{Name: "Chidi Okafor", Email: "chidi@okafor-family.example"}, attorney: priyaNair, task: "Follow up with buyer attorney re: contract rider",
		asks: "Would you please send us the signed contract rider?", sent: []int{3},
		reply: "Good morning, the signed rider is on its way to you. Could you confirm the closing date?"},
	{matter: "Ibarra sale", client: core.Contact{Name: "Rosa Ibarra", Email: "rosa@ibarra-family.example"}, attorney: tomasVarga, task: "Follow up with buyer attorney re: mortgage commitment",
		asks: "Would you please send us the mortgage commitment letter?", sent: []int{6, 3}, called: true,
		// Two more conversations with the same attorney about the same matter, older than the
		// follow-up's own: the matter is on the Conversations screen (PRD FR-17).
		also: []conversation{
			{topic: "survey", asks: "Would you please send us the updated survey?", sent: 9, delegate: "jordan.lee@example.com",
				reply: "Good morning, the surveyor is at the property next week."},
			{topic: "title report", asks: "Would you please confirm that you received the title report?", sent: 12},
		}},
	{matter: "Whitcombe sale", client: core.Contact{Name: "Sam Whitcombe", Email: ""}, attorney: tomasVarga, task: "Follow up with buyer attorney re: deposit receipt", dead: "Yes"},
	{matter: "Delgado purchase", client: core.Contact{Name: "Luis Delgado", Email: "luis@delgado-family.example"}, attorney: helenBrandt, task: "Follow up with seller attorney re: payoff authorization",
		asks: "Would you please send us the payoff authorization?", sent: []int{8, 6, 3, 1}},
	{matter: "Tran purchase", client: core.Contact{Name: "Mai Tran", Email: "mai@tran-family.example"}, attorney: danaReyes, task: "Follow up re: updated survey"},
	{matter: "Lindqvist refinance", client: core.Contact{Name: "Erik Lindqvist", Email: "erik@lindqvist-family.example"}, attorney: priyaNair, task: "Prepare the closing statement"},
}

func (s *Servers) add(today core.Date) {
	// Every day has ids of its own, the same ones after a restart: the database already knows
	// them. The mailbox cannot be told an id, so the ones before today's are used up.
	day := int64(max(today.At(0, 0, time.UTC).Sub(epoch)/(24*time.Hour), 0)) + 1
	first := fmt.Sprintf("%016x", 0x19b0000000000000+day*idsPerDay)
	for s.Mailbox.AddThread() < first {
	}
	id := func(offset int) string { return strconv.FormatInt(day*idsPerDay+int64(offset), 10) }

	for i, f := range scenario {
		number := fmt.Sprintf("%04d-%02d%02d%d", today.Year, today.Month, today.Day, i+1)
		dead := f.dead
		if dead == "" {
			dead = "No"
		}
		matter := s.Clio.AddMatter(core.Matter{ProviderID: id(100 + i), DisplayNumber: number, Description: f.matter,
			CustomFields: []core.CustomField{{Name: "LAW FIRM TELEPHONE", Value: fmt.Sprintf("(555) 010-01%02d", 40+i)}, {Name: "DEAD", Value: dead}}})
		opened := today.AddDays(-30 - i)
		s.Clio.SetMatterDetails(matter, cliofake.MatterDetails{ResponsibleAttorney: "Alex Morgan", PracticeArea: "Real Estate", Opened: &opened})
		s.Clio.AddRelatedContact(matter, f.attorney)
		// The client of the matter, who is a priority contact when Clio has an address for them.
		client := f.client
		client.ProviderID = id(200 + i)
		s.Clio.SetClient(matter, client)

		// Staff write the dates of their reminders in the task.
		description := "Requested by email."
		var messages []gmailfake.Message
		person := address(f.attorney)
		for n, back := range f.sent {
			date := today.AddDays(-back)
			text := f.asks
			if n > 0 {
				text = "We are following up on our earlier email. " + f.asks
				description += " Reminded " + date.At(0, 0, time.UTC).Format("1/2/2006") + "."
			}
			messages = append(messages, gmailfake.Message{From: office, To: []core.Address{person}, Subject: number + " " + f.matter,
				Text: "Dear Counsel,\n\n" + text + "\n\nRegards,\nBaksh Law Closing", Labels: []string{"SENT"}, SentAt: date.At(10, 0, s.loc)})
		}
		if f.reply != "" {
			messages = append(messages, gmailfake.Message{From: person, To: []core.Address{office}, Subject: "Re: " + number + " " + f.matter,
				Text: f.reply + "\n\n" + f.attorney.Name, SentAt: today.AddDays(-1).At(11, 0, s.loc), Headers: verified(f.attorney), Labels: alreadyRead})
		}
		if len(messages) > 0 {
			thread := s.Mailbox.AddThread(messages...)
			if i == 0 {
				s.open, s.subject = thread, number+" "+f.matter
			}
		}
		for _, c := range f.also {
			subject := number + " " + f.matter + ": " + c.topic
			first := gmailfake.Message{From: office, To: []core.Address{person}, Subject: subject,
				Text: "Dear Counsel,\n\n" + c.asks + "\n\nRegards,\nBaksh Law Closing", Labels: []string{"SENT"}, SentAt: today.AddDays(-c.sent).At(10, 0, s.loc)}
			if c.delegate != "" {
				// What Gmail writes when a delegate sends from the mailbox.
				first.Headers = map[string]string{"X-Google-Sender-Delegation": c.delegate + " Trusted Delivery", "Sender": c.delegate}
			}
			also := []gmailfake.Message{first}
			if c.reply != "" {
				also = append(also, gmailfake.Message{From: person, To: []core.Address{office}, Subject: "Re: " + subject,
					Text: c.reply + "\n\n" + f.attorney.Name, SentAt: today.AddDays(-c.sent+1).At(11, 0, s.loc), Headers: verified(f.attorney), Labels: alreadyRead})
			}
			s.Mailbox.AddThread(also...)
		}
		if f.called {
			s.Clio.AddNote(matter, core.Note{ProviderID: id(300 + i), Subject: "Called the buyer's attorney", Date: today})
		}
		due := today.AddDays(-(i % 2))
		task := core.Task{ProviderID: id(200 + i), MatterProviderID: matter, Name: f.task, Description: description, DueDate: &due,
			AssigneeID: "5", AssigneeName: "Jordan Lee"}
		s.Clio.AddTask(task)
		s.tasks = append(s.tasks, task)
	}
}
