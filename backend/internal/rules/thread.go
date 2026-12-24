package rules

import (
	"slices"
	"time"

	"luxora/backend/internal/core"
)

// isFirm reports whether an address is exactly one of the firm's known addresses: its connected
// mailboxes and its users. Nothing is guessed from the domain. That is enough to tell whether a
// recipient is internal. It says nothing about who sent a message, because anyone can write any
// From address: use senderOf for that.
func isFirm(a core.Address, firmAddresses []string) bool {
	address := normalAddress(a.Email)
	return address != "" && slices.ContainsFunc(firmAddresses, func(m string) bool { return normalAddress(m) == address })
}

type sender int

const (
	senderOutside    sender = iota
	senderFirm              // proven to be the firm
	senderUnverified        // From claims the firm's address or domain, with no proof
)

// senderOf tells whether the firm sent a message. The proof is Gmail's SENT label, which only
// Gmail applies, or a known firm address in From that Gmail authenticated. The firm's domain is
// never proof: an authenticated stranger there is outside, and an unauthenticated one is a
// claim to be the firm that we cannot trust.
func senderOf(m core.Message, firmAddresses []string) sender {
	switch {
	case slices.Contains(m.LabelIDs, "SENT"):
		return senderFirm
	case isFirm(m.From, firmAddresses) && m.SenderAuthenticated:
		return senderFirm
	case isFirm(m.From, firmAddresses), !m.SenderAuthenticated && sameOffice(normalAddress(m.From.Email), firmAddresses):
		return senderUnverified
	}
	return senderOutside
}

// noAddresses reports whether the list holds no address at all.
func noAddresses(firmAddresses []string) bool {
	return !slices.ContainsFunc(firmAddresses, func(a string) bool { return normalAddress(a) != "" })
}

// checkSenders returns a *ReviewError when we cannot tell which messages are the firm's.
func checkSenders(thread core.Thread, firmAddresses []string) error {
	if noAddresses(firmAddresses) {
		return review("The firm's own email addresses are not set up.")
	}
	if hasUnverified(thread, firmAddresses) {
		return review(unverifiedReason)
	}
	return nil
}

const unverifiedReason = "A message in the conversation appears to come from the firm but could not be verified."

// hasUnverified reports whether a thread holds a message that claims to be from the firm
// without proof. Nothing may be decided from such a thread. Drafts are never counted anyway.
func hasUnverified(thread core.Thread, firmAddresses []string) bool {
	return slices.ContainsFunc(thread.Messages, func(m core.Message) bool {
		return !m.IsDraft && senderOf(m, firmAddresses) == senderUnverified
	})
}

// sentOutside reports whether the firm really sent this message to somebody outside. A draft
// was not sent, and a message only between colleagues asked nobody for anything.
func sentOutside(m core.Message, firmAddresses []string) bool {
	if m.IsDraft || senderOf(m, firmAddresses) != senderFirm {
		return false
	}
	recipients := slices.Concat(m.To, m.Cc)
	return len(recipients) == 0 ||
		slices.ContainsFunc(recipients, func(a core.Address) bool { return !isFirm(a, firmAddresses) })
}

// isFrom reports whether a message claims to come from the person or their office. It is proven
// only when SenderAuthenticated is also true. When we know no address for the person, any
// outside sender could be them, so every one counts.
func isFrom(m core.Message, person Person, firmAddresses []string) bool {
	if m.IsDraft || senderOf(m, firmAddresses) != senderOutside {
		return false
	}
	address := normalAddress(m.From.Email)
	return len(person.Emails) == 0 || slices.Contains(person.Emails, address) || sameOffice(address, person.Emails)
}

// reliable reports whether an outside message may be acted on: Gmail verified its sender, and
// its text is what a person would see.
func reliable(m core.Message) bool { return m.SenderAuthenticated && !m.BodyUncertain }

func inOrder(thread core.Thread) []core.Message {
	messages := slices.Clone(thread.Messages)
	slices.SortStableFunc(messages, func(a, b core.Message) int { return a.SentAt.Compare(b.SentAt) })
	return messages
}

