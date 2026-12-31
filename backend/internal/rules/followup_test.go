package rules

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"luxora/backend/internal/core"
)

const mailbox = "closings@examplelaw.example.com"

var (
	firmAddresses = []string{" Closings@ExampleLaw.example.com ", "pat@examplelaw.example.com"}
	dana          = Person{Kind: PersonAttorney, Name: "Dana Reyes", ContactID: "1", Emails: []string{"dana@reyes.example.com"}, AttorneyOffice: true}
)

func addr(email string) core.Address { return core.Address{Email: email} }

// mail is a genuine message: sent from the mailbox itself, or received and authenticated.
func mail(id, from, to, when string) core.Message {
	m := core.Message{ID: id, From: addr(from), To: []core.Address{addr(to)}, SentAt: at(when)}
	if from == mailbox {
		m.LabelIDs = []string{"SENT"}
	} else {
		m.SenderAuthenticated = true
	}
	return m
}

// forged is the same message with nothing to prove who sent it.
func forged(m core.Message) core.Message {
	m.LabelIDs, m.SenderAuthenticated = []string{"INBOX"}, false
	return m
}

// uncertain is the same message with text that may not be what a person saw.
func uncertain(m core.Message) core.Message { m.BodyUncertain = true; return m }

func draft(m core.Message) core.Message { m.IsDraft = true; return m }

func thread(m ...core.Message) core.Thread { return core.Thread{ID: "t", Messages: m} }

func TestIsFollowUpTask(t *testing.T) {
	today, tomorrow := date("2026-12-23"), date("2026-12-24")
	for _, c := range []struct {
		name string
		due  *core.Date
		want bool
	}{
		{"FOLLOW UP with client", &today, true},
		{"Second Follow-Up: title report", &today, true},
		{"Follow  up with client", &today, true},
		{"Prepare closing binder", &today, false},
		{"Follow up with client", &tomorrow, false},
		{"Follow up with client", nil, false},
	} {
		if got, err := IsFollowUpTask(testFirm(), core.Task{Name: c.name, DueDate: c.due}, today); got != c.want || err != nil {
			t.Errorf("%q due %v: %v, %v", c.name, c.due, got, err)
		}
	}
	firm := testFirm()
	firm.FollowUpTaskRule = " "
	if _, err := IsFollowUpTask(firm, core.Task{Name: "x", DueDate: &today}, today); err != ErrNoFollowUpRule {
		t.Errorf("no rule: %v", err)
	}
}

