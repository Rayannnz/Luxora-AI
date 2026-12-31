package rules

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"luxora/backend/internal/core"
)

// PersonKind says who a follow-up is addressed to.
type PersonKind string

const (
	PersonAttorney   PersonKind = "attorney"    // the other side's attorney
	PersonClient     PersonKind = "client"      // the client, or the contact person of a company
	PersonThirdParty PersonKind = "third_party" // for example a title company, lender or surveyor
)

// Person is who a follow-up task is about (section 6A, step 3).
type Person struct {
	Kind         PersonKind
	Name         string
	Organization string // the law firm, for an attorney
	Role         string // the role on the matter, as written in Clio
	ContactID    string // empty when the person comes from a custom field
	// Emails are the known addresses, lower case, best first. It can be empty.
	Emails []string
	Phone  string
	// AttorneyOffice is true for any attorney's office, a lender's attorney included.
	AttorneyOffice bool
}

// Key identifies the person within a matter, for grouping and for idempotency keys.
func (p Person) Key() string {
	if p.ContactID != "" {
		return "contact:" + p.ContactID
	}
	if name := phrase(p.Name); name != "" {
		return "name:" + name
	}
	return ""
}

// Salutation is the greeting line for this person.
func (p Person) Salutation() string { return Salutation(p.Name, p.AttorneyOffice) }

// Salutation returns "Dear Counsel," for an attorney's office, otherwise "Dear {Name},"
// (PRD FR-12). It is "" when there is no name, which ComposeEmail refuses.
func Salutation(name string, attorneyOffice bool) string {
	if attorneyOffice {
		return "Dear Counsel,"
	}
	if name = strings.TrimRight(oneLine(name), " ,"); name == "" {
		return ""
	}
	return "Dear " + name + ","
}

// "attorney for the seller" says the same as "seller attorney".
var attorneyFor = regexp.MustCompile(`\battorney (?:for|of) (?:the )?(buyer|seller|purchaser|borrower|lender|bank|client)\b`)

// IdentifyPerson works out from a task's name who must answer (section 6A, step 3). The name
// can give a role ("seller attorney", "client", "title company") or the name of a related
// contact. A name that points to nobody, to someone the matter does not list, or to more than
// one person returns a *ReviewError.
func IdentifyPerson(firm core.Firm, taskName string, matter core.Matter, contacts []core.Contact) (Person, error) {
	d := directory{firm: firm, matter: matter, contacts: contacts}
	known := d.phrases()
	for _, segment := range whoSegments(taskName, firm.FollowUpTaskRule) {
		found, mentioned := d.lookUp(segment, known)
		if !mentioned {
			continue
		}
		switch {
		case len(found) == 0:
			return Person{}, review("The task name mentions a person or role that the matter does not list.")
		case len(found) > 1:
			return Person{}, review("The task name could mean more than one person.")
		case found[0].Name == "":
			return Person{}, review("The contact for this task has no name in Clio.")
		}
		return found[0], nil
	}
	return Person{}, review("The task name does not say who must answer.")
}

// whoSegments returns the parts of a task name that can name the person, best first. After
// "with" or "from" only that part counts. The part after "re", "for", "on" and so on is the
// subject, not the person: "with client re: lender letter" is about the client.
func whoSegments(taskName, rule string) []string {
	text := attorneyFor.ReplaceAllString(strings.Join(words(taskName), " "), "$1 attorney")
	before, after := "", text
	if r := phrase(rule); hasPhrase(text, r) {
		before, after, _ = strings.Cut(" "+text+" ", " "+r+" ")
	}
	all := strings.Fields(before + " | " + after)
	if i := slices.IndexFunc(all, func(w string) bool { return w == "with" || w == "w" || w == "from" }); i >= 0 {
		return []string{untilSubject(all[i+1:])}
	}
	rest := strings.Fields(after)
	for len(rest) > 0 && (rest[0] == "|" || rest[0] == "to") {
		rest = rest[1:]
	}
	return []string{untilSubject(rest), untilSubject(strings.Fields(before))}
}