// ChooseThread returns the one conversation to follow up in (section 6A, step 4). No thread,
// several threads, a thread in which the firm never wrote to anyone outside, or one with an
// unverified message in the firm's name returns a *ReviewError. Here and below, firmAddresses are
// the firm's connected mailboxes and its users' addresses. Without any, every function that takes
// them returns a *ReviewError.
func ChooseThread(candidates []core.Thread, firmAddresses []string) (core.Thread, error) {
	if err := checkSenders(core.Thread{}, firmAddresses); err != nil {
		return core.Thread{}, err
	}
	seen := map[string]bool{}
	for _, t := range candidates {
		seen[t.ID] = true
	}
	switch {
	case len(seen) == 0:
		return core.Thread{}, review("No email conversation was found for this follow-up.")
	case len(seen) > 1:
		return core.Thread{}, review("More than one email conversation could be the right one.")
	}
	if err := checkSenders(candidates[0], firmAddresses); err != nil {
		return core.Thread{}, err
	}
	if !slices.ContainsFunc(candidates[0].Messages, func(m core.Message) bool { return sentOutside(m, firmAddresses) }) {
		return core.Thread{}, review("The firm has not sent a message in the email conversation that was found.")
	}
	return candidates[0], nil
}

// Response is what arrived after the firm's last message. FromPerson and FromOthers hold only
// messages with an authenticated sender and text that could be read as a person sees it, so a
// judgement on them rests on a real sender and real text.
type Response struct {
	// LastSent is the firm's last message to someone outside. A reminder replies to it and
	// goes to the same recipients.
	LastSent core.Message
	// FromPerson are the later messages from the person or their office, oldest first. Whether
	// one is about the outstanding items is judged by the caller.
	FromPerson []core.Message
	// FromOthers are later messages from other outside senders. One can still be an answer, for
	// example an assistant writing from a private address, so have them judged too.
	FromOthers []core.Message
	// Unverified are later outside messages that cannot be relied on: Gmail did not authenticate
	// the sender, or the message has BodyUncertain. Do not have them judged: while there is one, Decide holds everything for staff.
	// The firm's next message after it clears it.
	Unverified []core.Message
}

// FindResponse finds the firm's last sent message and every message that arrived after it
// (section 6A, step 5). A thread without a sent message from the firm, or with an unverified
// message in the firm's name, returns a *ReviewError: LastSent decides who a reminder goes to,
// so a forged message must never become it.
func FindResponse(thread core.Thread, person Person, firmAddresses []string) (Response, error) {
	if err := checkSenders(thread, firmAddresses); err != nil {
		return Response{}, err
	}
	messages := inOrder(thread)
	last := -1
	for i, m := range messages {
		if sentOutside(m, firmAddresses) {
			last = i
		}
	}
	if last < 0 {
		return Response{}, review("The firm has not sent a message in this email conversation.")
	}
	r := Response{LastSent: messages[last]}
	for _, m := range messages[last+1:] {
		switch {
		case m.IsDraft || senderOf(m, firmAddresses) != senderOutside:
		case !reliable(m):
			r.Unverified = append(r.Unverified, m)
		case isFrom(m, person, firmAddresses):
			r.FromPerson = append(r.FromPerson, m)
		default:
			r.FromOthers = append(r.FromOthers, m)
		}
	}
	return r, nil
}

// EngagementStatus is the answer to "did staff already contact this person today?".
type EngagementStatus string

const (
	EngagementUnknown EngagementStatus = "" // could not be checked: do not remind
	EngagementNone    EngagementStatus = "none"
	EngagementFound   EngagementStatus = "found"
)

// Engagement is the result of CheckEngagement. The zero value means "could not be checked".
type Engagement struct {
	Status   EngagementStatus
	Evidence string // one sentence for the daily report
}

// EngagementInput is everything CheckEngagement looks at. Leave a source nil, or NotesRead
// false, when it could not be read.
type EngagementInput struct {
	Today    core.Date // in the firm's timezone
	Location *time.Location
	// FirmAddresses are the firm's connected mailboxes and its users' addresses.
	FirmAddresses []string
	Thread        *core.Thread
	Notes         []core.Note
	NotesRead     bool
	Tasks         []core.Task // every task of the group
	Matter        *core.Matter
}

