package rules

import (
	"slices"

	"luxora/backend/internal/core"
)

// These three answer, for one message or one address, the questions the thread functions
// answer for a whole conversation. Use them where only one message is at hand, such as a
// screen that shows a conversation. Do not rebuild a conversation's logic from them: call
// FindResponse, CheckEngagement and CountReminderDays for that.

// SentByFirm reports whether the firm itself sent the message: it carries Gmail's SENT label,
// or its sender is verified and is exactly one of the firm's known addresses. A draft was not
// sent. It is false when the firm's addresses are not set up.
func SentByFirm(m core.Message, firmAddresses []string) bool {
	return !m.IsDraft && !noAddresses(firmAddresses) && senderOf(m, firmAddresses) == senderFirm
}

// SentOutsideByFirm reports whether the firm sent the message to somebody outside the firm.
// A message only between colleagues asked nobody outside for anything.
func SentOutsideByFirm(m core.Message, firmAddresses []string) bool {
	return !noAddresses(firmAddresses) && sentOutside(m, firmAddresses)
}

// IsPersonAddress reports whether an address is one of the person's known addresses, or is
// at their office's own domain. A person with no known address has none: the answer is then
// always false, because nothing ties any address to them.
func IsPersonAddress(person Person, address string) bool {
	address = normalAddress(address)
	return address != "" && (slices.Contains(person.Emails, address) || sameOffice(address, person.Emails))
}
