package rules

import (
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
)

// PRD FR-10 and FR-13: hours and timezone are the firm's own settings. The last minute before
// opening is closed, the last minute before closing is open, and the weekday is the firm's.
func TestBusinessHoursAreTheFirmsOwn(t *testing.T) {
	type moment struct {
		now  string // UTC
		open bool
		next string // UTC; "" means now
	}
	for _, c := range []struct {
		name, zone, opens, closes string
		days                      []string
		moments                   []moment
	}{
		{"New York", "America/New_York", "09:00", "19:00", []string{"mon", "tue", "wed", "thu", "fri"}, []moment{
			{"2026-12-23T13:59:00Z", false, "2026-12-23T14:00:00Z"},
			{"2026-12-23T23:59:00Z", true, ""},
			{"2026-07-01T12:59:00Z", false, "2026-07-01T13:00:00Z"}, // summer time
			{"2026-07-01T23:00:00Z", false, "2026-07-02T13:00:00Z"},
		}},
		{"Los Angeles", "America/Los_Angeles", "09:00", "19:00", []string{"mon", "tue", "wed", "thu", "fri"}, []moment{
			{"2026-12-23T16:59:00Z", false, "2026-12-23T17:00:00Z"}, // New York has been open for two hours
			{"2026-12-24T02:59:00Z", true, ""},                      // New York has been closed for three
			{"2026-12-24T03:00:00Z", false, "2026-12-24T17:00:00Z"},
			{"2026-12-26T01:00:00Z", true, ""}, // Saturday in UTC, Friday 5:00 PM there
		}},
		{"Phoenix has no summer time", "America/Phoenix", "08:30", "17:15", []string{"mon", "tue", "wed", "thu", "fri"}, []moment{
			{"2026-07-01T15:29:00Z", false, "2026-07-01T15:30:00Z"},
			{"2026-07-02T00:14:00Z", true, ""},
			{"2026-07-02T00:15:00Z", false, "2026-07-02T15:30:00Z"},
			{"2026-12-23T15:30:00Z", true, ""},
		}},
		{"Tokyo", "Asia/Tokyo", "09:00", "19:00", []string{"mon"}, []moment{
			{"2026-12-20T23:59:00Z", false, "2026-12-21T00:00:00Z"}, // Monday morning there, Sunday in UTC
			{"2026-12-21T00:00:00Z", true, ""},
			{"2026-12-21T10:00:00Z", false, "2026-12-28T00:00:00Z"}, // one working day a week
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, err := NewBusinessHours(core.Firm{Timezone: c.zone, OpensAt: c.opens, ClosesAt: c.closes, WorkingDays: c.days})
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range c.moments {
				now, err := time.Parse(time.RFC3339, m.now)
				if err != nil {
					t.Fatal(err)
				}
				want := now
				if m.next != "" {
					if want, err = time.Parse(time.RFC3339, m.next); err != nil {
						t.Fatal(err)
					}
				}
				if got := h.IsOpen(now); got != m.open {
					t.Errorf("%s: open = %t", m.now, got)
				}
				if got := h.NextOpening(now); !got.Equal(want) {
					t.Errorf("%s: next opening %s, want %s", m.now, got.UTC(), want)
				}
			}
		})
	}
}