func untilSubject(w []string) string {
	if i := slices.IndexFunc(w, func(s string) bool {
		return slices.Contains([]string{"|", "re", "regarding", "about", "on", "for", "to"}, s)
	}); i >= 0 {
		w = w[:i]
	}
	return strings.Join(w, " ")
}

// directory looks people up on one matter.
type directory struct {
	firm     core.Firm
	matter   core.Matter
	contacts []core.Contact
}

// phrases maps each way a task name can mention someone to the people it could mean. An empty
// list is a role we understand but the matter does not fill.
func (d directory) phrases() map[string][]Person {
	known := map[string][]Person{}
	add := func(text string, people []Person) {
		p := phrase(text)
		if _, exists := known[p]; !exists && len(p) >= 3 {
			known[p] = people
		}
	}
	add("client", d.clients())
	titleCompany := d.withRoleOrField("title_company", false, "title company", "title agency")
	for _, s := range []string{"title company", "title co", "title agency"} {
		add(s, titleCompany)
	}
	lenderAttorney := d.withRoleOrField("lender_attorney", true, "lender attorney", "bank attorney")
	for _, s := range []string{"lender attorney", "bank attorney"} {
		add(s, lenderAttorney)
	}
	for _, role := range d.firm.AttorneyRoles {
		add(role, d.withRole(role))
	}
	for _, c := range d.contacts {
		add(c.Role, d.withRole(c.Role))
	}
	for _, c := range d.contacts {
		var same []Person
		for _, o := range d.contacts {
			if phrase(o.Name) == phrase(c.Name) {
				same = append(same, d.person(o)...)
			}
		}
		add(c.Name, same)
	}
	add(matterField(d.firm, d.matter, "law_firm_name"), d.attorneys())
	for _, people := range [][]Person{titleCompany, lenderAttorney} {
		for _, p := range people {
			add(p.Name, []Person{p})
		}
	}
	return known
}

// lookUp finds every person the segment mentions. Longer phrases are taken first and removed,
// so "lender attorney" is not also read as "lender".
func (d directory) lookUp(segment string, known map[string][]Person) (found []Person, mentioned bool) {
	keys := make([]string, 0, len(known))
	for k := range known {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b))
	})
	unfilled := false
	take := func(people []Person) {
		mentioned = true
		unfilled = unfilled || len(people) == 0
		for _, p := range people {
			if !slices.ContainsFunc(found, func(o Person) bool { return o.Key() == p.Key() }) {
				found = append(found, p)
			}
		}
	}
	for _, k := range keys {
		if hasPhrase(segment, k) {
			segment = strings.TrimSpace(strings.ReplaceAll(" "+segment+" ", " "+k+" ", " | "))
			take(known[k])
		}
	}
	// A bare "attorney" or "opposing counsel" means the other side's attorney. With any other
	// word in front, such as a side or a name we did not find, it is someone we do not know.
	rest := strings.Fields(strings.ReplaceAll(segment, "law firm", "attorney"))
	for i, w := range rest {
		if w != "attorney" {
			continue
		}
		if i == 0 || slices.Contains([]string{"|", "the", "opposing", "other", "side", "adverse"}, rest[i-1]) {
			take(d.attorneys())
		} else {
			take(nil)
		}
	}
	if unfilled {
		return nil, true
	}
	return found, mentioned
}

func (d directory) isAttorneyRole(role string) bool {
	return slices.ContainsFunc(d.firm.AttorneyRoles, func(r string) bool { return sameRole(r, role) })
}

func (d directory) withRole(role string) []Person {
	var out []Person
	for _, c := range d.contacts {
		if sameRole(c.Role, role) {
			out = append(out, d.person(c)...)
		}
	}
	return out
}

