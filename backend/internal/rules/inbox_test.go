package rules

import (
	"testing"
	"time"

	"luxora/backend/internal/core"
)

// PRD FR-18: a conversation waits for the firm while somebody else wrote last. Only proof makes
// an email the firm's, and a draft answers nothing.
func TestReadAnswering(t *testing.T) {
	firm := []string{"closings@firm.example", "sam.lee@firm.example"}
	start := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	at := func(minute int, from string, change func(*core.Message)) core.Message {
		m := core.Message{ID: from + time.Duration(minute).String(), From: core.Address{Email: from}, SentAt: start.Add(time.Duration(minute) * time.Minute),
			LabelIDs: []string{"INBOX"}, SenderAuthenticated: true}
		if change != nil {
			change(&m)
		}
		return m
	}
	outside := func(minute int) core.Message {
		return at(minute, "dana@pike-law.example", func(m *core.Message) { m.LabelIDs = []string{"INBOX", "UNREAD"} })
	}
	read := func(minute int) core.Message { return at(minute, "dana@pike-law.example", nil) }
	sent := func(minute int) core.Message {
		return at(minute, "closings@firm.example", func(m *core.Message) { m.LabelIDs = []string{"SENT"} })
	}
	colleague := func(minute int) core.Message { return at(minute, "sam.lee@firm.example", nil) }
	claims := func(minute int) core.Message {
		return at(minute, "sam.lee@firm.example", func(m *core.Message) { m.SenderAuthenticated = false })
	}
	draft := func(minute int) core.Message {
		return at(minute, "closings@firm.example", func(m *core.Message) { m.IsDraft, m.LabelIDs = true, []string{"DRAFT"} })
	}
	spam := func(minute int) core.Message {
		return at(minute, "dana@pike-law.example", func(m *core.Message) { m.LabelIDs = []string{"SPAM", "UNREAD"} })
	}

	for name, c := range map[string]struct {
		thread                                           []core.Message
		incoming, reply, waiting, unread, draft, earlier bool
	}{
		"one email from outside":                {[]core.Message{outside(0)}, true, false, true, true, false, false},
		"read, not answered":                    {[]core.Message{read(0)}, true, false, true, false, false, false},
		"answered from the mailbox":             {[]core.Message{outside(0), sent(5)}, true, true, false, true, false, false},
		"answered by a verified colleague":      {[]core.Message{outside(0), colleague(5)}, true, true, false, true, false, false},
		"an unverified claim answers nothing":   {[]core.Message{read(0), claims(5)}, true, false, true, false, false, false},
		"a newer email after the answer":        {[]core.Message{read(0), sent(5), outside(9)}, true, true, true, true, false, true},
		"a draft answers nothing":               {[]core.Message{outside(0), draft(5)}, true, false, true, true, true, false},
		"the firm's own mail only":              {[]core.Message{sent(0)}, false, true, false, false, false, false},
		"spam is left out":                      {[]core.Message{sent(0), spam(5)}, false, true, false, false, false, false},
		"out of order, as Gmail may give them":  {[]core.Message{sent(5), outside(0)}, true, true, false, true, false, false},
		"with no firm address, the label still": {[]core.Message{outside(0), sent(5)}, true, true, false, true, false, false},
	} {
		addresses := firm
		if name == "with no firm address, the label still" {
			addresses = nil
		}
		a := ReadAnswering(core.Thread{ID: "t", Messages: c.thread}, addresses)
		earlier := a.HasReply && a.Waiting
		if a.HasIncoming != c.incoming || a.HasReply != c.reply || a.Waiting != c.waiting || a.Unread() != c.unread || a.Draft != c.draft || earlier != c.earlier {
			t.Errorf("%s: incoming %t, reply %t, waiting %t, unread %t, draft %t, earlier %t", name,
				a.HasIncoming, a.HasReply, a.Waiting, a.Unread(), a.Draft, earlier)
		}
	}

	// The email that waits is the last one from outside, not the first.
	a := ReadAnswering(core.Thread{Messages: []core.Message{read(0), outside(7)}}, firm)
	if !a.Incoming.SentAt.Equal(start.Add(7 * time.Minute)) {
		t.Errorf("the waiting email is the one of %s", a.Incoming.SentAt)
	}
}
