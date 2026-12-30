package rules

import (
	"slices"

	"luxora/backend/internal/core"
)

// How we know who sent one of the firm's own emails.
const (
	SentApproved   = "approved"    // the system sent it after this person approved it
	SentAutomatic  = "automatic"   // the system sent it by itself
	SentDelegation = "delegation"  // Gmail names this address as the delegate who sent it
	SentOwnMailbox = "own_mailbox" // the mailbox is this person's own account
	SentUnknown    = "unknown"     // from the firm's mailbox; no proof of the person
)

// Staff is one person of the firm, as the Users screen has them.
type Staff struct {
	Name  string
	Email string
}

// SentBy says who sent one of the firm's own emails, and how we know. Name is empty when the
// person is not known, or is not one of the firm's users. Address is the person's address,
// or for SentUnknown the address the email was sent from.
type SentBy struct {
	How     string `json:"how"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

// OwnSending is what the ledger holds about an email the system itself sent. ApprovedBy is
// empty when nobody approved it: the system sent it because every check passed.
type OwnSending struct {
	ApprovedBy Staff
}

// Attribution says who sent a message from one of the firm's connected mailboxes. ok is false
// for every other message: mail that arrived, and a draft. Whoever wrote that is in its From
// address, which proves nothing (see doc.go).
//
// It names a person only on proof, strongest first: the system's own ledger, Gmail's mark of a
// delegate, and a mailbox that is one user's own account. It never guesses from a name or a
// signature. With no proof the answer is SentUnknown: several people can use one mailbox, and
// Gmail then knows the account and not the person.
//
// mailboxAddress is the address of the mailbox the message was read from. ours is nil unless
// the system sent this message.
func Attribution(m core.Message, mailboxAddress string, staff []Staff, ours *OwnSending) (by SentBy, ok bool) {
	if m.IsDraft || !slices.Contains(m.LabelIDs, "SENT") {
		return SentBy{}, false
	}
	named := func(how, address string) SentBy {
		address = normalAddress(address)
		by := SentBy{How: how, Address: address}
		if i := slices.IndexFunc(staff, func(s Staff) bool { return address != "" && normalAddress(s.Email) == address }); i >= 0 {
			by.Name = staff[i].Name
		}
		return by
	}
	from, mailbox := normalAddress(m.From.Email), normalAddress(mailboxAddress)
	switch {
	case ours != nil && ours.ApprovedBy.Email != "":
		return SentBy{How: SentApproved, Name: ours.ApprovedBy.Name, Address: normalAddress(ours.ApprovedBy.Email)}, true
	case ours != nil:
		return SentBy{How: SentAutomatic}, true
	}
	// Gmail's own mark first. The Sender header says the same when it names somebody who is
	// neither the From address nor the mailbox itself: with "send mail as", Gmail writes the
	// mailbox's own address there, which names no other person.
	delegate := normalAddress(m.Delegate)
	if sender := normalAddress(m.Sender); delegate == "" && sender != "" && sender != from && sender != mailbox {
		delegate = sender
	}
	if delegate != "" && delegate != mailbox {
		return named(SentDelegation, delegate), true
	}
	if own := named(SentOwnMailbox, mailbox); own.Name != "" && from == mailbox {
		return own, true
	}
	return SentBy{How: SentUnknown, Address: from}, true
}