func TestMatterExclusion(t *testing.T) {
	field := func(name, value string) []core.CustomField { return []core.CustomField{{Name: name, Value: value}} }
	for _, c := range []struct {
		name   string
		matter core.Matter
		want   Exclusion
	}{
		{"open", core.Matter{ProviderID: "1", Status: "Open"}, NotExcluded},
		{"closed", core.Matter{ProviderID: "1", Status: "closed"}, ExcludedClosed},
		{"dead", core.Matter{ProviderID: "1", CustomFields: field("Dead", " YES ")}, ExcludedDead},
		{"dead checkbox", core.Matter{ProviderID: "1", CustomFields: field("DEAD", "true")}, ExcludedDead},
		{"not dead", core.Matter{ProviderID: "1", CustomFields: field("DEAD", "No")}, NotExcluded},
		{"bank closing", core.Matter{ProviderID: "1", CustomFields: field("BANK CLOSING", "Yes")}, ExcludedBankClosing},
		{"unclear", core.Matter{ProviderID: "1", CustomFields: field("DEAD", "maybe")}, ExcludedUnclear},
		{"no matter", core.Matter{}, ExcludedNoMatter},
	} {
		if got := MatterExclusion(testFirm(), c.matter); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// PRD section 16, question 23: a matter is followed up from the mailbox that handles one of its
// fields, and from the default mailbox otherwise.
func TestMatterMailbox(t *testing.T) {
	fields := func(pairs ...string) core.Matter {
		m := core.Matter{ProviderID: "1"}
		for i := 0; i < len(pairs); i += 2 {
			m.CustomFields = append(m.CustomFields, core.CustomField{Name: pairs[i], Value: pairs[i+1]})
		}
		return m
	}
	closings := Mailbox{ID: "closings", Name: "Closings", Default: true}
	bank := Mailbox{ID: "bank", Name: "Bank Closings", Fields: []string{"Bank Closing"}}
	refi := Mailbox{ID: "refi", Name: "Refinance", Fields: []string{"REFINANCE", "HELOC"}}
	all := []Mailbox{closings, bank, refi}
	for _, c := range []struct {
		name      string
		matter    core.Matter
		mailboxes []Mailbox
		want      string
		claimed   bool
		review    string // part of the reason, when a person must look
		noDefault bool
	}{
		{"no field: the default mailbox", fields(), all, "closings", false, "", false},
		{"its field is yes", fields("BANK CLOSING", "Yes"), all, "bank", true, "", false},
		{"its field is no", fields("BANK CLOSING", "No"), all, "closings", false, "", false},
		{"the second of a mailbox's fields", fields("heloc", " y "), all, "refi", true, "", false},
		{"two fields of one mailbox", fields("REFINANCE", "Yes", "HELOC", "Yes"), all, "refi", true, "", false},
		{"two mailboxes claim it", fields("BANK CLOSING", "Yes", "REFINANCE", "Yes"), all, "", false, "Bank Closings and Refinance", false},
		{"neither yes nor no", fields("BANK CLOSING", "ask Jordan"), all, "", false, "BANK CLOSING field holds neither", false},
		{"the default mailbox may claim too", fields("BANK CLOSING", "Yes"), []Mailbox{{ID: "closings", Default: true, Fields: []string{"BANK CLOSING"}}}, "closings", true, "", false},
		{"claimed, with no default mailbox", fields("BANK CLOSING", "Yes"), []Mailbox{bank}, "bank", true, "", false},
		{"not claimed, with no default mailbox", fields(), []Mailbox{bank}, "", false, "", true},
		{"two default mailboxes", fields(), []Mailbox{closings, {ID: "other", Default: true}}, "", false, "", true},
		{"no mailbox at all", fields(), nil, "", false, "", true},
	} {
		id, claimed, err := MatterMailbox(c.matter, c.mailboxes)
		var review *ReviewError
		switch {
		case c.noDefault:
			if !errors.Is(err, ErrNoDefaultMailbox) {
				t.Errorf("%s: %v, want no default mailbox", c.name, err)
			}
		case c.review != "":
			if !errors.As(err, &review) || !strings.Contains(strings.ToUpper(review.Reason), strings.ToUpper(c.review)) {
				t.Errorf("%s: %v, want a person to look: %s", c.name, err, c.review)
			}
		case err != nil || id != c.want || claimed != c.claimed:
			t.Errorf("%s: %q claimed %t (%v), want %q claimed %t", c.name, id, claimed, err, c.want, c.claimed)
		}
	}
}

// A bank closing is left out until a mailbox handles it. Everything else that leaves a matter out
// still does.
func TestFollowUpMailbox(t *testing.T) {
	fields := func(pairs ...string) core.Matter {
		m := core.Matter{ProviderID: "1"}
		for i := 0; i < len(pairs); i += 2 {
			m.CustomFields = append(m.CustomFields, core.CustomField{Name: pairs[i], Value: pairs[i+1]})
		}
		return m
	}
	closings := Mailbox{ID: "closings", Name: "Closings", Default: true}
	bank := Mailbox{ID: "bank", Name: "Bank Closings", Fields: []string{"BANK CLOSING"}}
	refi := Mailbox{ID: "refi", Name: "Refinance", Fields: []string{"REFINANCE"}}
	closed := fields("BANK CLOSING", "Yes")
	closed.Status = "Closed"
	for _, c := range []struct {
		name      string
		matter    core.Matter
		mailboxes []Mailbox
		mailbox   string
		why       Exclusion
		review    bool
	}{
		{"an ordinary matter", fields("DEAD", "No"), []Mailbox{closings, bank}, "closings", NotExcluded, false},
		{"a bank closing nobody handles", fields("BANK CLOSING", "Yes"), []Mailbox{closings}, "closings", ExcludedBankClosing, false},
		{"a bank closing with its mailbox", fields("BANK CLOSING", "Yes"), []Mailbox{closings, bank}, "bank", NotExcluded, false},
		{"handled, but dead", fields("BANK CLOSING", "Yes", "DEAD", "Yes"), []Mailbox{closings, bank}, "bank", ExcludedDead, false},
		{"handled, but closed", closed, []Mailbox{closings, bank}, "bank", ExcludedClosed, false},
		{"handled, and DEAD is unclear", fields("BANK CLOSING", "Yes", "DEAD", "ask Sam"), []Mailbox{closings, bank}, "bank", ExcludedUnclear, false},
		{"a bank closing two mailboxes claim", fields("BANK CLOSING", "Yes", "REFINANCE", "Yes"), []Mailbox{closings, bank, refi}, "", NotExcluded, true},
		{"a dead matter two mailboxes claim", fields("DEAD", "Yes", "BANK CLOSING", "Yes", "REFINANCE", "Yes"), []Mailbox{closings, bank, refi}, "", ExcludedDead, false},
	} {
		id, why, err := FollowUpMailbox(testFirm(), c.matter, c.mailboxes)
		var review *ReviewError
		if id != c.mailbox || why != c.why || errors.As(err, &review) != c.review || (err != nil) != c.review {
			t.Errorf("%s: mailbox %q, %q, %v; want %q, %q, a person %t", c.name, id, why, err, c.mailbox, c.why, c.review)
		}
	}
}

func TestIdentifyPerson(t *testing.T) {
	matter := core.Matter{ProviderID: "m", CustomFields: []core.CustomField{
		{Name: "LAW FIRM NAME", Value: "Reyes & Partners LLP"},
		{Name: "Law Firm Email", Value: "Office@reyes.example.com"},
		{Name: "LAW FIRM TELEPHONE", Value: "212-555-0100"},
		{Name: "TITLE COMPANY", Value: "Northgate Title, orders@northgate.example.com (212) 555-0111"},
		{Name: "LENDER ATTORNEY", Value: "Ito Law"},
	}}
	contacts := []core.Contact{
		{ProviderID: "1", Name: "Dana Reyes, Esq.", Role: " seller  attorney", Email: "dana@reyes.example.com", Phone: "212-555-0199"},
		{ProviderID: "2", Name: "Marcus Harlow", IsClient: true, Email: "marcus@example.com"},
		{ProviderID: "2", Name: "Marcus Harlow", Role: "Buyer"},
		{ProviderID: "3", Name: "Calder Bank", Role: "Lender", Email: "loans@calder.example.com"},
		{ProviderID: "4", Name: "Site Lines Inc", Role: "Surveyor"},
	}
	for _, c := range []struct{ task, want, salutation string }{
		{"Follow up with Seller Attorney re: signed contract", "Dana Reyes, Esq.", "Dear Counsel,"},
		{"FOLLOW UP W/ SELLER'S ATTY", "Dana Reyes, Esq.", "Dear Counsel,"},
		{"Follow up with opposing counsel for signed documents", "Dana Reyes, Esq.", "Dear Counsel,"},
		{"Follow up with attorney for the seller", "Dana Reyes, Esq.", "Dear Counsel,"},
		{"Follow up with Dana Reyes (seller attorney)", "Dana Reyes, Esq.", "Dear Counsel,"},
		{"Follow up with Reyes & Partners LLP", "Dana Reyes, Esq.", "Dear Counsel,"},
		{"Seller attorney follow up - rider", "Dana Reyes, Esq.", "Dear Counsel,"},
		{"Follow up with client re: lender letter", "Marcus Harlow", "Dear Marcus Harlow,"},
		{"Follow up with buyer", "Marcus Harlow", "Dear Marcus Harlow,"},
		{"Follow up on client documents with lender", "Calder Bank", "Dear Calder Bank,"},
		{"Follow-up - Title Company - title report", "Northgate Title", "Dear Northgate Title,"},
		{"Follow up with Northgate Title", "Northgate Title", "Dear Northgate Title,"},
		{"Follow up with lender's attorney", "Ito Law", "Dear Counsel,"},
		{"Follow up to surveyor", "Site Lines Inc", "Dear Site Lines Inc,"},

		{"Follow up with buyer attorney", "", ""},             // no such contact
		{"Follow up with landlord attorney", "", ""},          // not the seller's attorney
		{"Follow up with client and lender", "", ""},          // two people
		{"Follow up with client/title company", "", ""},       // two people
		{"Follow up with Jordan Pike re client docs", "", ""}, // not on the matter
		{"Follow up re: lender letter", "", ""},               // a subject, not a person
		{"Follow up with attorney for client", "", ""},        // whose attorney?
		{"Follow up", "", ""},
		{"", "", ""},
	} {
		p, err := IdentifyPerson(testFirm(), c.task, matter, contacts)
		if c.want == "" {
			if !isReview(err) {
				t.Errorf("%q: got %q, %v, want review", c.task, p.Name, err)
			}
			continue
		}
		if err != nil || p.Name != c.want || p.Salutation() != c.salutation {
			t.Errorf("%q: %q %q %v", c.task, p.Name, p.Salutation(), err)
		}
	}

	p, _ := IdentifyPerson(testFirm(), "Follow up with seller attorney", matter, contacts)
	if p.Kind != PersonAttorney || p.Organization != "Reyes & Partners LLP" || p.Phone != "212-555-0100" ||
		!slices.Equal(p.Emails, []string{"office@reyes.example.com", "dana@reyes.example.com"}) {
		t.Errorf("attorney details: %+v", p)
	}
	p, _ = IdentifyPerson(testFirm(), "Follow up with title company", matter, contacts)
	if p.Kind != PersonThirdParty || p.Phone != "(212) 555-0111" || !slices.Equal(p.Emails, []string{"orders@northgate.example.com"}) {
		t.Errorf("title company details: %+v", p)
	}

	// With two attorneys, the role decides, and the LAW FIRM fields could belong to either.
	both := append(slices.Clone(contacts), core.Contact{ProviderID: "5", Name: "Tomas Varga", Role: "Buyer Attorney"})
	if p, err := IdentifyPerson(testFirm(), "Follow up with buyer attorney", matter, both); err != nil || p.Name != "Tomas Varga" || len(p.Emails) != 0 || p.Organization != "" {
		t.Errorf("second attorney: %+v, %v", p, err)
	}
	if _, err := IdentifyPerson(testFirm(), "Follow up with attorney", matter, both); !isReview(err) {
		t.Error("a bare attorney with two on the matter must go to review")
	}

	// A company client is reached through its contact person, also when named by the company name.
	company := []core.Contact{
		{ProviderID: "8", Name: "Harlow Homes LLC", IsClient: true},
		{ProviderID: "9", Name: "Ana Silva", Role: "Contact Person", Email: "ana@harlow.example.com"},
	}
	for _, name := range []string{"Follow up with client", "Follow up with Harlow Homes LLC", "Follow up with Ana Silva"} {
		if p, err := IdentifyPerson(testFirm(), name, matter, company); err != nil || p.Name != "Ana Silva" || p.Kind != PersonClient {
			t.Errorf("%q: %+v, %v", name, p, err)
		}
	}
}

func TestGroupFollowUps(t *testing.T) {
	other := Person{Name: "Northgate Title"}
	task := func(id, matter string) core.Task { return core.Task{ProviderID: id, MatterProviderID: matter} }
	groups := GroupFollowUps([]FollowUp{
		{task("1", "a"), dana}, {task("2", "a"), other}, {task("3", "a"), dana}, {task("4", "b"), dana},
	})
	var got []string
	for _, g := range groups {
		s := g.MatterID
		for _, t := range g.Tasks {
			s += t.ProviderID
		}
		got = append(got, s)
	}
	if strings.Join(got, " ") != "a13 a2 b4" {
		t.Errorf("groups = %v", got)
	}
}

func TestTaskReason(t *testing.T) {
	for name, want := range map[string]string{
		"Follow up with seller attorney re: signed contract": "signed contract",
		"Follow up with client for bank\n statements":        "bank statements",
		"Follow up on payoff letter":                         "payoff letter",
		"Follow up with client - rider":                      "rider",
		"Follow up with client":                              "Follow up with client",
	} {
		if got := TaskReason(core.Task{Name: name}); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

func TestChooseThread(t *testing.T) {
	asked := thread(mail("1", mailbox, "dana@reyes.example.com", "2026-12-18 10:00"))
	other := asked
	other.ID = "u"
	incoming := thread(mail("1", "dana@reyes.example.com", mailbox, "2026-12-18 10:00"))
	unsent := thread(draft(asked.Messages[0]))
	for _, c := range []struct {
		name    string
		threads []core.Thread
		ok      bool
	}{
		{"one", []core.Thread{asked}, true},
		{"the same one twice", []core.Thread{asked, asked}, true},
		{"none", nil, false},
		{"two", []core.Thread{asked, other}, false},
		{"the firm never wrote", []core.Thread{incoming}, false},
		{"only a draft", []core.Thread{unsent}, false},
	} {
		if got, err := ChooseThread(c.threads, firmAddresses); (err == nil) != c.ok || c.ok && got.ID != "t" || !c.ok && !isReview(err) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestFindResponse(t *testing.T) {
	asked := mail("asked", mailbox, "dana@reyes.example.com", "2026-12-18 10:00")
	public := Person{Name: "Marcus Harlow", Emails: []string{"marcus@gmail.com"}}
	for _, c := range []struct {
		name           string
		person         Person
		later          []core.Message
		person_, other string
		last           string
	}{
		{"nothing", dana, nil, "", "", "asked"},
		{"the person", dana, []core.Message{mail("r", "DANA@reyes.example.com", mailbox, "2026-12-19 10:00")}, "r", "", "asked"},
		{"the office", dana, []core.Message{mail("r", "para@reyes.example.com", mailbox, "2026-12-19 10:00")}, "r", "", "asked"},
		{"somebody else", dana, []core.Message{mail("r", "x@other.example.com", mailbox, "2026-12-19 10:00")}, "", "r", "asked"},
		{"an unknown sender at the firm's domain is outside", dana, []core.Message{mail("r", "new@examplelaw.example.com", mailbox, "2026-12-19 10:00")}, "", "r", "asked"},
		{"a public domain is not an office", public, []core.Message{mail("r", "stranger@gmail.com", mailbox, "2026-12-19 10:00")}, "", "r", "asked"},
		{"no known address", Person{Name: "X"}, []core.Message{mail("r", "x@other.example.com", mailbox, "2026-12-19 10:00")}, "r", "", "asked"},
		{"reply before the last message", dana, []core.Message{
			mail("r", "dana@reyes.example.com", mailbox, "2026-12-19 10:00"),
			mail("again", mailbox, "dana@reyes.example.com", "2026-12-21 10:00")}, "", "", "again"},
		{"messages out of order", dana, []core.Message{
			mail("r", "dana@reyes.example.com", mailbox, "2026-12-22 10:00"),
			mail("again", mailbox, "dana@reyes.example.com", "2026-12-21 10:00")}, "r", "", "again"},
		{"a draft is not the last message", dana, []core.Message{
			mail("r", "dana@reyes.example.com", mailbox, "2026-12-19 10:00"),
			draft(mail("d", mailbox, "dana@reyes.example.com", "2026-12-21 10:00"))}, "r", "", "asked"},
		{"a note to a colleague is not the last message", dana, []core.Message{
			mail("r", "dana@reyes.example.com", mailbox, "2026-12-19 10:00"),
			mail("fwd", mailbox, "pat@examplelaw.example.com", "2026-12-21 10:00")}, "r", "", "asked"},
	} {
		ids := func(m []core.Message) string {
			var out []string
			for _, x := range m {
				out = append(out, x.ID)
			}
			return strings.Join(out, " ")
		}
		r, err := FindResponse(thread(append([]core.Message{asked}, c.later...)...), c.person, firmAddresses)
		if err != nil || ids(r.FromPerson) != c.person_ || ids(r.FromOthers) != c.other || r.LastSent.ID != c.last {
			t.Errorf("%s: person %q, others %q, last %q, %v", c.name, ids(r.FromPerson), ids(r.FromOthers), r.LastSent.ID, err)
		}
	}
	if _, err := FindResponse(thread(draft(asked)), dana, firmAddresses); !isReview(err) {
		t.Errorf("only a draft: %v", err)
	}
}

func TestCheckEngagement(t *testing.T) {
	today := date("2026-12-23")
	quiet := func() EngagementInput {
		th := thread(mail("1", mailbox, "dana@reyes.example.com", "2026-12-22 23:30")) // already the 23rd in UTC
		return EngagementInput{
			Today: today, Location: newYork, FirmAddresses: firmAddresses, Thread: &th, NotesRead: true,
			Notes: []core.Note{{Date: date("2026-12-22")}}, Tasks: []core.Task{{Description: "asked 12/18, 12/22"}},
			Matter: &core.Matter{ProviderID: "m"},
		}
	}
	for _, c := range []struct {
		name     string
		change   func(*EngagementInput)
		want     EngagementStatus
		evidence string
	}{
		{"nothing today", func(*EngagementInput) {}, EngagementNone, ""},
		{"sent today", func(in *EngagementInput) {
			*in.Thread = thread(mail("2", mailbox, "dana@reyes.example.com", "2026-12-23 08:41"))
		}, EngagementFound, "8:41 AM"},
		{"a colleague wrote today", func(in *EngagementInput) {
			*in.Thread = thread(mail("2", "pat@examplelaw.example.com", "dana@reyes.example.com", "2026-12-23 08:41"))
		}, EngagementFound, "8:41 AM"},
		{"an unknown sender at the firm's domain wrote today", func(in *EngagementInput) {
			*in.Thread = thread(mail("2", "new@examplelaw.example.com", "dana@reyes.example.com", "2026-12-23 08:41"))
		}, EngagementNone, ""},
		{"a draft today", func(in *EngagementInput) {
			*in.Thread = thread(draft(mail("2", mailbox, "dana@reyes.example.com", "2026-12-23 08:41")))
		}, EngagementNone, ""},
		{"the person wrote today", func(in *EngagementInput) {
			*in.Thread = thread(mail("2", "dana@reyes.example.com", mailbox, "2026-12-23 08:41"))
		}, EngagementNone, ""},
		{"note today", func(in *EngagementInput) { in.Notes = []core.Note{{Date: today}} }, EngagementFound, "note"},
		{"date in a second task", func(in *EngagementInput) {
			in.Tasks = append(in.Tasks, core.Task{Description: "LVM Dec 23"})
		}, EngagementFound, "task description"},
		{"date in special instructions", func(in *EngagementInput) {
			in.Matter.CustomFields = []core.CustomField{{Name: "Special Instructions", Value: "12/23/26 spoke to Dana"}}
		}, EngagementFound, "special instructions"},
		{"notes not read", func(in *EngagementInput) { in.NotesRead = false }, EngagementUnknown, "could not"},
		{"thread not read", func(in *EngagementInput) { in.Thread = nil }, EngagementUnknown, "could not"},
		{"matter not read", func(in *EngagementInput) { in.Matter = nil }, EngagementUnknown, "could not"},
		{"a forged firm message", func(in *EngagementInput) {
			*in.Thread = thread(forged(mail("2", mailbox, "dana@reyes.example.com", "2026-12-23 08:41")))
		}, EngagementUnknown, "could not be verified"},
		{"firm addresses unknown", func(in *EngagementInput) { in.FirmAddresses = nil }, EngagementUnknown, "could not"},
		{"one sign is enough", func(in *EngagementInput) {
			in.Thread, in.Notes = nil, []core.Note{{Date: today}}
		}, EngagementFound, "note"},
	} {
		in := quiet()
		c.change(&in)
		if got := CheckEngagement(testFirm(), in); got.Status != c.want || !strings.Contains(got.Evidence, c.evidence) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func TestCountReminderDays(t *testing.T) {
	out := func(when string) core.Message { return mail("out", mailbox, "dana@reyes.example.com", when) }
	reply := mail("reply", "dana@reyes.example.com", mailbox, "2026-12-19 12:00")
	for _, c := range []struct {
		name     string
		messages []core.Message
		ignore   []string
		want     string
	}{
		{"only the request", []core.Message{out("2026-12-17 10:00")}, nil, ""},
		{"same day as the request", []core.Message{out("2026-12-17 10:00"), out("2026-12-17 16:00")}, nil, ""},
		{"twice in one day is one day", []core.Message{out("2026-12-17 10:00"), out("2026-12-18 10:00"), out("2026-12-18 16:00")}, nil, "2026-12-18"},
		{"late evening belongs to that day", []core.Message{out("2026-12-17 10:00"), out("2026-12-18 23:30")}, nil, "2026-12-18"},
		{"drafts never count", []core.Message{out("2026-12-17 10:00"), draft(out("2026-12-18 10:00")), out("2026-12-21 10:00")}, nil, "2026-12-21"},
		{"internal mail does not count", []core.Message{out("2026-12-17 10:00"), mail("i", mailbox, "pat@examplelaw.example.com", "2026-12-18 10:00")}, nil, ""},
		{"a reply restarts the count", []core.Message{out("2026-12-17 10:00"), out("2026-12-18 10:00"), reply, out("2026-12-21 10:00")}, nil, "2026-12-21"},
		{"an out-of-office answer does not", []core.Message{out("2026-12-17 10:00"), out("2026-12-18 10:00"), reply, out("2026-12-21 10:00")}, []string{"reply"}, "2026-12-18 2026-12-21"},
		{"the days clocks change", []core.Message{out("2026-03-07 23:59"), out("2026-03-08 00:01"), out("2026-03-08 23:59")}, nil, "2026-03-08"},
	} {
		h, err := CountReminderDays(thread(c.messages...), dana, firmAddresses, newYork, c.ignore)
		var got []string
		for _, d := range h.Days {
			got = append(got, d.String())
		}
		if err != nil || strings.Join(got, " ") != c.want {
			t.Errorf("%s: %v, %v", c.name, got, err)
		}
	}
	if _, err := CountReminderDays(thread(reply), dana, firmAddresses, newYork, nil); !isReview(err) {
		t.Errorf("no request: %v", err)
	}
	if _, err := CountReminderDays(thread(core.Message{From: addr(mailbox), LabelIDs: []string{"SENT"}}), dana, firmAddresses, newYork, nil); !isReview(err) {
		t.Errorf("no date: %v", err)
	}
}

func TestCompareLoggedDates(t *testing.T) {
	today := date("2026-12-23")
	h := ReminderHistory{OriginalRequest: date("2026-12-17"), Days: []core.Date{date("2026-12-18"), date("2026-12-21")}}
	d := CompareLoggedDates(h, DatesIn("12/17 asked; 12/18, 12/22 f/u; closing 12/30", today), today)
	if !d.Any() || !slices.Equal(d.OnlyLogged, []core.Date{date("2026-12-22")}) || !slices.Equal(d.OnlyCounted, []core.Date{date("2026-12-21")}) {
		t.Errorf("difference = %+v", d)
	}
	if CompareLoggedDates(h, h.Days, today).Any() {
		t.Error("equal dates were reported as different")
	}
}

func TestDecide(t *testing.T) {
	none := Engagement{Status: EngagementNone}
	engaged := Engagement{EngagementFound, "A matter note is dated today."}
	for _, c := range []struct {
		response   ResponseStatus
		engagement Engagement
		days       int
		want       Action
		day        int
	}{
		{ResponseNone, none, 0, ActionRemind, 1},
		{ResponseNone, none, 1, ActionRemind, 2},
		{ResponseNone, none, 2, ActionRemind, 3},
		{ResponseNone, none, 3, ActionCallTask, 0},
		{ResponseNone, none, 7, ActionCallTask, 0},
		{ResponseNone, none, -1, ActionReview, 0},
		{ResponseReceived, none, 0, ActionResponded, 0},
		{ResponseReceived, Engagement{}, 3, ActionResponded, 0},
		{ResponseNone, engaged, 0, ActionStaffEngaged, 0},
		{ResponseNone, engaged, 3, ActionStaffEngaged, 0},
		{ResponseNone, Engagement{}, 0, ActionReview, 0},
		{ResponseNone, Engagement{}, 3, ActionReview, 0},
		{ResponseUnknown, none, 0, ActionReview, 0},
	} {
		if got := Decide(Response{}, c.response, c.engagement, c.days, DefaultReminderDays, false); got.Action != c.want || got.ReminderDay != c.day || got.Reason == "" {
			t.Errorf("Decide(%q, %q, %d) = %+v", c.response, c.engagement.Status, c.days, got)
		}
	}
}

// On a task's custom day a reminder is written where a call would be due, and nothing else changes:
// whatever stops a reminder on another day stops it on this one.
func TestDecideOnTheCustomDay(t *testing.T) {
	waiting := Response{Unverified: []core.Message{{ID: "x"}}}
	none, engaged := Engagement{Status: EngagementNone}, Engagement{EngagementFound, "A matter note is dated today."}
	for _, c := range []struct {
		name            string
		found           Response
		judged          ResponseStatus
		engagement      Engagement
		days, callAfter int
		want            Action
		day             int
	}{
		{"no reminder yet", Response{}, ResponseNone, none, 0, 3, ActionRemind, 1},
		{"below the firm's number", Response{}, ResponseNone, none, 2, 3, ActionRemind, 3},
		{"at the firm's number", Response{}, ResponseNone, none, 3, 3, ActionRemind, 4},
		{"above it", Response{}, ResponseNone, none, 7, 3, ActionRemind, 8},
		{"a firm that calls after one", Response{}, ResponseNone, none, 1, 1, ActionRemind, 2},
		{"a firm that was not read", Response{}, ResponseNone, none, 3, 0, ActionRemind, 4},
		{"the person has replied", Response{}, ResponseReceived, none, 3, 3, ActionResponded, 0},
		{"a message that cannot be relied on", waiting, ResponseNone, none, 3, 3, ActionUnverifiedReply, 0},
		{"staff wrote today", Response{}, ResponseNone, engaged, 0, 3, ActionStaffEngaged, 0},
		{"the reply is not judged", Response{}, ResponseUnknown, none, 3, 3, ActionReview, 0},
		{"engagement not checked", Response{}, ResponseNone, Engagement{}, 3, 3, ActionReview, 0},
		{"days not counted", Response{}, ResponseNone, none, -1, 3, ActionReview, 0},
	} {
		if d := Decide(c.found, c.judged, c.engagement, c.days, c.callAfter, true); d.Action != c.want || d.ReminderDay != c.day || d.Reason == "" {
			t.Errorf("%s: %+v, want %s on day %d", c.name, d, c.want, c.day)
		}
	}
}

// One reminder a day, day after day, ends in a call task and never in a fourth reminder.
func TestThreeRemindersThenACall(t *testing.T) {
	messages := []core.Message{mail("ask", mailbox, "dana@reyes.example.com", "2026-12-14 10:00")}
	var got []string
	for _, day := range []string{"2026-12-15", "2026-12-16", "2026-12-17", "2026-12-18", "2026-12-21"} {
		h, err := CountReminderDays(thread(messages...), dana, firmAddresses, newYork, nil)
		if err != nil {
			t.Fatal(err)
		}
		d := Decide(Response{}, ResponseNone, Engagement{Status: EngagementNone}, len(h.Days), DefaultReminderDays, false)
		got = append(got, string(d.Action))
		if d.Action == ActionRemind {
			messages = append(messages, mail("r", mailbox, "dana@reyes.example.com", day+" 09:30"))
		}
	}
	if strings.Join(got, " ") != "remind remind remind call_task call_task" {
		t.Errorf("actions = %v", got)
	}
}

func TestNewCallTask(t *testing.T) {
	hours, err := NewBusinessHours(testFirm())
	if err != nil {
		t.Fatal(err)
	}
	person := dana
	person.Phone = "212-555-0100"
	group := FollowUpGroup{MatterID: "m", Person: person, Tasks: []core.Task{
		{Name: "Follow up with seller attorney re: signed contract", AssigneeID: "7", AssigneeName: "Pat Lee"},
		{Name: "Follow up with seller attorney re: rider", AssigneeID: "8"},
	}}
	history := ReminderHistory{Days: []core.Date{date("2026-12-16"), date("2026-12-17"), date("2026-12-18")}}
	got, err := NewCallTask(group, history, hours, date("2026-12-18")) // a Friday
	want := CallTask{
		MatterID: "m", Name: "Call Dana Reyes - signed contract; rider",
		Description: "No reply after 3 reminder days.\nReminders sent: Dec 16, 2026; Dec 17, 2026; Dec 18, 2026\nTelephone: 212-555-0100",
		Priority:    "High", DueDate: date("2026-12-21"), AssigneeID: "7", AssigneeName: "Pat Lee",
	}
	if err != nil || got != want {
		t.Errorf("call task = %+v, %v", got, err)
	}
	group.Person.Phone = ""
	if got, _ = NewCallTask(group, history, hours, date("2026-12-18")); !strings.HasSuffix(got.Description, "Telephone: not on file") {
		t.Errorf("without a number: %q", got.Description)
	}
	if _, err := NewCallTask(FollowUpGroup{Person: dana}, history, hours, date("2026-12-18")); err == nil {
		t.Error("a group without tasks was accepted")
	}
	if _, err := NewCallTask(group, history, BusinessHours{}, date("2026-12-18")); err == nil {
		t.Error("missing business hours were accepted")
	}
}

// A message that only claims to be from the firm must not choose the recipients, add a reminder
// day or be skipped in silence. The same message with proof is an ordinary firm message.
func TestForgedFirmMessage(t *testing.T) {
	asked := mail("asked", mailbox, "dana@reyes.example.com", "2026-12-17 10:00")
	later := mail("later", mailbox, "attacker@other.example.com", "2026-12-18 10:00")
	authenticated := forged(later)
	authenticated.SenderAuthenticated = true
	alias := later // sent by the mailbox under another address: the label is proof enough
	alias.From = addr("alias@elsewhere.example.com")
	colleague := mail("later", "pat@examplelaw.example.com", "dana@reyes.example.com", "2026-12-18 10:00")
	for _, c := range []struct {
		name    string
		message core.Message
		genuine bool
	}{
		{"SENT label", later, true},
		{"authenticated mailbox address", authenticated, true},
		{"SENT label on an alias", alias, true},
		{"SENT label, uncertain text", uncertain(later), true},
		{"authenticated mailbox address, uncertain text", uncertain(authenticated), true},
		{"authenticated colleague", colleague, true},
		{"forged mailbox address", forged(later), false},
		{"forged colleague", forged(colleague), false},
		{"unknown address at the firm's domain, unverified",
			forged(mail("later", "new@examplelaw.example.com", "dana@reyes.example.com", "2026-12-18 10:00")), false},
	} {
		th := thread(asked, c.message)
		_, chooseErr := ChooseThread([]core.Thread{th}, firmAddresses)
		r, findErr := FindResponse(th, dana, firmAddresses)
		h, countErr := CountReminderDays(th, dana, firmAddresses, newYork, nil)
		if c.genuine {
			if chooseErr != nil || findErr != nil || countErr != nil || r.LastSent.ID != "later" || len(h.Days) != 1 {
				t.Errorf("%s: %v, %v, %v, last %q, days %v", c.name, chooseErr, findErr, countErr, r.LastSent.ID, h.Days)
			}
			continue
		}
		if !isReview(chooseErr) || !isReview(findErr) || !isReview(countErr) || r.LastSent.ID != "" || len(h.Days) != 0 {
			t.Errorf("%s: %v, %v, %v, last %q, days %v", c.name, chooseErr, findErr, countErr, r.LastSent.ID, h.Days)
		}
	}
}

func TestRoundStarted(t *testing.T) {
	out := func(when string) core.Message { return mail("out", mailbox, "dana@reyes.example.com", when) }
	reply := mail("reply", "dana@reyes.example.com", mailbox, "2026-12-19 12:00")
	for _, c := range []struct {
		name     string
		messages []core.Message
		ignore   []string
		want     string
	}{
		{"first round", []core.Message{out("2026-12-17 10:00"), out("2026-12-18 10:00")}, nil, "2026-12-17"},
		{"later round", []core.Message{out("2026-12-17 10:00"), reply, out("2026-12-21 10:00"), out("2026-12-22 10:00")}, nil, "2026-12-21"},
		{"an off-topic answer starts no round", []core.Message{out("2026-12-17 10:00"), reply, out("2026-12-21 10:00")}, []string{"reply"}, "2026-12-17"},
		{"nothing sent since the reply", []core.Message{out("2026-12-17 10:00"), reply}, nil, "0000-00-00"},
	} {
		h, err := CountReminderDays(thread(c.messages...), dana, firmAddresses, newYork, c.ignore)
		if err != nil || h.RoundStarted.String() != c.want || h.OriginalRequest != date("2026-12-17") {
			t.Errorf("%s: %+v, %v", c.name, h, err)
		}
	}
}

// A forged reply restarts nothing and holds the follow-up until the firm writes again. The same
// reply with proof is an ordinary reply.
func TestUnverifiedReply(t *testing.T) {
	out := func(id, when string) core.Message { return mail(id, mailbox, "dana@reyes.example.com", when) }
	history := []core.Message{
		out("ask", "2026-12-14 10:00"), out("r1", "2026-12-15 10:00"), out("r2", "2026-12-16 10:00"), out("r3", "2026-12-17 10:00"),
	}
	reply := mail("reply", "dana@reyes.example.com", mailbox, "2026-12-18 10:00")
	office := mail("reply", "para@reyes.example.com", mailbox, "2026-12-18 10:00")
	next := out("next", "2026-12-21 10:00")
	none := Engagement{Status: EngagementNone}

	for _, c := range []struct {
		name       string
		messages   []core.Message
		unverified int
		days       int
		round      string // "" when no round is running
		want       Action
	}{
		{"forged", []core.Message{forged(reply)}, 1, 3, "2026-12-14", ActionUnverifiedReply},
		{"forged from the office", []core.Message{forged(office)}, 1, 3, "2026-12-14", ActionUnverifiedReply},
		{"unverified third party", []core.Message{forged(mail("x", "x@other.example.com", mailbox, "2026-12-18 10:00"))}, 1, 3, "2026-12-14", ActionUnverifiedReply},
		{"authenticated, uncertain text", []core.Message{uncertain(reply)}, 1, 3, "2026-12-14", ActionUnverifiedReply},
		{"authenticated third party, uncertain text", []core.Message{uncertain(mail("x", "x@other.example.com", mailbox, "2026-12-18 10:00"))}, 1, 3, "2026-12-14", ActionUnverifiedReply},
		{"uncertain text, then the firm writes", []core.Message{uncertain(reply), next}, 0, 4, "2026-12-14", ActionCallTask},
		{"forged, then the firm writes", []core.Message{forged(reply), next}, 0, 4, "2026-12-14", ActionCallTask},
		{"authenticated", []core.Message{reply}, 0, 0, "", ActionResponded},
		{"authenticated, then the firm writes", []core.Message{reply, next}, 0, 1, "2026-12-21", ActionRemind},
	} {
		th := thread(append(slices.Clone(history), c.messages...)...)
		found, err := FindResponse(th, dana, firmAddresses)
		if err != nil {
			t.Fatal(err)
		}
		h, err := CountReminderDays(th, dana, firmAddresses, newYork, nil)
		if err != nil {
			t.Fatal(err)
		}
		round := ""
		if !h.RoundStarted.IsZero() {
			round = h.RoundStarted.String()
		}
		judged := ResponseNone
		if len(found.FromPerson) > 0 {
			judged = ResponseReceived
		}
		d := Decide(found, judged, none, len(h.Days), DefaultReminderDays, false)
		if len(found.Unverified) != c.unverified || len(found.FromOthers) != 0 || len(h.Days) != c.days || round != c.round || d.Action != c.want {
			t.Errorf("%s: %d unverified, days %v, round %q, %s", c.name, len(found.Unverified), h.Days, round, d.Action)
		}
	}

	waiting := Response{Unverified: []core.Message{forged(reply)}}
	for _, days := range []int{0, 2, 3, 9} {
		for _, judged := range []ResponseStatus{ResponseUnknown, ResponseNone} {
			for _, status := range []EngagementStatus{EngagementUnknown, EngagementNone, EngagementFound} {
				if d := Decide(waiting, judged, Engagement{Status: status}, days, DefaultReminderDays, false); d.Action != ActionUnverifiedReply {
					t.Errorf("%d days, judged %q, engagement %q: %s", days, judged, status, d.Action)
				}
			}
		}
	}
}

func TestNoFirmAddresses(t *testing.T) {
	th := thread(mail("ask", mailbox, "dana@reyes.example.com", "2026-12-14 10:00"))
	for _, none := range [][]string{nil, {" "}} {
		_, chooseErr := ChooseThread([]core.Thread{th}, none)
		_, findErr := FindResponse(th, dana, none)
		_, countErr := CountReminderDays(th, dana, none, newYork, nil)
		for _, err := range []error{chooseErr, findErr, countErr} {
			if !isReview(err) || !strings.Contains(err.Error(), "not set up") {
				t.Errorf("firm addresses %q: %v", none, err)
			}
		}
	}
}

// At a public mail provider the domain says nothing, so an unverified stranger there is not a
// claim to be the firm.
func TestFirmAtPublicProvider(t *testing.T) {
	th := thread(mail("ask", mailbox, "dana@reyes.example.com", "2026-12-14 10:00"),
		forged(mail("x", "stranger@gmail.com", mailbox, "2026-12-15 10:00")))
	r, err := FindResponse(th, dana, []string{"examplelaw@gmail.com"})
	if err != nil || len(r.Unverified) != 1 {
		t.Errorf("%+v, %v", r, err)
	}
}

// A firm chooses after how many reminder days a call replaces the next reminder (Settings).
func TestTheFirmChoosesWhenToCall(t *testing.T) {
	none := Engagement{Status: EngagementNone}
	for _, c := range []struct {
		days, callAfter int
		want            Action
		day             int
	}{
		{0, 1, ActionRemind, 1}, {1, 1, ActionCallTask, 0},
		{1, 2, ActionRemind, 2}, {2, 2, ActionCallTask, 0},
		{2, 3, ActionRemind, 3}, {3, 3, ActionCallTask, 0},
		{4, 5, ActionRemind, 5}, {5, 5, ActionCallTask, 0}, {7, 5, ActionCallTask, 0},
		{9, MostReminderDays, ActionRemind, 10}, {10, MostReminderDays, ActionCallTask, 0},
		// A number that is none counts as three: nobody is called before any reminder.
		{0, 0, ActionRemind, 1}, {2, 0, ActionRemind, 3}, {3, 0, ActionCallTask, 0}, {0, -4, ActionRemind, 1},
	} {
		if d := Decide(Response{}, ResponseNone, none, c.days, c.callAfter, false); d.Action != c.want || d.ReminderDay != c.day {
			t.Errorf("%d reminder days, call after %d: %+v, want %s on day %d", c.days, c.callAfter, d, c.want, c.day)
		}
	}
	// A firm that calls after one reminder day reads "1 reminder day", not "1 reminder days".
	if d := Decide(Response{}, ResponseNone, none, 1, 1, false); d.Reason != "No reply after 1 reminder day." {
		t.Errorf("after one: %q", d.Reason)
	}
	if d := Decide(Response{}, ResponseNone, none, 3, 3, false); d.Reason != "No reply after 3 reminder days." {
		t.Errorf("after three: %q", d.Reason)
	}
}
