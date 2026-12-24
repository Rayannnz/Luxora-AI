package rules

import (
	"testing"

	"luxora/backend/internal/core"
)

func TestSingleMessageQuestions(t *testing.T) {
	firm := []string{"closings@firm.example", "sam.lee@firm.example"}
	outside := core.Address{Email: "dana@pike-law.example"}
	message := func(from string, change func(*core.Message)) core.Message {
		m := core.Message{From: core.Address{Email: from}, To: []core.Address{outside}}
		if change != nil {
			change(&m)
		}
		return m
	}
	sent := func(m *core.Message) { m.LabelIDs = []string{"SENT"} }
	verified := func(m *core.Message) { m.SenderAuthenticated = true }

	for name, c := range map[string]struct {
		m                 core.Message
		byFirm, toOutside bool
	}{
		"sent from the mailbox":             {message("closings@firm.example", sent), true, true},
		"a verified colleague":              {message("Sam.Lee@firm.example", verified), true, true},
		"a colleague, not verified":         {message("sam.lee@firm.example", nil), false, false},
		"a verified stranger at the domain": {message("someone@firm.example", verified), false, false},
		"an outside sender":                 {message("dana@pike-law.example", verified), false, false},
		"a draft":                           {message("closings@firm.example", func(m *core.Message) { sent(m); m.IsDraft = true }), false, false},
		"sent only to a colleague":          {message("closings@firm.example", func(m *core.Message) { sent(m); m.To = []core.Address{{Email: "sam.lee@firm.example"}} }), true, false},
	} {
		if got := SentByFirm(c.m, firm); got != c.byFirm {
			t.Errorf("%s: SentByFirm = %t", name, got)
		}
		if got := SentOutsideByFirm(c.m, firm); got != c.toOutside {
			t.Errorf("%s: SentOutsideByFirm = %t", name, got)
		}
	}
	// With no firm address set up, nothing is taken for the firm's.
	if own := message("closings@firm.example", sent); SentByFirm(own, nil) || SentOutsideByFirm(own, []string{" "}) {
		t.Error("a message was taken for the firm's with no firm address set up")
	}

	dana := Person{Name: "Dana Pike", Emails: []string{"dana@pike-law.example"}}
	for address, want := range map[string]bool{
		"dana@pike-law.example": true, " Dana@Pike-Law.example ": true,
		"assistant@pike-law.example": true, // the same office
		"dana@other.example":         false,
		"":                           false,
	} {
		if got := IsPersonAddress(dana, address); got != want {
			t.Errorf("IsPersonAddress(%q) = %t", address, got)
		}
	}
	// A shared mail provider is not an office, and a person with no known address has none.
	if IsPersonAddress(Person{Emails: []string{"dana@gmail.com"}}, "someone@gmail.com") || IsPersonAddress(Person{Name: "Dana"}, "dana@pike-law.example") {
		t.Error("an address was tied to a person without reason")
	}
}
