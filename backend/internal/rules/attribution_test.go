package rules

import (
	"testing"

	"luxora/backend/internal/core"
)

func TestAttribution(t *testing.T) {
	const shared, sarah = "general@firm.example", "sarah.ahmed@firm.example"
	staff := []Staff{{Name: "Sarah Ahmed", Email: "Sarah.Ahmed@firm.example"}, {Name: "Omar Reid", Email: "omar.reid@firm.example"}}
	sent := func(change func(*core.Message)) core.Message {
		m := core.Message{From: core.Address{Email: shared}, LabelIDs: []string{"SENT"}}
		if change != nil {
			change(&m)
		}
		return m
	}
	for _, c := range []struct {
		name    string
		message core.Message
		mailbox string
		ours    *OwnSending
		want    SentBy
		ok      bool
	}{
		{"mail that arrived names nobody", core.Message{From: core.Address{Email: sarah}, LabelIDs: []string{"INBOX"}, Delegate: sarah}, shared, nil, SentBy{}, false},
		{"a draft was not sent", sent(func(m *core.Message) { m.IsDraft = true }), shared, nil, SentBy{}, false},
		{"approved in the review queue", sent(nil), shared, &OwnSending{ApprovedBy: staff[1]}, SentBy{SentApproved, "Omar Reid", "omar.reid@firm.example"}, true},
		{"sent by the system itself", sent(nil), shared, &OwnSending{}, SentBy{How: SentAutomatic}, true},
		// The ledger is the system's own record, so it wins over any header.
		{"the ledger wins over a header", sent(func(m *core.Message) { m.Delegate = sarah }), shared, &OwnSending{}, SentBy{How: SentAutomatic}, true},
		{"Gmail names a delegate who is a user", sent(func(m *core.Message) { m.Delegate = "SARAH.AHMED@firm.example" }), shared, nil, SentBy{SentDelegation, "Sarah Ahmed", sarah}, true},
		{"Gmail names a delegate who is no user", sent(func(m *core.Message) { m.Delegate = "temp@agency.example" }), shared, nil, SentBy{SentDelegation, "", "temp@agency.example"}, true},
		{"the Sender header names the delegate", sent(func(m *core.Message) { m.Sender = sarah }), shared, nil, SentBy{SentDelegation, "Sarah Ahmed", sarah}, true},
		// "Send mail as": From is the other address and Sender is the mailbox itself. No person is named.
		{"send-as names no person", sent(func(m *core.Message) { m.From.Email, m.Sender = "info@firm.example", shared }), shared, nil, SentBy{How: SentUnknown, Address: "info@firm.example"}, true},
		{"a Sender header that repeats From", sent(func(m *core.Message) { m.Sender = shared }), shared, nil, SentBy{How: SentUnknown, Address: shared}, true},
		{"a delegate header that names the mailbox itself", sent(func(m *core.Message) { m.Delegate = shared }), shared, nil, SentBy{How: SentUnknown, Address: shared}, true},
		{"the user's own mailbox", sent(func(m *core.Message) { m.From.Email = sarah }), sarah, nil, SentBy{SentOwnMailbox, "Sarah Ahmed", sarah}, true},
		// Another address sent from a user's own mailbox: the account is known, the person is not proven.
		{"an alias in a user's own mailbox", sent(func(m *core.Message) { m.From.Email = "info@firm.example" }), sarah, nil, SentBy{How: SentUnknown, Address: "info@firm.example"}, true},
		{"a shared mailbox with no trace", sent(nil), shared, nil, SentBy{How: SentUnknown, Address: shared}, true},
		// A name in the From header is what somebody typed. It is never taken for the person.
		{"a name in From is no proof", sent(func(m *core.Message) { m.From.Name = "Sarah Ahmed" }), shared, nil, SentBy{How: SentUnknown, Address: shared}, true},
	} {
		got, ok := Attribution(c.message, c.mailbox, staff, c.ours)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got %+v %t, want %+v %t", c.name, got, ok, c.want, c.ok)
		}
	}
}