func (d directory) attorneys() []Person {
	var out []Person
	for _, c := range d.contacts {
		if d.isAttorneyRole(c.Role) {
			out = append(out, d.person(c)...)
		}
	}
	return out
}

// clients returns the client, or the Contact Person when the matter has one. Clio does not tell
// us here whether the client is a company; a firm records a Contact Person only when it is.
func (d directory) clients() []Person {
	var clients, contactPeople []Person
	for _, c := range d.contacts {
		if sameRole(c.Role, "contact person") {
			contactPeople = append(contactPeople, basicPerson(c, PersonClient))
		} else if c.IsClient {
			clients = append(clients, basicPerson(c, PersonClient))
		}
	}
	if len(contactPeople) > 0 {
		return contactPeople
	}
	return clients
}

// person turns a contact into the person to write to. It is a list because a company client
// can have several contact persons.
func (d directory) person(c core.Contact) []Person {
	// The same contact can be listed more than once, for example as the client and as "Buyer".
	attorney, client := false, false
	for _, o := range d.contacts {
		if o.ProviderID == c.ProviderID && phrase(o.Name) == phrase(c.Name) {
			attorney = attorney || d.isAttorneyRole(o.Role)
			client = client || o.IsClient
		}
	}
	switch {
	case attorney:
		p := basicPerson(c, PersonAttorney)
		p.AttorneyOffice = true
		if d.oneAttorney() {
			p.Organization = oneLine(matterField(d.firm, d.matter, "law_firm_name"))
			p.Emails = addressesIn(matterField(d.firm, d.matter, "law_firm_email"), c.Email)
			p.Phone = cmp.Or(oneLine(matterField(d.firm, d.matter, "law_firm_telephone")), p.Phone)
		}
		return []Person{p}
	case client:
		return d.clients()
	case sameRole(c.Role, "contact person"):
		return []Person{basicPerson(c, PersonClient)}
	}
	return []Person{basicPerson(c, PersonThirdParty)}
}

// oneAttorney guards the LAW FIRM fields: with two attorneys on a matter we cannot tell whose
// they are.
func (d directory) oneAttorney() bool {
	seen := map[string]bool{}
	for _, c := range d.contacts {
		if d.isAttorneyRole(c.Role) {
			seen[basicPerson(c, PersonAttorney).Key()] = true
		}
	}
	return len(seen) == 1
}

func basicPerson(c core.Contact, kind PersonKind) Person {
	return Person{
		Kind: kind, Name: oneLine(c.Name), Role: oneLine(c.Role), ContactID: c.ProviderID,
		Emails: addressesIn(c.Email), Phone: oneLine(c.Phone),
		AttorneyOffice: hasPhrase(phrase(c.Role), "attorney"),
	}
}

// withRoleOrField finds a third party by its contact role, or else in a matter field such as
// TITLE COMPANY, whose free text can hold a name, an address and a telephone number.
func (d directory) withRoleOrField(key string, attorneyOffice bool, roles ...string) []Person {
	var out []Person
	for _, role := range roles {
		out = append(out, d.withRole(role)...)
	}
	if len(out) > 0 {
		return out
	}
	value := matterField(d.firm, d.matter, key)
	name := phonePattern.ReplaceAllString(emailPattern.ReplaceAllString(value, "\n"), "\n")
	for _, line := range strings.FieldsFunc(name, func(r rune) bool { return r == '\n' || r == ';' || r == '|' }) {
		// A line of signs alone, such as a dash where the name would be, names nobody: Key would be
		// empty, and no greeting and no call task can use it.
		if line = strings.Trim(oneLine(line), " ,-()<>:"); phrase(line) != "" {
			return []Person{{
				Kind: PersonThirdParty, Name: line, Emails: addressesIn(value),
				Phone: oneLine(phonePattern.FindString(value)), AttorneyOffice: attorneyOffice,
			}}
		}
	}
	return nil
}