// CheckEngagement looks for a sign that staff dealt with the person today: a message sent in
// the thread, a matter note, or today's date in a task description or the SPECIAL INSTRUCTIONS
// field (section 6A, step 6). One sign is enough. With no sign, every source must have been
// read, and every message in the firm's name verified, otherwise the status is EngagementUnknown.
func CheckEngagement(firm core.Firm, in EngagementInput) Engagement {
	found := func(evidence string) Engagement { return Engagement{EngagementFound, evidence} }

	if in.Thread != nil && in.Location != nil {
		for _, m := range in.Thread.Messages {
			if !m.IsDraft && senderOf(m, in.FirmAddresses) == senderFirm && core.On(m.SentAt, in.Location) == in.Today {
				return found("A message was sent in the thread today at " + m.SentAt.In(in.Location).Format("3:04 PM") + ".")
			}
		}
	}
	for _, n := range in.Notes {
		if n.Date == in.Today || n.Date.IsZero() && in.Location != nil && core.On(n.CreatedAt, in.Location) == in.Today {
			return found("A matter note is dated today.")
		}
	}
	for _, t := range in.Tasks {
		if slices.Contains(DatesIn(t.Description, in.Today), in.Today) {
			return found("Today's date is written in the task description.")
		}
	}
	if in.Matter != nil && slices.Contains(DatesIn(matterField(firm, *in.Matter, "special_instructions"), in.Today), in.Today) {
		return found("Today's date is written in the special instructions field.")
	}
	if in.Today.IsZero() || in.Location == nil || noAddresses(in.FirmAddresses) || in.Thread == nil || !in.NotesRead ||
		len(in.Tasks) == 0 || in.Matter == nil {
		return Engagement{EngagementUnknown, "Staff engagement today could not be checked."}
	}
	if hasUnverified(*in.Thread, in.FirmAddresses) {
		return Engagement{EngagementUnknown, unverifiedReason + " Staff engagement today could not be checked."}
	}
	return Engagement{EngagementNone, "No sign of staff engagement today."}
}

// ReminderHistory is what the firm has already asked in a thread.
type ReminderHistory struct {
	OriginalRequest core.Date // the date of the firm's first message to someone outside
	// RoundStarted is the date the current round began, for CallTaskKey: the original request,
	// or, once the person has replied, the firm's first message after the last reply. It is zero
	// when the firm has not written since that reply.
	RoundStarted core.Date
	Days         []core.Date // the reminder days since the last reply, oldest first
}

// CountReminderDays returns the distinct firm-timezone dates, after the original request, on
// which the firm really sent a message with no reply since (section 6A, step 7). Drafts and
// messages between colleagues do not count.
//
// notResponses are ids of messages from the person that were judged not to be about the
// outstanding items, such as an out-of-office answer. Without them each such message would
// restart the count, and the third reminder day would never come. Pass the same ids on every
// run: they also decide RoundStarted.
//
// An outside message with an unauthenticated sender or BodyUncertain is ignored, so a forged one cannot restart the
// count. An unverified message in the firm's name returns a *ReviewError.
func CountReminderDays(thread core.Thread, person Person, firmAddresses []string, loc *time.Location, notResponses []string) (ReminderHistory, error) {
	var h ReminderHistory
	if err := checkSenders(thread, firmAddresses); err != nil {
		return h, err
	}
	for _, m := range inOrder(thread) {
		switch {
		case sentOutside(m, firmAddresses):
			if m.SentAt.IsZero() {
				return ReminderHistory{}, review("A sent message in the email conversation has no date.")
			}
			day := core.On(m.SentAt, loc)
			if h.RoundStarted.IsZero() {
				h.RoundStarted = day
			}
			if h.OriginalRequest.IsZero() {
				h.OriginalRequest = day
			} else if day.After(h.OriginalRequest) && !slices.Contains(h.Days, day) {
				h.Days = append(h.Days, day)
			}
		case reliable(m) && isFrom(m, person, firmAddresses) && !slices.Contains(notResponses, m.ID):
			h.Days, h.RoundStarted = nil, core.Date{}
		}
	}
	if h.OriginalRequest.IsZero() {
		return h, review("The firm has not sent a message in this email conversation.")
	}
	return h, nil
}

// DateDifference lists where the staff's own log and the thread disagree.
type DateDifference struct {
	OnlyLogged  []core.Date // written by staff, but no message was sent that day
	OnlyCounted []core.Date // a message was sent, but staff did not write the date
}

// Any reports whether there is a difference to report.
func (d DateDifference) Any() bool { return len(d.OnlyLogged)+len(d.OnlyCounted) > 0 }

// CompareLoggedDates compares the counted reminder days with the dates staff wrote in a task
// description, as returned by DatesIn (section 6A, step 7). Logged dates up to the original
// request and after today are not reminders, so they are ignored. The counted days are the ones
// that decide; the difference is only reported.
func CompareLoggedDates(h ReminderHistory, logged []core.Date, today core.Date) DateDifference {
	var d DateDifference
	for _, l := range logged {
		if l.After(h.OriginalRequest) && !l.After(today) && !slices.Contains(h.Days, l) {
			d.OnlyLogged = append(d.OnlyLogged, l)
		}
	}
	for _, c := range h.Days {
		if !slices.Contains(logged, c) {
			d.OnlyCounted = append(d.OnlyCounted, c)
		}
	}
	return d
}
