package rules

import (
	"errors"
	"slices"
	"strings"
	"time"

	"luxora/backend/internal/core"
)

// ThreadPerson is one address of a conversation. Names are left out: a name in a header is
// what somebody typed.
type ThreadPerson struct {
	Email string `json:"email"`
	Firm  bool   `json:"firm"` // one of the firm's own addresses
}

// ThreadSummary is what the firm keeps about a conversation of a matter: who is in it and
// when. Never what was said.
type ThreadSummary struct {
	Subject string
	People  []ThreadPerson // everyone in From, To and Cc, in the order they appear
	Senders []SentBy       // who of the firm sent in it, as Attribution names them, each once
	// MessageIDs are the Message-ID headers. The same conversation in another mailbox of the
	// firm has the same ones, whatever Gmail's own ids say there.
	MessageIDs  []string
	Messages    int // drafts are not counted
	First, Last time.Time
}

// Limits of a summary: a conversation can run for years.
const (
	maxPeople     = 50
	maxMessageIDs = 200
)

// Summarise reads a conversation of one mailbox into its summary. staff and ours are what
// Attribution needs: the firm's users, and the messages the system itself sent, by Gmail's id.
func Summarise(thread core.Thread, mailboxAddress string, firmAddresses []string, staff []Staff, ours map[string]*OwnSending) ThreadSummary {
	var s ThreadSummary
	// An address the firm itself sent from is the firm's own, whatever it is: Gmail lets a
	// mailbox send as an alias that no user of the firm has. Without this the alias counted as
	// somebody outside, and a person who starts one new conversation for the matter was offered
	// the firm's own alias as a recipient (seen with a real mailbox on 29 December 2026). The
	// proof is the message's: SentByFirm. It is looked for first, because the alias can appear
	// as a recipient of an earlier message.
	own := map[string]bool{}
	for _, m := range thread.Messages {
		if SentByFirm(m, firmAddresses) {
			own[normalAddress(m.From.Email)] = true
		}
	}
	seen := map[string]bool{}
	for _, m := range thread.Messages {
		if m.IsDraft {
			continue
		}
		if s.Messages == 0 {
			s.Subject, s.First = oneLine(m.Subject), m.SentAt
		}
		s.Messages++
		s.Last = m.SentAt
		if id := strings.Trim(strings.TrimSpace(m.MessageIDHeader), "<>"); id != "" && !slices.Contains(s.MessageIDs, id) {
			s.MessageIDs = append(s.MessageIDs, id)
		}
		for _, a := range append(append([]core.Address{m.From}, m.To...), m.Cc...) {
			email := normalAddress(a.Email)
			if email == "" || seen[email] || len(s.People) >= maxPeople {
				continue
			}
			seen[email] = true
			s.People = append(s.People, ThreadPerson{Email: email, Firm: isFirm(a, firmAddresses) || own[email]})
		}
		if by, ok := Attribution(m, mailboxAddress, staff, ours[m.ID]); ok && !slices.Contains(s.Senders, by) {
			s.Senders = append(s.Senders, by)
		}
	}
	if n := len(s.MessageIDs); n > maxMessageIDs {
		s.MessageIDs = s.MessageIDs[n-maxMessageIDs:]
	}
	if len(s.Subject) > 300 {
		s.Subject = strings.ToValidUTF8(s.Subject[:300], "")
	}
	return s
}

// Outside lists the addresses of the summary that are not the firm's.
func (s ThreadSummary) Outside() []string {
	var out []string
	for _, p := range s.People {
		if !p.Firm {
			out = append(out, p.Email)
		}
	}
	return out
}

// MatchFollowUp, MatchChosen and MatchNewConversation are how a conversation is a matter's
// besides the methods of MatchEmail: the firm follows up on the matter in it, a person said so,
// or a person began it for the matter from the product.
const (
	MatchFollowUp        MatchMethod = "follow_up"
	MatchChosen          MatchMethod = "chosen"
	MatchNewConversation MatchMethod = "new_conversation"
)

// LinkSent says which matter a conversation belongs to in which the firm itself wrote to
// somebody outside, when the rules can tell without a person. ok is false otherwise: such a
// conversation is then simply not listed under any matter.
//
// Two things settle it. The firm's own messages name exactly one matter by its number: in an
// arriving email a number proves little, because anyone can write it, but here the firm wrote
// it. Or the firm wrote to somebody Clio holds for one matter and no other: whom the firm
// wrote to is certain, because the message lies in its own mailbox, so each outside recipient
// stands where the sender of an arriving email stands in MatchEmail, and DecideMatch must
// accept the result. When two recipients point to two matters, nothing is linked.
func LinkSent(firm core.Firm, thread core.Thread, firmAddresses []string, candidates []MatchCandidate) (match Match, ok bool) {
	var asked core.Message
	var others []string
	for _, m := range thread.Messages {
		if !SentOutsideByFirm(m, firmAddresses) {
			continue
		}
		asked.Subject += m.Subject + "\n"
		asked.Body += m.Body + "\n"
		for _, a := range append(append([]core.Address{}, m.To...), m.Cc...) {
			if email := normalAddress(a.Email); email != "" && !isFirm(a, firmAddresses) && !slices.Contains(others, email) {
				others = append(others, email)
			}
		}
	}
	if len(others) == 0 {
		return Match{}, false
	}
	var numbered []Match
	for _, m := range MatchEmail(firm, asked, candidates, nil) {
		if m.Method == MatchMatterNumber {
			numbered = append(numbered, m)
		}
	}
	switch len(numbered) {
	case 0:
	case 1:
		numbered[0].Confidence = scoreNumber
		return numbered[0], true
	default:
		return Match{}, false
	}
	asked.SenderAuthenticated = true
	for _, other := range others {
		asked.From = core.Address{Email: other}
		decision := DecideMatch(MatchEmail(firm, asked, candidates, nil), 0)
		switch {
		case !decision.Accepted:
		case ok && decision.Match.MatterID != match.MatterID:
			return Match{}, false
		case !ok || decision.Match.Confidence > match.Confidence:
			match, ok = decision.Match, true
		}
	}
	return match, ok
}

