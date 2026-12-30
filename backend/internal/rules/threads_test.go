package rules

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
)

func TestSummarise(t *testing.T) {
	const mailbox = "general@firm.example"
	firm := []string{mailbox, "sarah@firm.example"}
	staff := []Staff{{Name: "Sarah Ahmed", Email: "sarah@firm.example"}}
	at := func(day int) time.Time { return time.Date(2026, 12, day, 15, 0, 0, 0, time.UTC) }
	client := core.Address{Name: "Typed Name", Email: "Client@Other.example"}
	thread := core.Thread{ID: "t", Messages: []core.Message{
		{ID: "1", From: core.Address{Email: mailbox}, To: []core.Address{client}, Cc: []core.Address{{Email: "sarah@firm.example"}}, Subject: " Closing\n date ",
			SentAt: at(1), MessageIDHeader: "<a@mail>", LabelIDs: []string{"SENT"}, Delegate: "sarah@firm.example"},
		{ID: "2", From: client, To: []core.Address{{Email: mailbox}}, Subject: "Re: Closing date", SentAt: at(2), MessageIDHeader: " <b@mail> "},
		{ID: "3", From: core.Address{Email: mailbox}, To: []core.Address{client}, SentAt: at(3), MessageIDHeader: "<c@mail>", LabelIDs: []string{"SENT"}, Delegate: "sarah@firm.example"},
		{ID: "4", From: core.Address{Email: mailbox}, To: []core.Address{client}, SentAt: at(4), MessageIDHeader: "<d@mail>", LabelIDs: []string{"SENT"}},
		{ID: "5", From: core.Address{Email: mailbox}, To: []core.Address{{Email: "never@sent.example"}}, SentAt: at(5), IsDraft: true, LabelIDs: []string{"DRAFT"}},
	}}
	got := Summarise(thread, mailbox, firm, staff, map[string]*OwnSending{"4": {}})
	want := ThreadSummary{
		Subject:    "Closing date",
		People:     []ThreadPerson{{mailbox, true}, {"client@other.example", false}, {"sarah@firm.example", true}},
		Senders:    []SentBy{{SentDelegation, "Sarah Ahmed", "sarah@firm.example"}, {How: SentAutomatic}},
		MessageIDs: []string{"a@mail", "b@mail", "c@mail", "d@mail"},
		Messages:   4, First: at(1), Last: at(4),
	}
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if outside := got.Outside(); !slices.Equal(outside, []string{"client@other.example"}) {
		t.Errorf("outside: %v", outside)
	}
	if empty := Summarise(core.Thread{}, mailbox, firm, staff, nil); empty.Messages != 0 || empty.People != nil {
		t.Errorf("an empty conversation: %+v", empty)
	}
}

// A mailbox can send as an alias that no user of the firm has. The address it sent from is the
// firm's own, so nobody is offered it as a person outside to write to. Only Gmail's SENT label
// proves that: the same address in From without it stays somebody outside.
func TestTheFirmsOwnAliasIsNotSomebodyOutside(t *testing.T) {
	const mailbox, alias = "general@firm.example", "general+closing@firm.example"
	firm := []string{mailbox}
	client := core.Address{Email: "client@other.example"}
	at := func(day int) time.Time { return time.Date(2026, 12, day, 15, 0, 0, 0, time.UTC) }
	people := func(messages ...core.Message) string {
		return fmt.Sprint(Summarise(core.Thread{ID: "t", Messages: messages}, mailbox, firm, nil, nil).People)
	}

	// The reply to the alias comes first in the list, the firm's own message after it.
	reply := core.Message{ID: "1", From: client, To: []core.Address{{Email: alias}}, SentAt: at(1), SenderAuthenticated: true}
	sent := core.Message{ID: "2", From: core.Address{Email: "General+Closing@Firm.example"}, To: []core.Address{client}, SentAt: at(2), LabelIDs: []string{"SENT"}}
	if got, want := people(reply, sent), fmt.Sprint([]ThreadPerson{{"client@other.example", false}, {alias, true}}); got != want {
		t.Errorf("sent from the alias: %s, want %s", got, want)
	}
	if outside := Summarise(core.Thread{ID: "t", Messages: []core.Message{reply, sent}}, mailbox, firm, nil, nil).Outside(); !slices.Equal(outside, []string{"client@other.example"}) {
		t.Errorf("outside: %v", outside)
	}

	// Somebody who only claims the alias, or a draft from it, proves nothing.
	claimed := core.Message{ID: "3", From: core.Address{Email: alias}, To: []core.Address{client}, SentAt: at(3), SenderAuthenticated: true}
	draft := core.Message{ID: "4", From: core.Address{Email: alias}, To: []core.Address{client}, SentAt: at(4), IsDraft: true, LabelIDs: []string{"DRAFT", "SENT"}}
	if got, want := people(reply, claimed, draft), fmt.Sprint([]ThreadPerson{{"client@other.example", false}, {alias, false}}); got != want {
		t.Errorf("only claimed: %s, want %s", got, want)
	}
}