// PRD 6A step 1. A field that says neither yes nor no is for a person, unless another reason
// already leaves the matter out.
func TestMatterExclusionByFieldValues(t *testing.T) {
	const absent = "\x00"
	for _, c := range []struct {
		name, status, dead, bank string
		want                     Exclusion
	}{
		{"no fields at all", "Open", absent, absent, NotExcluded},
		{"both empty", "Open", " ", "", NotExcluded},
		{"both no", "Open", "N", "false", NotExcluded},
		{"not applicable", "Open", "N/A", "None", NotExcluded},
		{"yes in short", "Open", "y", "", ExcludedDead},
		{"yes as a number", "Open", "1", "", ExcludedDead},
		{"dead comes before bank closing", "Open", "Yes", "Yes", ExcludedDead},
		{"closed comes before dead", " CLOSED ", "Yes", "", ExcludedClosed},
		{"unclear dead, bank closing yes", "Open", "ask Sam", "Yes", ExcludedBankClosing},
		{"unclear dead, bank closing no", "Open", "ask Sam", "No", ExcludedUnclear},
		{"unclear bank closing", "Pending", "No", "perhaps", ExcludedUnclear},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := core.Matter{ProviderID: "1", Status: c.status}
			for name, value := range map[string]string{"DEAD": c.dead, "BANK CLOSING": c.bank} {
				if value != absent {
					m.CustomFields = append(m.CustomFields, core.CustomField{Name: name, Value: value})
				}
			}
			if got := MatterExclusion(testFirm(), m); got != c.want {
				t.Errorf("%q, want %q", got, c.want)
			}
		})
	}
	// A firm without such a field in Clio leaves nothing out because of it.
	firm := testFirm()
	firm.CustomFieldNames = nil
	if got := MatterExclusion(firm, core.Matter{ProviderID: "1", CustomFields: []core.CustomField{{Name: "DEAD", Value: "Yes"}, {Name: "", Value: "Yes"}}}); got != NotExcluded {
		t.Errorf("without configured fields: %q", got)
	}
}

func TestClassifyStatusesOfClio(t *testing.T) {
	today, due := date("2026-12-23"), date("2026-12-23")
	for status, want := range map[string]core.DueStatus{
		"In Progress": core.DueToday, "in_review": core.DueToday, "open": core.DueToday, "ACTIVE": core.DueToday,
		"Completed": core.Completed, "canceled": core.Inactive, "Inactive": core.Inactive, "on hold": core.NeedsReview,
	} {
		if got := Classify(core.Task{ProviderStatus: status, DueDate: &due}, today); got != want {
			t.Errorf("%q: %s, want %s", status, got, want)
		}
	}
}

// PRD 6A step 3: who a task is about, when Clio holds little or odd data.
func TestIdentifyPersonFromSparseData(t *testing.T) {
	field := func(name, value string) core.Matter {
		return core.Matter{ProviderID: "m", CustomFields: []core.CustomField{{Name: name, Value: value}}}
	}
	person := func(id, name, role, email string) core.Contact {
		return core.Contact{ProviderID: id, Name: name, Role: role, Email: email}
	}
	for _, c := range []struct {
		name, task string
		matter     core.Matter
		contacts   []core.Contact
		want       string // "" means a person must look
		salutation string
		emails     []string
	}{
		{"a contact without a name", "Follow up with seller attorney", core.Matter{ProviderID: "m"},
			[]core.Contact{person("1", " ", "Seller Attorney", "x@pike.example")}, "", "", nil},
		{"two contacts in one role", "Follow up with surveyor", core.Matter{ProviderID: "m"},
			[]core.Contact{person("1", "Ann Bly", "Surveyor", ""), person("2", "Cal Dow", "Surveyor", "")}, "", "", nil},
		{"one contact listed twice in a role", "Follow up with surveyor", core.Matter{ProviderID: "m"},
			[]core.Contact{person("1", "Ann Bly", "Surveyor", "ann@bly.example"), person("1", "Ann Bly", "Surveyor", "ann@bly.example")},
			"Ann Bly", "Dear Ann Bly,", []string{"ann@bly.example"}},
		{"the lender's attorney as a contact wins over the field", "Follow up with bank attorney", field("LENDER ATTORNEY", "Ito Law"),
			[]core.Contact{person("1", "Lee Ray", "Bank Attorney", "lee@ray.example")}, "Lee Ray", "Dear Counsel,", []string{"lee@ray.example"}},
		{"a field of several lines", "Follow up with title agency re: report", field("TITLE COMPANY", "Northgate Title\nJo Park\njo@northgate.example\n(212) 555-0111"),
			nil, "Northgate Title", "Dear Northgate Title,", []string{"jo@northgate.example"}},
		{"a field with only a telephone number", "Follow up with title company", field("TITLE COMPANY", "(212) 555-0111"), nil, "", "", nil},
		{"a field with an address and a dash for the name", "Follow up with title company", field("TITLE COMPANY", "\u2014 jo@northgate.example"), nil, "", "", nil},
		{"a dash on the line above the name", "Follow up with title company", field("TITLE COMPANY", "***\nNorthgate Title\njo@northgate.example"),
			nil, "Northgate Title", "Dear Northgate Title,", []string{"jo@northgate.example"}},
		{"an empty field", "Follow up with title company", field("TITLE COMPANY", ""), nil, "", "", nil},
		{"two clients", "Follow up with client", core.Matter{ProviderID: "m"},
			[]core.Contact{{ProviderID: "1", Name: "Ann Bly", IsClient: true}, {ProviderID: "2", Name: "Cal Dow", IsClient: true}}, "", "", nil},
		{"a namesake on the matter", "Follow up with Ann Bly", core.Matter{ProviderID: "m"},
			[]core.Contact{person("1", "Ann Bly", "Surveyor", ""), person("2", "Ann Bly", "Broker", "")}, "", "", nil},
		{"the other side's law firm", "Follow up with law firm re: rider", core.Matter{ProviderID: "m"},
			[]core.Contact{person("1", "Dana Pike", "Seller Attorney", "dana@pike.example")}, "Dana Pike", "Dear Counsel,", []string{"dana@pike.example"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, err := IdentifyPerson(testFirm(), c.task, c.matter, c.contacts)
			if c.want == "" {
				if !isReview(err) {
					t.Errorf("got %+v, %v; want a person to look", p, err)
				}
				return
			}
			if err != nil || p.Name != c.want || p.Salutation() != c.salutation || !slices.Equal(p.Emails, c.emails) {
				t.Errorf("got %+v, greeting %q, %v", p, p.Salutation(), err)
			}
		})
	}
	// A company named in a matter field has no contact id. It is still one person to follow up
	// with, however its name is written.
	groups := GroupFollowUps([]FollowUp{
		{core.Task{ProviderID: "1", MatterProviderID: "m"}, Person{Name: "Northgate Title"}},
		{core.Task{ProviderID: "2", MatterProviderID: "m"}, Person{Name: " NORTHGATE  title "}},
		{core.Task{ProviderID: "3", MatterProviderID: "m"}, Person{Name: "Northgate Survey"}},
	})
	if len(groups) != 2 || len(groups[0].Tasks) != 2 {
		t.Errorf("groups: %+v", groups)
	}
}

