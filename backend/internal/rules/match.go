package rules

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"luxora/backend/internal/core"
)

// How much each kind of evidence is worth on its own. Evidence for one matter adds up as
// independent chances.
//
// Anyone can write any From address or quote a matter number, so only two things are strong by
// themselves: an existing thread mapping, and a known address that Gmail authenticated. A
// matter number adds to one of those for the same matter and is never strong without them. A
// matching domain is always weak, and so is everything about a message with BodyUncertain. Without strong evidence a match never passes maxWeak, and
// DecideMatch never accepts maxWeak or less, whatever threshold a firm sets.
const (
	scoreMapping           = 0.98
	scoreNumber            = 0.95
	scoreAddress           = 0.85
	scoreDomain            = 0.50
	scoreAddressUnverified = 0.50
	scoreDomainUnverified  = 0.20
	scoreClientName        = 0.50
	scoreTaskItem          = 0.30
	maxWeak                = 0.75
	maxConfidence          = 0.99

	// DefaultMatchThreshold is the confidence a match needs when the firm has not set one.
	DefaultMatchThreshold = 0.8
	// matchMargin is how far ahead of the second candidate the first must be.
	matchMargin = 0.1
)

// MatchMethod names the main kind of evidence behind a match. It does not say the evidence was
// verified; Confidence and Evidence do.
type MatchMethod string

const (
	MatchThreadMapping MatchMethod = "thread_mapping"
	MatchMatterNumber  MatchMethod = "matter_number"
	MatchSenderAddress MatchMethod = "sender_address"
	MatchSenderDomain  MatchMethod = "sender_domain"
	MatchClientName    MatchMethod = "client_name"
	MatchTaskItem      MatchMethod = "task_item"
)

// MatchCandidate is a matter an incoming email could belong to.
type MatchCandidate struct {
	Matter   core.Matter
	Tasks    []core.Task
	Contacts []core.Contact
}

// Match is one matter with the evidence that ties an email to it.
type Match struct {
	MatterID   string
	TaskID     string // set only when the email names what exactly one open task waits for
	Method     MatchMethod
	Confidence float64  // 0 to 1
	Evidence   []string // sentences for staff, most telling first
	// ClientNamed is true when the email names a client of this matter.
	ClientNamed bool
}

// MatchEmail scores the candidate matters for an incoming email, strongest first (PRD FR-05).
// threadMatters maps a Gmail thread id to the matter it is already known to belong to. Matters
// without any evidence are left out. A sender counts fully only when
// message.SenderAuthenticated is true, and with message.BodyUncertain every match is weak. Pass the result to DecideMatch; never take the first one.
func MatchEmail(firm core.Firm, message core.Message, candidates []MatchCandidate, threadMatters map[string]string) []Match {
	sender := normalAddress(message.From.Email)
	text := phrase(message.Subject + "\n" + message.Body)
	var out []Match
	seen := map[string]bool{}
	for _, c := range candidates {
		id := c.Matter.ProviderID
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		m := Match{MatterID: id}
		miss, strong := 1.0, false
		add := func(score float64, method MatchMethod, evidence string) {
			miss *= 1 - score
			m.Method = cmp.Or(m.Method, method) // evidence is added most telling first
			m.Evidence = append(m.Evidence, evidence)
		}

		if message.ThreadID != "" && threadMatters[message.ThreadID] == id {
			strong = true
			add(scoreMapping, MatchThreadMapping, "This conversation is already linked to the matter.")
		}
		number := strings.TrimSpace(c.Matter.DisplayNumber)
		if hasIdentifier(message.Subject, number) {
			add(scoreNumber, MatchMatterNumber, fmt.Sprintf("The subject contains the matter number %s.", oneLine(number)))
		} else if hasIdentifier(message.Body, number) {
			add(scoreNumber, MatchMatterNumber, fmt.Sprintf("The email text contains the matter number %s.", oneLine(number)))
		}

		addSender := func(verified, unverified float64, method MatchMethod, evidence string) {
			if message.SenderAuthenticated {
				add(verified, method, evidence+".")
			} else {
				add(unverified, method, evidence+", but the sender could not be verified.")
			}
		}
		addresses := addressesIn(matterField(firm, c.Matter, "law_firm_email"))
		if sender != "" && slices.Contains(addresses, sender) {
			addSender(scoreAddress, scoreAddressUnverified, MatchSenderAddress, "The sender's address is the law firm email on the matter")
			strong = strong || message.SenderAuthenticated
		} else if i := slices.IndexFunc(c.Contacts, func(o core.Contact) bool {
			return sender != "" && normalAddress(o.Email) == sender
		}); i >= 0 {
			addSender(scoreAddress, scoreAddressUnverified, MatchSenderAddress,
				fmt.Sprintf("The sender's address belongs to %s, a contact on the matter", oneLine(c.Contacts[i].Name)))
			strong = strong || message.SenderAuthenticated
		} else {
			for _, o := range c.Contacts {
				addresses = append(addresses, normalAddress(o.Email))
			}
			if sameOffice(sender, addresses) {
				addSender(scoreDomain, scoreDomainUnverified, MatchSenderDomain, "The sender's email domain matches a contact on the matter")
			}
		}

		if slices.ContainsFunc(c.Contacts, func(o core.Contact) bool {
			name := phrase(o.Name)
			return o.IsClient && strings.Contains(name, " ") && hasPhrase(text, name)
		}) {
			add(scoreClientName, MatchClientName, "The email names the client.")
			m.ClientNamed = true
		}
		var named []string
		for _, t := range c.Tasks {
			item := phrase(TaskReason(t))
			if !t.Complete && strings.Contains(item, " ") && hasPhrase(text, item) {
				named = append(named, t.ProviderID)
			}
		}
		if len(named) > 0 {
			add(scoreTaskItem, MatchTaskItem, "The email mentions what an open task on the matter is waiting for.")
			if len(named) == 1 {
				m.TaskID = named[0]
			}
		}

		if len(m.Evidence) == 0 {
			continue
		}
		if message.BodyUncertain {
			strong = false
			m.Evidence = append(m.Evidence, "The message's text could not be read reliably, so a person must confirm the matter.")
		}
		if strong && !message.SenderAuthenticated {
			// A conversation linked to a matter says nothing about a message whose sender is
			// not proven: anyone who has one message of it can write into it.
			strong = false
			m.Evidence = append(m.Evidence, "The sender could not be verified, so a person must confirm the matter.")
		}
		limit := maxConfidence
		if !strong {
			limit = maxWeak
		}
		m.Confidence = math.Round(min(1-miss, limit)*1000) / 1000
		out = append(out, m)
	}
	sortMatches(out)
	return out
}

