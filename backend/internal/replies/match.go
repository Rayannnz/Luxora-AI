package replies

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

const slotWait = notYet(15 * time.Second)

// found is the matter of the message, and the task when the message is about exactly one.
type found struct {
	matter     store.KnownMatter
	task       *core.Task
	taskID     string // ours
	due        core.DueStatus
	fields     []core.CustomField // the ones the AI was given
	method     string
	confidence float64
	evidence   []string
	settledBy  string
	// clientNamed is true when the email names a client of the matter (rules.Match.ClientNamed).
	clientNamed bool
}

func (f *found) settled(emailMessageID string) *store.EmailMatch {
	return &store.EmailMatch{EmailMessageID: emailMessageID, MatterID: f.matter.ID, TaskID: f.taskID, Method: f.method,
		Confidence: f.confidence, Evidence: f.evidence, Settled: f.settledBy}
}

// match finds the matter of the message (Workflow A, step 6). It returns an outcome instead when
// there is none or when a person must choose.
func (r *reply) match(thread core.Thread, incoming core.Message) (*found, *outcome, error) {
	if r.chosen != nil {
		i := slices.IndexFunc(r.matters, func(m store.KnownMatter) bool { return m.ID == r.chosen.MatterID })
		if i < 0 {
			return nil, nil, settingError("The chosen matter is no longer in our copy of Clio.")
		}
		f := &found{matter: r.matters[i], method: r.chosen.Method, confidence: r.chosen.Confidence,
			evidence: r.chosen.Evidence, settledBy: store.MatchChosen}
		for clioID, id := range f.matter.TaskIDs {
			if id == r.chosen.TaskID {
				f.setTask(clioID)
			}
		}
		return f, nil, nil
	}

	candidates := make([]rules.MatchCandidate, len(r.matters))
	for i, m := range r.matters {
		candidates[i] = m.MatchCandidate
	}
	threadMatters := r.threadMatters
	if threadMatters[r.threadID] == "" && r.holds(r.followUpMatter, incoming.From) {
		// No email was matched in this conversation yet, but the firm follows up on a matter
		// in it, and the sender is someone Clio holds for that matter.
		threadMatters = map[string]string{r.threadID: r.followUpMatter}
	}
	matches := rules.MatchEmail(r.firm, incoming, candidates, threadMatters)
	// ponytail: PRD FR-05 speaks of a firm-approved threshold, but there is no such setting yet.
	decision := rules.DecideMatch(matches, 0)
	if decision.Accepted {
		return r.found(decision.Match), nil, nil
	}
	reason := decision.Reason
	if len(matches) == 0 {
		// The message took the place of the unanswered ones before it, so what they say about
		// the matter must not be lost with them.
		for _, m := range slices.Backward(r.unanswered(thread)) {
			if matches = rules.MatchEmail(r.firm, m, candidates, nil); len(matches) > 0 {
				reason = "This email does not name a matter, but an earlier unanswered one in the conversation does. A person must choose."
				break
			}
		}
	}
	if len(matches) == 0 {
		return nil, &outcome{status: "skipped"}, nil // most mail has nothing to do with a matter
	}
	kind, title := "unclear_match", "Choose the matter an email belongs to"
	if !reliable(incoming) {
		// Choosing a matter would change nothing: such an email is never answered automatically.
		// One item says so, with the matters it may belong to.
		kind, title = "manual", "An email that could not be relied on was not answered"
		reason = "The sender of this email could not be verified, so no answer was drafted. Check who wrote it."
		if incoming.SenderAuthenticated {
			reason = "The text of this email could not be read reliably, so no answer was drafted. Read it in Gmail."
		}
	}
	item := r.item(kind, "match", title, reason)
	item.GmailLabel = core.LabelEmailReplies
	for _, m := range matches {
		f := r.found(m)
		c := core.ReviewCandidate{ID: f.matter.ID, Matter: matterLabel(f.matter.Matter), Confidence: m.Confidence,
			Evidence: strings.Join(m.Evidence, " "), MatterID: f.matter.ID, TaskID: f.taskID}
		if f.task != nil {
			c.Task = oneLine(f.task.Name)
		}
		item.Payload.Candidates = append(item.Payload.Candidates, c)
	}
	return nil, &outcome{status: "needs_review", note: "It is unclear which matter an incoming email belongs to.",
		detail: map[string]any{"candidates": len(matches)}, review: item}, nil
}

func (r *reply) found(m rules.Match) *found {
	i := slices.IndexFunc(r.matters, func(k store.KnownMatter) bool { return k.Matter.ProviderID == m.MatterID })
	f := &found{matter: r.matters[i], method: string(m.Method), confidence: m.Confidence, evidence: m.Evidence, settledBy: store.MatchAccepted,
		clientNamed: m.ClientNamed}
	f.setTask(m.TaskID)
	return f
}

