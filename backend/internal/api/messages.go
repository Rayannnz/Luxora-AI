package api

import (
	"strings"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// messageAnswer is one email of a conversation, as a screen shows it. Body is email text:
// untrusted, and shown as plain text only.
type messageAnswer struct {
	ID       string    `json:"id"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Cc       string    `json:"cc"`
	SentAt   time.Time `json:"sentAt"`
	Body     string    `json:"body"`
	FromFirm bool      `json:"fromFirm"`
	// Mailbox is the address of the firm's mailbox the message was read from.
	Mailbox string `json:"mailbox"`
	// SentBy says who sent one of the firm's own emails and how we know. It is null for mail
	// that arrived: whoever wrote that is in From, which proves nothing.
	SentBy *sentByAnswer `json:"sentBy"`
}

// sentByAnswer is rules.SentBy. how is "approved" (the system sent it after name approved),
// "automatic" (the system sent it by itself), "delegation" (Gmail names address as the
// delegate who sent it), "own_mailbox" (the mailbox is name's own account) or "unknown" (sent
// from address, the person is not known). name is empty when the person is no user of the firm.
type sentByAnswer struct {
	How     string `json:"how"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

// shown is one message of a mailbox's conversation as a screen shows it.
func shown(s store.Senders, m core.Message, firmAddresses []string) messageAnswer {
	out := messageAnswer{
		ID: m.ID, From: m.From.Email, To: emails(m.To), Cc: emails(m.Cc), SentAt: m.SentAt.UTC(), Body: m.Body,
		FromFirm: rules.SentByFirm(m, firmAddresses), Mailbox: s.Mailbox,
	}
	if by, ok := rules.Attribution(m, s.Mailbox, s.Staff, s.Ours[m.ID]); ok {
		out.SentBy = &sentByAnswer{How: by.How, Name: by.Name, Address: by.Address}
	}
	return out
}

func emails(addresses []core.Address) string {
	out := make([]string, len(addresses))
	for i, a := range addresses {
		out[i] = a.Email
	}
	return strings.Join(out, ", ")
}