// How much a matter's conversations look like one conversation that was split.
const (
	OverlapHigh   = "high"
	OverlapMedium = "medium"
	OverlapLow    = "low"
)

// recent is how close to now a conversation must have had a message to count as going on.
const recent = 30 * 24 * time.Hour

// MatterThread is one conversation of a matter, in one mailbox.
type MatterThread struct {
	MailboxID string
	ThreadSummary
}

// Conversations groups the conversations of one matter: the same conversation seen from two
// mailboxes of the firm is one. Each group holds indexes into threads, in their order.
func Conversations(threads []MatterThread) [][]int {
	group := make([]int, len(threads))
	for i := range threads {
		group[i] = i
		for j := 0; j < i; j++ {
			if slices.ContainsFunc(threads[i].MessageIDs, func(id string) bool { return slices.Contains(threads[j].MessageIDs, id) }) {
				// Everything that was with i's group so far goes to j's.
				from, to := group[i], group[j]
				for k := 0; k <= i; k++ {
					if group[k] == from {
						group[k] = to
					}
				}
			}
		}
	}
	var out [][]int
	at := map[int]int{}
	for i, g := range group {
		if _, ok := at[g]; !ok {
			at[g] = len(out)
			out = append(out, nil)
		}
		out[at[g]] = append(out[at[g]], i)
	}
	return out
}

// Overlap says how much the conversations of one matter look like one conversation that was
// split, and why, in a sentence for staff. It is what the Conversations screen sorts by.
//
//   - high: two conversations that are going on, with the same outside person, written from
//     different mailboxes or by different people of the firm. Two people may be telling one
//     person different things.
//   - medium: more than one conversation with the same outside person.
//   - low: the conversations are with different people, which is usually on purpose.
//
// A subject that looks alike is never a reason. Pass one MatterThread for each group of
// Conversations.
func Overlap(threads []MatterThread, now time.Time) (level, reason string) {
	level, reason = OverlapLow, "The conversations are with different people."
	for i := range threads {
		for j := 0; j < i; j++ {
			a, b := threads[i], threads[j]
			shared := ""
			for _, address := range a.Outside() {
				if slices.Contains(b.Outside(), address) {
					shared = address
					break
				}
			}
			if shared == "" {
				continue
			}
			goingOn := now.Sub(a.Last) <= recent && now.Sub(b.Last) <= recent
			sameHands := a.MailboxID == b.MailboxID && sameSenders(a.Senders, b.Senders)
			if goingOn && !sameHands {
				return OverlapHigh, "Two conversations that are going on with " + shared + " were written from different mailboxes or by different people of the firm."
			}
			level, reason = OverlapMedium, "More than one conversation with "+shared+"."
		}
	}
	return level, reason
}

// sameSenders reports whether the same people of the firm wrote in both. Senders that are not
// known say nothing: two "unknown" may be two people.
func sameSenders(a, b []SentBy) bool {
	known := func(list []SentBy) []string {
		out := []string{}
		for _, by := range list {
			if by.How == SentUnknown {
				return nil
			}
			out = append(out, by.How+" "+by.Address)
		}
		slices.Sort(out)
		return out
	}
	x, y := known(a), known(b)
	return x != nil && slices.Equal(x, y)
}

// NewConversationEmail builds the text of the email that begins one new conversation with the
// people of a matter's earlier conversations (PRD FR-17): what the person wrote, then
// "Regards,", the firm's sign-off line and the firm's footer, as in every email (ComposeEmail).
// The person's text is theirs: it is not checked as the model's sentences are.
func NewConversationEmail(firm core.Firm, text string) (string, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	switch {
	case text == "":
		return "", errors.New("rules: the email has no text")
	case strings.TrimSpace(firm.SignOffLine) == "":
		return "", errors.New("rules: the firm has no sign-off line")
	}
	body := text + "\n\nRegards,\n" + strings.TrimSpace(firm.SignOffLine)
	if firm.Footer != "" {
		body += "\n\n" + firm.Footer
	}
	return body, nil
}

// NewConversationKey allows one draft for each time a person asks for a new conversation of a
// matter. requested is the moment they asked, as it is saved with the request.
func NewConversationKey(firmID, matterID string, requested time.Time) (string, error) {
	return Key("new_conversation", map[string]string{"firm": firmID, "matter": matterID, "requested": requested.UTC().Format(time.RFC3339Nano)})
}