func (f *found) setTask(clioID string) {
	for _, t := range f.matter.Tasks {
		if t.ProviderID == clioID {
			f.task, f.taskID = &t, f.matter.TaskIDs[clioID]
		}
	}
}

// greeting returns the line that opens the answer (PRD FR-12), or "" when there is no name for
// it. known is true when Clio ties the sender's address to the matter.
func (r *reply) greeting(f *found, from core.Address) (salutation string, known bool) {
	name, attorney := "", false
	// The office of the other side's attorney: the matter's own field, and its attorneys.
	office := strings.FieldsFunc(strings.ToLower(r.field(f.matter.Matter, "law_firm_email")), func(c rune) bool {
		return strings.ContainsRune(" \t\r\n,;<>()", c)
	})
	for _, c := range f.matter.Contacts {
		email := strings.ToLower(strings.TrimSpace(c.Email))
		if r.isAttorney(c.Role) {
			office = append(office, email)
		}
		if email != "" && email == strings.ToLower(strings.TrimSpace(from.Email)) {
			name, known = cmp.Or(name, c.Name), true
			attorney = attorney || r.isAttorney(c.Role)
		}
	}
	if sender := strings.ToLower(strings.TrimSpace(from.Email)); !known && slices.Contains(office, sender) {
		attorney, known = true, true // the address Clio holds for the attorney's office
	} else if !known && rules.IsPersonAddress(rules.Person{Emails: office}, from.Email) {
		// The mail domain of the attorney's office earns the greeting, not the trust. Clio
		// does not hold this address, so a person looks at the draft.
		attorney = true
	}
	if name = oneLine(name); name == "" {
		// The sender's own name for themselves, unless it is plainly not a name.
		if name = oneLine(from.Name); len(name) > 60 || strings.ContainsAny(name, "@<>/:") {
			name = ""
		}
	}
	return rules.Salutation(name, attorney), known
}

// holds reports whether Clio holds the sender's address for a matter: as a related contact, or
// in the matter's law-firm email field. matterID is Clio's.
func (r *reply) holds(matterID string, from core.Address) bool {
	sender := strings.ToLower(strings.TrimSpace(from.Email))
	i := slices.IndexFunc(r.matters, func(m store.KnownMatter) bool { return m.Matter.ProviderID == matterID })
	if matterID == "" || sender == "" || i < 0 {
		return false
	}
	m := r.matters[i]
	if slices.ContainsFunc(m.Contacts, func(c core.Contact) bool { return strings.ToLower(strings.TrimSpace(c.Email)) == sender }) {
		return true
	}
	return slices.Contains(strings.FieldsFunc(strings.ToLower(r.field(m.Matter, "law_firm_email")), func(c rune) bool {
		return strings.ContainsRune(" \t\r\n,;<>()", c)
	}), sender)
}

func (r *reply) isAttorney(role string) bool {
	role = strings.ToLower(oneLine(role))
	return attorneyWord.MatchString(role) ||
		slices.ContainsFunc(r.firm.AttorneyRoles, func(a string) bool { return role != "" && strings.ToLower(oneLine(a)) == role })
}

var attorneyWord = regexp.MustCompile(`\b(attorney|counsel|lawyer)s?\b`)

// fieldTopics says which words in an email make a matter field relevant to it (PRD FR-04). The
// other fields are never sent: special instructions hold staff's notes, DEAD and BANK CLOSING
// are for the firm only, and the AI may not write an email address.
var fieldTopics = []struct {
	key   string
	words *regexp.Regexp
}{
	{"law_firm_name", regexp.MustCompile(`(?i)\b(attorneys?|counsel|lawyers?|law firm)\b`)},
	{"law_firm_telephone", regexp.MustCompile(`(?i)\b(tele)?phone\b|\bcall\b`)},
	{"title_company", regexp.MustCompile(`(?i)\btitle\b`)},
	{"lender_attorney", regexp.MustCompile(`(?i)\b(lender|bank|loan|mortgage)('s)?\b`)},
}

func (r *reply) relevantFields(matter core.Matter, incoming core.Message) []core.CustomField {
	var out []core.CustomField
	private := strings.TrimSpace(r.firm.CustomFieldNames["special_instructions"])
	for _, topic := range fieldTopics {
		name := strings.TrimSpace(r.firm.CustomFieldNames[topic.key])
		if name == "" || strings.EqualFold(name, private) || !topic.words.MatchString(incoming.Subject+"\n"+incoming.Body) {
			continue
		}
		for _, field := range matter.CustomFields {
			if strings.EqualFold(strings.TrimSpace(field.Name), name) && strings.TrimSpace(field.Value) != "" {
				out = append(out, field)
				break
			}
		}
	}
	return out
}

func (r *reply) field(matter core.Matter, key string) string {
	name := r.firm.CustomFieldNames[key]
	if strings.TrimSpace(name) == "" {
		return ""
	}
	value, _ := matter.Field(name)
	return value
}