func sortMatches(m []Match) {
	slices.SortStableFunc(m, func(a, b Match) int {
		return cmp.Or(cmp.Compare(b.Confidence, a.Confidence), cmp.Compare(a.MatterID, b.MatterID))
	})
}

// hasIdentifier finds a matter number standing on its own, in any case: "2026-0412" is not
// inside "2026-04123" or "2026-0412-B". A number too short to be distinctive never matches.
func hasIdentifier(text, id string) bool {
	text, id = strings.ToLower(text), strings.ToLower(id)
	if len(id) < 5 || !strings.ContainsFunc(id, unicode.IsDigit) {
		return false
	}
	part := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for from := 0; ; {
		i := strings.Index(text[from:], id)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(id)
		before, n := utf8.DecodeLastRuneInString(text[:start])
		if before == '-' {
			before, _ = utf8.DecodeLastRuneInString(text[:start-n])
		}
		after, n := utf8.DecodeRuneInString(text[end:])
		if after == '-' {
			after, _ = utf8.DecodeRuneInString(text[end+n:])
		}
		if !part(before) && !part(after) {
			return true
		}
		from = end
	}
}

// MatchDecision says whether an email can be placed without a person.
type MatchDecision struct {
	Accepted bool
	Match    Match  // set only when Accepted
	Reason   string // why it was accepted, or why a person must choose
}

// DecideMatch accepts the strongest match only when it reaches the threshold and nothing puts
// it in doubt (PRD FR-05). Otherwise the email is ambiguous and needs a person. A threshold of
// zero or less means DefaultMatchThreshold, and no threshold is low enough to accept weak
// evidence.
//
// Two kinds of evidence name one matter and no other: the conversation it is linked to, and
// its own number. When the strongest match rests on one of them, matters that merely share
// the sender or the subject do not put it in doubt: an attorney is on many matters, and they
// often wait for the same document. Another matter that is named always does: by its number,
// by a conversation linked to it, or by its client's name in the email. Without such evidence
// the strongest match must be clearly ahead of the second.
func DecideMatch(matches []Match, threshold float64) MatchDecision {
	if !(threshold > 0) {
		threshold = DefaultMatchThreshold
	}
	if len(matches) == 0 {
		return MatchDecision{Reason: "No matter fits this email."}
	}
	sorted := slices.Clone(matches)
	sortMatches(sorted)
	if sorted[0].Confidence < threshold || sorted[0].Confidence <= maxWeak {
		return MatchDecision{Reason: "The best match is not certain enough. A person must choose."}
	}
	names := func(m Match) bool { return m.Method == MatchThreadMapping || m.Method == MatchMatterNumber }
	if slices.ContainsFunc(sorted[1:], func(m Match) bool { return names(m) || m.ClientNamed }) ||
		!names(sorted[0]) && len(sorted) > 1 && sorted[0].Confidence-sorted[1].Confidence < matchMargin {
		return MatchDecision{Reason: "More than one matter fits this email. A person must choose."}
	}
	return MatchDecision{Accepted: true, Match: sorted[0], Reason: "One matter clearly fits this email."}
}
