package api

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/testkit"
)

func (s *site) list(t *testing.T, email, kind, search string) (answer contactsAnswer) {
	t.Helper()
	path := "/v1/contacts?kind=" + kind + "&q=" + url.QueryEscape(search)
	if err := json.Unmarshal([]byte(s.want(t, 200, "", email, "GET", path, nil)), &answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// names is a list as a person reads it: each address with the name beside it.
func names(answer contactsAnswer) string {
	var out []string
	for _, c := range answer.Contacts {
		who := c.Name + " " + c.Email
		if !c.FromClio {
			who += " (typed)"
		}
		if c.Automatic {
			who += " (follows Clio)"
		}
		out = append(out, who)
	}
	return strings.Join(out, "; ")
}

func (s *site) fromClio(t *testing.T, kind, search string) string {
	t.Helper()
	var answer clioContactsAnswer
	path := "/v1/clio-contacts?kind=" + kind + "&q=" + url.QueryEscape(search)
	if err := json.Unmarshal([]byte(s.want(t, 200, "", testkit.StaffEmail, "GET", path, nil)), &answer); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range answer.Contacts {
		who := c.Name + " " + strings.Join(c.Emails, ",")
		if c.IsClient {
			who += " (client)"
		}
		out = append(out, who)
	}
	return strings.Join(out, "; ")
}

// The priority contacts and the VIP clients are taken from Clio's address book, never typed
// (DECISIONS.md 16.6). A contact without an email address there cannot go on a list.
func TestAContactIsTakenFromClioAndNeverTyped(t *testing.T) {
	s := newSite(t)
	matter := s.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0501", Description: "Hassan purchase", Status: "Open"})
	riya := s.Clio.SetClient(matter, core.Contact{Name: "Riya Hassan", Email: "Riya@Hassan.example"})
	s.Clio.SetMoreEmails(riya, "riya.hassan@work.example")
	title := s.Clio.AddContact(core.Contact{Name: " Northgate\n Title ", Email: "orders@northgate-title.example"})
	silent := s.Clio.AddContact(core.Contact{Name: "Sam Whitcombe-Hassan", IsClient: true})
	const (
		riyaInClio  = "Riya Hassan riya@hassan.example,riya.hassan@work.example (client)"
		titleInClio = "Northgate Title orders@northgate-title.example"
	)
	add := func(kind, clioID string) map[string]string {
		return map[string]string{"kind": kind, "clioContactId": clioID}
	}

	// What Clio offers: by its own search, and never a contact without an address.
	if got := s.fromClio(t, "vip", "hassan"); got != riyaInClio {
		t.Fatalf("offered for hassan: %s", got)
	}
	if got := s.fromClio(t, "priority", "NORTHGATE"); got != titleInClio {
		t.Errorf("offered for northgate: %s", got)
	}

	// Taken from Clio: every address Clio has for her, under Clio's name.
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/contacts", add("vip", riya))
	if got := s.list(t, testkit.StaffEmail, "vip", ""); names(got) != "Riya Hassan riya.hassan@work.example; Riya Hassan riya@hassan.example" || got.Total != 2 || got.Matching != 2 {
		t.Fatalf("the VIP clients: %s (%d, %d)", names(got), got.Total, got.Matching)
	}
	// Once on a list, Clio no longer offers her for it. For the other list it does.
	if got := s.fromClio(t, "vip", "hassan"); got != "" {
		t.Errorf("offered again for the list she is on: %s", got)
	}
	if got := s.fromClio(t, "priority", "hassan"); got != riyaInClio {
		t.Errorf("offered for the other list: %s", got)
	}
	s.want(t, 422, `"clioContactId":"This contact is already on this list."`, testkit.StaffEmail, "POST", "/v1/contacts", add("vip", riya))
	// A contact may stand on both lists.
	s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/contacts", add("priority", title))
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/contacts", add("vip", title))

	// Nothing is typed on these two lists, and nothing sent beside the id counts.
	const choose = `"clioContactId":"Choose a contact from Clio.`
	const none = `"clioContactId":"Clio has no contact with an email address under this id.`
	for want, body := range map[string]map[string]string{
		choose + " A":  {"kind": "vip", "name": "Dana Pike", "email": "dana@pike-law.example"},
		choose + " A ": {"kind": "priority", "clioContactId": riya, "email": "someone.else@example.com"},
		choose:         {"kind": "vip", "clioContactId": "the first one"},
		none:           add("vip", silent),
		none + " ":     add("priority", "999999"),
		`"kind":`:      add("friends", riya),
	} {
		s.want(t, 422, strings.TrimSpace(want), testkit.StaffEmail, "POST", "/v1/contacts", body)
	}
	// A lead source is still typed, and is no contact of Clio.
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/contacts", map[string]string{"kind": "lead", "name": "Website form", "email": "Forms@Intake.example"})
	s.want(t, 422, `"email":"This address is already on this list."`, testkit.StaffEmail, "POST", "/v1/contacts", map[string]string{"kind": "lead", "name": "Again", "email": "forms@intake.example"})
	s.want(t, 422, `"clioContactId":"A lead source is typed in.`, testkit.StaffEmail, "POST", "/v1/contacts", add("lead", riya))

	// A list is read by its name, and searched by name and by address.
	vips := s.list(t, testkit.StaffEmail, "vip", "")
	const all = "Northgate Title orders@northgate-title.example; Riya Hassan riya.hassan@work.example; Riya Hassan riya@hassan.example"
	if names(vips) != all || vips.Total != 3 {
		t.Fatalf("the VIP clients: %s", names(vips))
	}
	if got := s.list(t, testkit.StaffEmail, "vip", "WORK.example"); names(got) != "Riya Hassan riya.hassan@work.example" || got.Total != 3 || got.Matching != 1 {
		t.Errorf("searched by address: %s (%d of %d)", names(got), got.Matching, got.Total)
	}
	if got := s.list(t, testkit.StaffEmail, "lead", ""); names(got) != "Website form forms@intake.example (typed)" {
		t.Errorf("the lead sources: %s", names(got))
	}
	for _, path := range []string{"/v1/contacts", "/v1/contacts?kind=friends", "/v1/clio-contacts", "/v1/clio-contacts?kind=lead", "/v1/contacts?kind=vip&q=" + strings.Repeat("x", 101)} {
		s.want(t, 400, `"bad_request"`, testkit.StaffEmail, "GET", path, nil)
	}

	// Name and address are Clio's: they are not changed here. A lead source is.
	one := "/v1/contacts/" + vips.Contacts[1].ID
	changed := map[string]string{"name": "Riya S. Hassan", "email": "riya@hassan.example"}
	s.want(t, 409, `"from_clio"`, testkit.StaffEmail, "PUT", one, changed)
	lead := "/v1/contacts/" + s.list(t, testkit.StaffEmail, "lead", "").Contacts[0].ID
	s.want(t, 204, "", testkit.StaffEmail, "PUT", lead, map[string]string{"name": "Website enquiry form", "email": "forms@intake.example"})
	// Removing one address of a contact of Clio removes the contact: the address would come back.
	s.want(t, 404, `"not_found"`, otherAdmin, "PUT", one, changed)
	s.want(t, 404, `"not_found"`, otherAdmin, "DELETE", one, nil)
	s.want(t, 204, "", testkit.StaffEmail, "DELETE", one, nil)
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "DELETE", one, nil)
	if got := s.list(t, testkit.StaffEmail, "vip", ""); names(got) != "Northgate Title orders@northgate-title.example" {
		t.Errorf("after Riya was removed: %s", names(got))
	}
	if got := s.list(t, testkit.StaffEmail, "priority", ""); names(got) != "Northgate Title orders@northgate-title.example" {
		t.Errorf("the other list lost something: %s", names(got))
	}
	s.want(t, 204, "", testkit.StaffEmail, "DELETE", lead, nil)

	// Another firm sees none of it, and has no Clio of its own to ask.
	if got := s.list(t, otherAdmin, "vip", ""); got.Total != 0 || len(got.Contacts) != 0 {
		t.Errorf("another firm sees %s", names(got))
	}
	s.want(t, 503, `"clio_unavailable"`, otherAdmin, "GET", "/v1/clio-contacts?kind=vip", nil)
	s.want(t, 503, `"clio_unavailable"`, otherAdmin, "POST", "/v1/contacts", add("vip", riya))

	log := s.want(t, 200, "", testkit.AdminEmail, "GET", "/v1/audit-events", nil)
	for _, line := range []string{"Riya Hassan was added to the VIP clients from Clio.", "Northgate Title was added to the priority contacts from Clio.",
		"Website form was added to the new client lead sources.", "Website enquiry form was changed in the new client lead sources.",
		"Riya Hassan was removed from the VIP clients.", "Website enquiry form was removed from the new client lead sources."} {
		if !strings.Contains(log, line) {
			t.Errorf("the audit log lacks %q", line)
		}
	}
}

// A client that the system put on the priority list follows Clio: nobody removes it here.
func TestAClientThatFollowsClioStays(t *testing.T) {
	s := newSite(t)
	s.exec(t, `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id, automatic)
		values ($1, 'priority', 'Riya Hassan', 'riya@hassan.example', '7002', true)`, s.FirmID)
	listed := s.list(t, testkit.StaffEmail, "priority", "")
	if names(listed) != "Riya Hassan riya@hassan.example (follows Clio)" {
		t.Fatalf("the priority contacts: %s", names(listed))
	}
	path := "/v1/contacts/" + listed.Contacts[0].ID
	for _, email := range []string{testkit.StaffEmail, testkit.AdminEmail} {
		s.want(t, 409, `"follows_clio"`, email, "DELETE", path, nil)
	}
	s.want(t, 409, `"from_clio"`, testkit.AdminEmail, "PUT", path, map[string]string{"name": "Riya", "email": "riya@hassan.example"})
	if got := s.list(t, testkit.StaffEmail, "priority", ""); names(got) != names(listed) {
		t.Errorf("after the refusals: %s", names(got))
	}
}

// When Clio cannot be asked, nothing is offered and nothing is added: the person is told so.
func TestTheContactListsWhenClioCannotBeAsked(t *testing.T) {
	s := newSite(t)
	riya := s.Clio.AddContact(core.Contact{Name: "Riya Hassan", IsClient: true, Email: "riya@hassan.example"})
	for name, stop := range map[string]func(bool){
		"the permission for contacts is missing": func(on bool) {
			if on {
				s.Clio.Forbid("contacts")
			} else {
				s.Clio.Forbid()
			}
		},
		"access was withdrawn": s.Clio.SetRevoked,
	} {
		t.Run(name, func(t *testing.T) {
			stop(true)
			s.want(t, 503, `"clio_unavailable"`, testkit.StaffEmail, "GET", "/v1/clio-contacts?kind=vip", nil)
			s.want(t, 503, `"clio_unavailable"`, testkit.StaffEmail, "POST", "/v1/contacts", map[string]string{"kind": "vip", "clioContactId": riya})
			if got := s.list(t, testkit.StaffEmail, "vip", ""); got.Total != 0 {
				t.Errorf("added without Clio: %s", names(got))
			}
			stop(false)
		})
	}
	// Clio answers, and says no this once: too many requests, or a failure of its own.
	for status, says := range map[int]string{429: "Try again in a minute.", 500: "Clio could not be reached."} {
		s.Clio.FailNext(1, status, 30*time.Second)
		s.want(t, 503, says, testkit.StaffEmail, "GET", "/v1/clio-contacts?kind=vip", nil)
		s.Clio.FailNext(1, status, 30*time.Second)
		s.want(t, 503, says, testkit.StaffEmail, "POST", "/v1/contacts", map[string]string{"kind": "vip", "clioContactId": riya})
	}
	if got := s.list(t, testkit.StaffEmail, "vip", ""); got.Total != 0 {
		t.Errorf("added without Clio's answer: %s", names(got))
	}
	// With Clio back, the same request is taken.
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/contacts", map[string]string{"kind": "vip", "clioContactId": riya})
	if got := s.fromClio(t, "vip", ""); strings.Contains(got, "Riya") {
		t.Errorf("still offered: %s", got)
	}
}

// One search offers 50 contacts at most, and says when Clio has more.
func TestClioOffersSoManyContactsAtOnce(t *testing.T) {
	s := newSite(t)
	for i := range 60 {
		s.Clio.AddContact(core.Contact{Name: "Bulk Client " + string(rune('A'+i/26)) + string(rune('a'+i%26)), Email: "bulk" + string(rune('a'+i/26)) + string(rune('a'+i%26)) + "@example.com"})
	}
	var answer clioContactsAnswer
	if err := json.Unmarshal([]byte(s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/clio-contacts?kind=vip&q=bulk", nil)), &answer); err != nil {
		t.Fatal(err)
	}
	if len(answer.Contacts) != mostOffered || !answer.More || answer.Contacts[0].Name != "Bulk Client Aa" {
		t.Errorf("%d offered, more %v, first %q", len(answer.Contacts), answer.More, answer.Contacts[0].Name)
	}
	if err := json.Unmarshal([]byte(s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/clio-contacts?kind=vip&q=bulkaa", nil)), &answer); err != nil {
		t.Fatal(err)
	}
	if len(answer.Contacts) != 1 || answer.More {
		t.Errorf("a narrow search: %d offered, more %v", len(answer.Contacts), answer.More)
	}
}

// A firm's clients can be thousands: one answer holds the first hundred by name, and says how
// many there are and how many the search finds.
func TestOneAnswerHoldsAHundredContacts(t *testing.T) {
	s := newSite(t)
	const rows = `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id)
		select $1, 'vip', 'Client ' || to_char(n, 'FM000'), 'client' || n || '@example.com', n::text from generate_series(1, $2::int) n`
	s.exec(t, rows, s.FirmID, mostContacts+5)
	s.exec(t, rows, s.otherID, 7)
	got := s.list(t, testkit.StaffEmail, "vip", "")
	if len(got.Contacts) != mostContacts || got.Total != mostContacts+5 || got.Matching != mostContacts+5 || got.Contacts[0].Name != "Client 001" || got.Contacts[mostContacts-1].Name != "Client 100" {
		t.Fatalf("%d of %d (%d), from %q", len(got.Contacts), got.Matching, got.Total, got.Contacts[0].Name)
	}
	// The one that the first hundred do not hold is found by its name.
	if got = s.list(t, testkit.StaffEmail, "vip", "client 105"); names(got) != "Client 105 client105@example.com" || got.Matching != 1 || got.Total != mostContacts+5 {
		t.Errorf("searched: %s (%d of %d)", names(got), got.Matching, got.Total)
	}
	// What is searched for is text, and no pattern.
	for _, search := range []string{"%", "_", "client%5", `\`} {
		if got = s.list(t, testkit.StaffEmail, "vip", search); got.Matching != 0 || len(got.Contacts) != 0 {
			t.Errorf("%q finds %d", search, got.Matching)
		}
	}
	// A character that the database cannot hold is a request that cannot be read, not a failure of ours.
	for _, path := range []string{"/v1/contacts?kind=vip&q=%00", "/v1/clio-contacts?kind=vip&q=a%00", "/v1/clio-contacts?kind=vip&q=%FF", "/v1/clio-contacts?kind=vip&q=" + strings.Repeat("x", 101)} {
		s.want(t, 400, `"bad_request"`, testkit.StaffEmail, "GET", path, nil)
	}
}

// The addresses new client leads come from are typed, and are checked like a person's: when one is
// added and when it is changed.
func TestALeadSourceIsChecked(t *testing.T) {
	s := newSite(t)
	const path = "/v1/contacts"
	lead := func(name, email string) map[string]any {
		return map[string]any{"kind": "lead", "name": name, "email": email}
	}
	s.want(t, 204, "", testkit.StaffEmail, "POST", path, lead("Website form", "forms@intake.example"))
	s.want(t, 204, "", testkit.StaffEmail, "POST", path, lead("Phone service", "calls@intake.example"))
	before := s.list(t, testkit.StaffEmail, "lead", "")
	one := path + "/" + before.Contacts[1].ID // the website form
	for _, c := range []struct{ name, email, fields string }{
		{"", "", "email name"}, {" ", "forms2@intake.example", "name"}, {strings.Repeat("é", 101), "forms2@intake.example", "name"},
		{"Form", "forms2", "email"}, {"Form", "Form <forms2@intake.example>", "email"}, {"Form", "CALLS@intake.example", "email"},
	} {
		if got := s.wrongFields(t, "POST", path, lead(c.name, c.email)); got != c.fields {
			t.Errorf("adding %.20q %q: wrong are %q, want %q", c.name, c.email, got, c.fields)
		}
		if got := s.wrongFields(t, "PUT", one, map[string]any{"name": c.name, "email": c.email}); got != c.fields {
			t.Errorf("changing to %.20q %q: wrong are %q, want %q", c.name, c.email, got, c.fields)
		}
	}
	if after := s.list(t, testkit.StaffEmail, "lead", ""); names(after) != names(before) {
		t.Errorf("after the refusals: %s", names(after))
	}
	// Its own address is not "already on the list", in capitals either.
	s.want(t, 204, "", testkit.StaffEmail, "PUT", one, map[string]string{"name": " Website  form ", "email": "Forms@Intake.example"})
	if got := s.list(t, testkit.StaffEmail, "lead", "forms@"); len(got.Contacts) != 1 || got.Contacts[0].Email != "forms@intake.example" {
		t.Errorf("after the change: %s", names(got))
	}
}

// Staff take a contact from Clio, and the system follows Clio's clients. The two meet on the
// priority list, and what staff do never touches what the system put there.
func TestWhatStaffTakeLeavesTheSystemsContactsAlone(t *testing.T) {
	s := newSite(t)
	riya := s.Clio.AddContact(core.Contact{Name: "Riya Hassan", IsClient: true, Email: "riya@hassan.example"})
	system := func(email string) {
		s.exec(t, `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id, automatic) values ($1, 'priority', 'Riya Hassan', $2, $3, true)`,
			s.FirmID, email, riya)
	}
	system("riya@hassan.example")
	add := func(kind string) map[string]string {
		return map[string]string{"kind": kind, "clioContactId": riya}
	}
	s.want(t, 422, "This contact is already on this list.", testkit.StaffEmail, "POST", "/v1/contacts", add("priority"))

	// Two people take her for the VIP clients at once: she is on it once, and one of them is told.
	var statuses [2]int
	var group sync.WaitGroup
	for i := range statuses {
		group.Go(func() { statuses[i], _ = s.call(t, testkit.StaffEmail, "POST", "/v1/contacts", add("vip")) })
	}
	group.Wait()
	slices.Sort(statuses[:])
	if statuses != [2]int{204, 422} {
		t.Errorf("two at once: %v", statuses)
	}
	vip := s.list(t, testkit.StaffEmail, "vip", "")
	if names(vip) != "Riya Hassan riya@hassan.example" {
		t.Fatalf("the VIP clients: %s", names(vip))
	}
	s.want(t, 204, "", testkit.StaffEmail, "DELETE", "/v1/contacts/"+vip.Contacts[0].ID, nil)

	// One address was taken by a person, before the system followed the other.
	s.exec(t, `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id) values ($1, 'priority', 'Riya Hassan', 'riya@work.example', $2)`, s.FirmID, riya)
	picked := s.list(t, testkit.StaffEmail, "priority", "work.example").Contacts[0].ID
	s.want(t, 204, "", testkit.StaffEmail, "DELETE", "/v1/contacts/"+picked, nil)
	if got := s.list(t, testkit.StaffEmail, "priority", ""); names(got) != "Riya Hassan riya@hassan.example (follows Clio)" {
		t.Errorf("the priority contacts: %s", names(got))
	}
}