func TestLinkSent(t *testing.T) {
	const mailbox = "general@firm.example"
	firm := []string{mailbox}
	matter := func(id, number string, contacts ...string) MatchCandidate {
		c := MatchCandidate{Matter: core.Matter{ProviderID: id, DisplayNumber: number, Status: "Open"}}
		for _, email := range contacts {
			c.Contacts = append(c.Contacts, core.Contact{Name: "Contact of " + id, Email: email})
		}
		return c
	}
	candidates := []MatchCandidate{
		matter("m1", "2026-0101", "buyer@one.example"),
		matter("m2", "2026-0202", "seller@two.example", "counsel@many.example"),
		matter("m3", "2026-0303", "counsel@many.example"),
	}
	sent := func(subject string, to ...string) core.Message {
		m := core.Message{From: core.Address{Email: mailbox}, Subject: subject, Body: "Please see below.", LabelIDs: []string{"SENT"}}
		for _, email := range to {
			m.To = append(m.To, core.Address{Email: email})
		}
		return m
	}
	for _, c := range []struct {
		name     string
		messages []core.Message
		want     string // the matter, or "" for no link
	}{
		{"the matter's number in the subject", []core.Message{sent("2026-0202 payoff", "stranger@else.example")}, "m2"},
		{"written to a contact of one matter", []core.Message{sent("Documents", "buyer@one.example")}, "m1"},
		{"written to a contact of two matters, with no number", []core.Message{sent("Documents", "counsel@many.example")}, ""},
		{"the number settles which of the two", []core.Message{sent("2026-0303 documents", "counsel@many.example")}, "m3"},
		{"two recipients of two matters", []core.Message{sent("Documents", "buyer@one.example", "seller@two.example")}, ""},
		{"two numbers", []core.Message{sent("2026-0101 and 2026-0202", "buyer@one.example")}, ""},
		{"the number wins over the recipient", []core.Message{sent("2026-0202 documents", "buyer@one.example")}, "m2"},
		{"a stranger and no number", []core.Message{sent("Lunch", "stranger@else.example")}, ""},
		{"only among colleagues", []core.Message{sent("2026-0101 notes", mailbox)}, ""},
		// What arrived is matched by the reply workflow, with its own checks of the sender.
		{"mail that arrived links nothing", []core.Message{{From: core.Address{Email: "buyer@one.example"}, To: []core.Address{{Email: mailbox}},
			Subject: "2026-0101", SenderAuthenticated: true}}, ""},
		{"a draft was not sent", []core.Message{func() core.Message { m := sent("2026-0101", "buyer@one.example"); m.IsDraft = true; return m }()}, ""},
	} {
		got, ok := LinkSent(core.Firm{}, core.Thread{Messages: c.messages}, firm, candidates)
		if got.MatterID != c.want || ok != (c.want != "") {
			t.Errorf("%s: got %q %t, want %q", c.name, got.MatterID, ok, c.want)
		}
	}
}