// PRD FR-05: what counts as evidence for a matter.
func TestMatchEvidence(t *testing.T) {
	due := func(id, name string, complete bool) core.Task {
		return core.Task{ProviderID: id, Name: name, Complete: complete}
	}
	client := func(name string) core.Contact { return core.Contact{Name: name, IsClient: true} }
	number := func(n string) MatchCandidate {
		return MatchCandidate{Matter: core.Matter{ProviderID: "a", DisplayNumber: n}}
	}
	for _, c := range []struct {
		name      string
		candidate MatchCandidate
		subject   string
		body      string
		method    MatchMethod // "" means no evidence
		task      string
	}{
		{"number in any case", number("HL-2026-7"), "re: hl-2026-7", "", MatchMatterNumber, ""},
		{"number at the end of a sentence", number("2026-0412"), "", "This is about 2026-0412.", MatchMatterNumber, ""},
		{"number glued once and free once", number("2026-0412"), "", "x2026-0412, see 2026-0412", MatchMatterNumber, ""},
		{"number between dashes", number("2026-0412"), "Closing - 2026-0412 - keys", "", MatchMatterNumber, ""},
		{"number in a longer one", number("2026-0412"), "2026-0412-B", "A-2026-0412", "", ""},
		{"four characters are too few", number("0412"), "0412", "0412", "", ""},
		{"five are enough", number("04127"), "04127", "", MatchMatterNumber, ""},
		{"a name is not a number", number("HARLOW"), "HARLOW", "", "", ""},
		{"the client's full name", MatchCandidate{Matter: core.Matter{ProviderID: "a"}, Contacts: []core.Contact{client("Marcus Harlow")}},
			"", "I write for MARCUS HARLOW.", MatchClientName, ""},
		{"half of the client's name", MatchCandidate{Matter: core.Matter{ProviderID: "a"}, Contacts: []core.Contact{client("Marcus Harlow")}},
			"", "Marcus called.", "", ""},
		{"a client of one word", MatchCandidate{Matter: core.Matter{ProviderID: "a"}, Contacts: []core.Contact{client("Harlow")}},
			"", "Harlow called.", "", ""},
		{"another contact's name", MatchCandidate{Matter: core.Matter{ProviderID: "a"}, Contacts: []core.Contact{{Name: "Dana Pike", Role: "Broker"}}},
			"", "Dana Pike called.", "", ""},
		{"what one task waits for", MatchCandidate{Matter: core.Matter{ProviderID: "a"}, Tasks: []core.Task{due("1", "Follow up with client re: signed rider", false)}},
			"", "The signed rider is attached.", MatchTaskItem, "1"},
		{"what two tasks wait for", MatchCandidate{Matter: core.Matter{ProviderID: "a"}, Tasks: []core.Task{
			due("1", "Follow up with client re: signed rider", false), due("2", "Follow up with broker re: signed rider", false)}},
			"", "The signed rider is attached.", MatchTaskItem, ""},
		{"what a completed task waited for", MatchCandidate{Matter: core.Matter{ProviderID: "a"}, Tasks: []core.Task{due("1", "Follow up with client re: signed rider", true)}},
			"", "The signed rider is attached.", "", ""},
		{"one common word", MatchCandidate{Matter: core.Matter{ProviderID: "a"}, Tasks: []core.Task{due("1", "Follow up with client re: rider", false)}},
			"", "The rider is attached.", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The sender is verified and unknown, so what is written is the only evidence.
			got := MatchEmail(testFirm(), core.Message{From: addr("x@other.example"), SenderAuthenticated: true, Subject: c.subject, Body: c.body},
				[]MatchCandidate{c.candidate}, nil)
			if c.method == "" {
				if len(got) != 0 {
					t.Errorf("evidence found: %+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Method != c.method || got[0].TaskID != c.task || len(got[0].Evidence) != 1 {
				t.Fatalf("got %+v", got)
			}
			if DecideMatch(got, 0.01).Accepted {
				t.Error("words in an email were enough to place it without a person")
			}
		})
	}
	// Mail without a sender must not meet a contact without an address.
	if got := MatchEmail(testFirm(), core.Message{SenderAuthenticated: true}, []MatchCandidate{{Matter: core.Matter{ProviderID: "a"}, Contacts: []core.Contact{{Name: "No Address"}}}}, nil); len(got) != 0 {
		t.Errorf("two missing addresses were taken for the same: %+v", got)
	}
	// Every known address in the matter's field counts, and a link to a matter we do not hold does not.
	several := MatchCandidate{Matter: core.Matter{ProviderID: "a", CustomFields: []core.CustomField{{Name: "LAW FIRM EMAIL", Value: "Office <office@pike.example>; dana@pike.example"}}}}
	m := core.Message{ThreadID: "t", From: addr("Dana@Pike.example"), SenderAuthenticated: true}
	if d := DecideMatch(MatchEmail(testFirm(), m, []MatchCandidate{several}, map[string]string{"t": "gone"}), 0); !d.Accepted || d.Match.Method != MatchSenderAddress {
		t.Errorf("second address of the field: %+v", d)
	}
}

// DECISIONS 3.2 and 3.4: how far ahead the best match must be, and what settles it all the same.
func TestDecideMatchMargin(t *testing.T) {
	m := func(id string, method MatchMethod, confidence float64) Match {
		return Match{MatterID: id, Method: method, Confidence: confidence}
	}
	client := m("b", MatchSenderAddress, 0.5)
	client.ClientNamed = true
	for _, c := range []struct {
		name    string
		matches []Match
		want    string
	}{
		{"just too close", []Match{m("a", MatchSenderAddress, 0.899), m("b", MatchSenderAddress, 0.8)}, ""},
		{"just far enough", []Match{m("a", MatchSenderAddress, 0.901), m("b", MatchSenderAddress, 0.8)}, "a"},
		{"the number settles a close call", []Match{m("a", MatchMatterNumber, 0.9), m("b", MatchSenderAddress, 0.89)}, "a"},
		{"two numbers do not", []Match{m("a", MatchMatterNumber, 0.99), m("b", MatchMatterNumber, 0.2)}, ""},
		{"another matter's conversation does not", []Match{m("a", MatchMatterNumber, 0.99), m("b", MatchThreadMapping, 0.2)}, ""},
		{"another matter's client, far behind", []Match{m("a", MatchSenderAddress, 0.99), client}, ""},
	} {
		if d := DecideMatch(c.matches, 0); d.Match.MatterID != c.want || d.Accepted != (c.want != "") {
			t.Errorf("%s: %+v", c.name, d)
		}
	}
}

// The order of the steps in section 6A when several things are true at once.
func TestDecideWhenSeveralThingsAreTrue(t *testing.T) {
	waiting := Response{Unverified: []core.Message{{ID: "x"}}}
	engaged := Engagement{EngagementFound, "A matter note is dated today."}
	for _, c := range []struct {
		name       string
		found      Response
		judged     ResponseStatus
		engagement Engagement
		days       int
		want       Action
	}{
		{"an answer, and a later message that cannot be relied on", waiting, ResponseReceived, engaged, 3, ActionResponded},
		{"an answer on a day staff wrote", Response{}, ResponseReceived, engaged, 0, ActionResponded},
		{"staff wrote, and the AI could not judge", Response{}, ResponseUnknown, engaged, 1, ActionStaffEngaged},
		{"engagement not checked, days not counted", Response{}, ResponseNone, Engagement{}, -1, ActionReview},
	} {
		if d := Decide(c.found, c.judged, c.engagement, c.days, DefaultReminderDays, false); d.Action != c.want || d.ReminderDay != 0 {
			t.Errorf("%s: %+v", c.name, d)
		}
	}
}

// PRD 6A step 6: "today" is the firm's calendar date, for notes and messages alike.
func TestEngagementIsJudgedByTheFirmsDate(t *testing.T) {
	pacific, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	late := time.Date(2026, 12, 24, 4, 30, 0, 0, time.UTC) // Dec 23: 11:30 PM in New York, 8:30 PM in Los Angeles
	early := time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC) // Dec 24, 1:00 AM in New York; Dec 23, 10:00 PM in Los Angeles
	for _, c := range []struct {
		name string
		loc  *time.Location
		at   time.Time
		want EngagementStatus
	}{
		{"New York, before midnight", newYork, late, EngagementFound},
		{"New York, after midnight", newYork, early, EngagementNone},
		{"Los Angeles, before midnight", pacific, early, EngagementFound},
	} {
		quiet := thread(mail("1", mailbox, "dana@reyes.example.com", "2026-12-18 10:00"))
		in := EngagementInput{Today: date("2026-12-23"), Location: c.loc, FirmAddresses: firmAddresses, Thread: &quiet, NotesRead: true,
			Tasks: []core.Task{{}}, Matter: &core.Matter{ProviderID: "m"}}
		in.Notes = []core.Note{{CreatedAt: c.at}} // a note without a date of its own
		if got := CheckEngagement(testFirm(), in); got.Status != c.want {
			t.Errorf("%s, note: %+v", c.name, got)
		}
		in.Notes = nil
		sent := mail("2", mailbox, "dana@reyes.example.com", "2026-12-18 10:00")
		sent.SentAt = c.at
		busy := thread(sent)
		in.Thread = &busy
		if got := CheckEngagement(testFirm(), in); got.Status != c.want {
			t.Errorf("%s, message: %+v", c.name, got)
		}
	}
	// Without a task nothing says what staff logged, and without a timezone there is no today.
	quiet := thread(mail("1", mailbox, "dana@reyes.example.com", "2026-12-18 10:00"))
	whole := EngagementInput{Today: date("2026-12-23"), Location: newYork, FirmAddresses: firmAddresses, Thread: &quiet, NotesRead: true,
		Tasks: []core.Task{{}}, Matter: &core.Matter{ProviderID: "m"}}
	for name, change := range map[string]func(*EngagementInput){
		"no task": func(in *EngagementInput) { in.Tasks = nil }, "no timezone": func(in *EngagementInput) { in.Location = nil },
		"no date": func(in *EngagementInput) { in.Today = core.Date{} },
	} {
		in := whole
		change(&in)
		if got := CheckEngagement(testFirm(), in); got.Status != EngagementUnknown {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// PRD 6A step 7: which dates count, by the firm's calendar, and whose answer restarts the count.
func TestReminderDaysByTimezoneAndSender(t *testing.T) {
	pacific, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	sent := func(utc string) core.Message {
		m := mail(utc, mailbox, "dana@reyes.example.com", "2026-12-01 10:00")
		m.SentAt, err = time.Parse(time.RFC3339, utc)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	ask, second, third := sent("2026-12-17T15:00:00Z"), sent("2026-12-18T04:30:00Z"), sent("2026-12-18T06:00:00Z")
	for _, c := range []struct {
		name string
		loc  *time.Location
		days int
	}{
		{"New York: 11:30 PM is still the day of the request, 1:00 AM is not", newYork, 1},
		{"Los Angeles: all on one day", pacific, 0},
		{"UTC: both on the next day", time.UTC, 1},
	} {
		if h, err := CountReminderDays(thread(ask, second, third), dana, firmAddresses, c.loc, nil); err != nil || len(h.Days) != c.days {
			t.Errorf("%s: %+v, %v", c.name, h, err)
		}
	}

	out := func(when string) core.Message { return mail("out"+when, mailbox, "dana@reyes.example.com", when) }
	for _, c := range []struct {
		name   string
		person Person
		reply  core.Message
		days   int
	}{
		{"a colleague of the person", dana, mail("r", "para@reyes.example.com", mailbox, "2026-12-19 12:00"), 1},
		{"somebody else", dana, mail("r", "x@other.example.com", mailbox, "2026-12-19 12:00"), 2},
		{"anyone, when no address is known", Person{Name: "Dana Reyes"}, mail("r", "x@other.example.com", mailbox, "2026-12-19 12:00"), 1},
		{"an unknown sender at the firm's own domain", dana, mail("r", "new@examplelaw.example.com", mailbox, "2026-12-19 12:00"), 2},
		{"a draft of the person's answer", dana, draft(mail("r", "dana@reyes.example.com", mailbox, "2026-12-19 12:00")), 2},
	} {
		h, err := CountReminderDays(thread(out("2026-12-17 10:00"), out("2026-12-18 10:00"), c.reply, out("2026-12-21 10:00")), c.person, firmAddresses, newYork, nil)
		if err != nil || len(h.Days) != c.days {
			t.Errorf("%s: %v, %v", c.name, h.Days, err)
		}
	}
}

func TestLoggedDatesAtTheEdges(t *testing.T) {
	h := ReminderHistory{OriginalRequest: date("2026-12-17")}
	logged := []core.Date{date("2026-12-16"), date("2026-12-17"), date("2026-12-18"), date("2026-12-23"), date("2026-12-24")}
	d := CompareLoggedDates(h, logged, date("2026-12-23"))
	if !slices.Equal(d.OnlyLogged, []core.Date{date("2026-12-18"), date("2026-12-23")}) || len(d.OnlyCounted) != 0 {
		t.Errorf("difference: %+v", d)
	}
}

func TestDatesInLeapYearsAndWords(t *testing.T) {
	for _, c := range []struct{ text, today, want string }{
		{"2/29", "2028-03-01", "2028-02-29"},
		{"2/29", "2027-02-01", "2028-02-29"}, // the only one within a year
		{"2/29", "2026-07-01", ""},           // none near
		{"2/29/2026, 2/29/28", "2026-07-01", "2028-02-29"},
		{"dismay 5, mayor 6, May 7", "2026-05-08", "2026-05-07"},
		{"2026-13-01, 2026-12-32", "2026-12-23", ""},
		{"12-23", "2026-12-23", ""}, // without a year this can be anything
		{"Jan 2nd", "2026-12-30", "2027-01-02"},
	} {
		var got []string
		for _, d := range DatesIn(c.text, date(c.today)) {
			got = append(got, d.String())
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%q on %s: %v, want %q", c.text, c.today, got, c.want)
		}
	}
}

// PRD FR-12: one or two short sentences, at most five lines. On screen a line holds 100 characters.
func TestLengthOfAnEmail(t *testing.T) {
	five := "We are\nfollowing up\non the\nsigned contract\nfor the closing."
	for _, c := range []struct {
		name, text string
		ok         bool
	}{
		{"five lines", five, true},
		{"five lines with Windows line ends", strings.ReplaceAll(five, "\n", "\r\n"), true},
		{"six lines", "Please note:\n" + five, false},
		{"five full lines in one", strings.Repeat("a", 500), true},
		{"one character more", strings.Repeat("a", 501), false},
		{"characters are counted, not bytes", strings.Repeat("é", 500), true},
		{"blank lines count", "One\n\n\n\n\nTwo", false},
	} {
		if err := ValidateSentences(c.text); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if err := ValidateSentences("Our secret plan. Is here. Now."); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("the error repeats the text: %v", err)
	}
}

func TestComposedEmailKeepsItsFrame(t *testing.T) {
	firm := testFirm()
	firm.SignOffLine, firm.Footer = "  Example Law Closing \n", "Office closed Dec 25.\r\n\r\nConfidential."
	got, err := ComposeEmail(firm, "Dear Ann Bly,", "Any news?\r\nPlease let us know.")
	want := "Dear Ann Bly,\n\nAny news?\nPlease let us know.\n\nRegards,\nExample Law Closing\n\nOffice closed Dec 25.\r\n\r\nConfidential."
	if err != nil || got != want {
		t.Errorf("%q, %v", got, err)
	}
	for _, salutation := range []string{"Dear Ann Bly", "Hello Ann,", "Dear  Ann,", "Dear Ann,\r\nBcc: x@other.example,"} {
		if body, err := ComposeEmail(firm, salutation, "Any news?"); err == nil || body != "" {
			t.Errorf("the greeting %q was accepted", salutation)
		}
	}
}

// Names and numbers come from Clio, where anyone at the firm can type anything. They must not add
// lines to the task that staff approve.
func TestCallTaskTextStaysOnItsLines(t *testing.T) {
	hours, err := NewBusinessHours(testFirm())
	if err != nil {
		t.Fatal(err)
	}
	group := FollowUpGroup{MatterID: "m", Person: Person{Name: "Ann\nBly\x07", Phone: "212\n555 0100"}, Tasks: []core.Task{
		{Name: "Follow up with client re: signed\trider"}, {Name: "Second follow up with client re: signed rider"}}}
	got, err := NewCallTask(group, ReminderHistory{Days: []core.Date{date("2026-12-23")}}, hours, date("2026-12-25"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Call Ann Bly - signed rider" || strings.Count(got.Description, "\n") != 2 || !strings.HasSuffix(got.Description, "Telephone: 212 555 0100") {
		t.Errorf("task %+v", got)
	}
	if got.DueDate != date("2026-12-28") { // from a Friday, over the weekend
		t.Errorf("due %s", got.DueDate)
	}
}

func TestKeyNamesWhatIsMissing(t *testing.T) {
	a, err := Key("x", map[string]string{"a": "1", "b": "2"})
	if err != nil {
		t.Fatal(err)
	}
	for name, other := range map[string]struct {
		action string
		parts  map[string]string
	}{
		"another action": {"y", map[string]string{"a": "1", "b": "2"}},
		"values swapped": {"x", map[string]string{"a": "2", "b": "1"}},
		"another name":   {"x", map[string]string{"a": "1", "c": "2"}},
	} {
		if b, err := Key(other.action, other.parts); err != nil || a == b {
			t.Errorf("%s: the same key, or %v", name, err)
		}
	}
	if _, err := Key("x", nil); err == nil {
		t.Error("a key without parts was accepted")
	}
	if _, err := ReminderDraftKey("firm-1", "mailbox-1", "", date("2026-12-23")); err == nil || !strings.Contains(err.Error(), "thread") {
		t.Errorf("a missing conversation: %v", err)
	}
	if _, err := LabelKey("", "m", core.LabelTaskDraft); err == nil || !strings.Contains(err.Error(), "firm") {
		t.Errorf("a missing firm: %v", err)
	}
}
