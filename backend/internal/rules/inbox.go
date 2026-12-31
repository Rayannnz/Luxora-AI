package rules

import (
	"slices"

	"luxora/backend/internal/core"
)

// Answering is what one conversation of a mailbox says about answering mail (PRD FR-18): the
// last email in it that the firm did not send, and what the firm did after it. It decides nothing
// and starts nothing. A person looks at what the screens list from it.
type Answering struct {
	// Incoming is the last email in the conversation that the firm did not send. HasIncoming is
	// false for a conversation of the firm's own mail only.
	Incoming    core.Message
	HasIncoming bool
	// Reply is the firm's last email in the conversation, wherever it stands in it. HasReply is
	// false when the firm never wrote in it.
	Reply    core.Message
	HasReply bool
	// Waiting is true while somebody else wrote last: the conversation waits for the firm.
	Waiting bool
	// Draft is true while a draft waits in the conversation. A draft answers nothing.
	Draft bool
}

// Unread reports whether Gmail still marks the last email from outside as unread.
func (a Answering) Unread() bool {
	return a.HasIncoming && slices.Contains(a.Incoming.LabelIDs, "UNREAD")
}

// ReadAnswering reads a conversation for Answering. An email is the firm's only on proof: Gmail's
// SENT label, or a known address of the firm that Gmail verified. An email that only claims to be
// the firm's counts as one from outside, so a forged answer can never make a waiting email look
// answered. Spam and trash are left out, as the mailbox check leaves them out.
func ReadAnswering(thread core.Thread, firmAddresses []string) Answering {
	var a Answering
	for _, m := range inOrder(thread) {
		switch {
		case m.IsDraft || slices.Contains(m.LabelIDs, "DRAFT"):
			a.Draft = true
		case slices.Contains(m.LabelIDs, "SPAM"), slices.Contains(m.LabelIDs, "TRASH"):
		case senderOf(m, firmAddresses) == senderFirm:
			a.Reply, a.HasReply, a.Waiting = m, true, false
		default:
			a.Incoming, a.HasIncoming, a.Waiting = m, true, true
		}
	}
	return a
}