func TestConversationsAndOverlap(t *testing.T) {
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	days := func(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }
	sarah, omar := SentBy{SentDelegation, "Sarah", "sarah@firm.example"}, SentBy{SentDelegation, "Omar", "omar@firm.example"}
	unknown := SentBy{How: SentUnknown, Address: "general@firm.example"}
	thread := func(mailbox string, last time.Time, senders []SentBy, ids string, outside ...string) MatterThread {
		t := MatterThread{MailboxID: mailbox, ThreadSummary: ThreadSummary{Last: last, Senders: senders, MessageIDs: strings.Fields(ids),
			People: []ThreadPerson{{"general@firm.example", true}}}}
		for _, email := range outside {
			t.People = append(t.People, ThreadPerson{Email: email})
		}
		return t
	}
	const client, counsel = "client@one.example", "counsel@two.example"
	for _, c := range []struct {
		name    string
		threads []MatterThread
		level   string
		reason  string
	}{
		{"different people", []MatterThread{thread("a", days(1), nil, "1", client), thread("a", days(1), nil, "2", counsel)}, OverlapLow, "different people"},
		{"the same person, two staff, both going on", []MatterThread{thread("a", days(1), []SentBy{sarah}, "1", client), thread("a", days(2), []SentBy{omar}, "2", client)},
			OverlapHigh, client},
		{"the same person, two mailboxes", []MatterThread{thread("a", days(1), []SentBy{sarah}, "1", client), thread("b", days(2), []SentBy{sarah}, "2", client)}, OverlapHigh, client},
		{"the same person, the same staff", []MatterThread{thread("a", days(1), []SentBy{sarah}, "1", client), thread("a", days(2), []SentBy{sarah}, "2", client)}, OverlapMedium, client},
		// Two unknown senders may be two people.
		{"the same person, senders unknown", []MatterThread{thread("a", days(1), []SentBy{unknown}, "1", client), thread("a", days(2), []SentBy{unknown}, "2", client)}, OverlapHigh, client},
		{"the same person, nobody of the firm wrote", []MatterThread{thread("a", days(1), nil, "1", client), thread("a", days(2), nil, "2", client)}, OverlapMedium, client},
		{"the same person, one conversation long over", []MatterThread{thread("a", days(1), []SentBy{sarah}, "1", client), thread("b", days(90), []SentBy{omar}, "2", client)}, OverlapMedium, client},
		{"one high pair among three", []MatterThread{thread("a", days(1), nil, "1", counsel), thread("a", days(1), []SentBy{sarah}, "2", client), thread("b", days(3), []SentBy{omar}, "3", client)},
			OverlapHigh, client},
		{"one conversation", []MatterThread{thread("a", days(1), nil, "1", client)}, OverlapLow, "different people"},
	} {
		level, reason := Overlap(c.threads, now)
		if level != c.level || !strings.Contains(reason, c.reason) {
			t.Errorf("%s: %s, %q", c.name, level, reason)
		}
	}

	// The same conversation seen from two mailboxes is one, also through a third that ties them.
	groups := Conversations([]MatterThread{
		thread("a", now, nil, "1 2", client), thread("b", now, nil, "9", client), thread("b", now, nil, "3 4", client),
		thread("c", now, nil, "2 3", client), thread("c", now, nil, "", client), thread("c", now, nil, "", client),
	})
	if got := fmt.Sprint(groups); got != "[[0 2 3] [1] [4] [5]]" {
		t.Errorf("groups: %s", got)
	}
	if got := Conversations(nil); len(got) != 0 {
		t.Errorf("no conversations: %v", got)
	}
}

func TestNewConversationEmail(t *testing.T) {
	firm := core.Firm{SignOffLine: " Example Law ", Footer: "A footer.\nSecond line."}
	got, err := NewConversationEmail(firm, "  Dear all,\r\n\r\nPlease use this conversation from now on.\n ")
	want := "Dear all,\n\nPlease use this conversation from now on.\n\nRegards,\nExample Law\n\nA footer.\nSecond line."
	if err != nil || got != want {
		t.Errorf("got %q, %v", got, err)
	}
	if got, _ := NewConversationEmail(core.Firm{SignOffLine: "Example Law"}, "Hello."); got != "Hello.\n\nRegards,\nExample Law" {
		t.Errorf("without a footer: %q", got)
	}
	for name, c := range map[string]struct {
		firm core.Firm
		text string
	}{"no text": {firm, " \n "}, "no sign-off line": {core.Firm{}, "Hello."}} {
		if _, err := NewConversationEmail(c.firm, c.text); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	// One key for each time a person asks, so that asking twice at once drafts once.
	at := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	a, _ := NewConversationKey("f", "m", at)
	b, _ := NewConversationKey("f", "m", at.In(time.FixedZone("x", 3600)))
	c, _ := NewConversationKey("f", "m", at.Add(time.Nanosecond))
	if _, err := NewConversationKey("f", "", at); a == "" || a != b || a == c || err == nil {
		t.Errorf("keys: %q %q %q, %v", a, b, c, err)
	}
}
