package rules

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"luxora/backend/internal/core"
)

// A conversation can run for years. Its summary keeps the latest message ids, by which the same
// conversation is found in another mailbox, and a subject that is cut between two letters.
func TestTheSummaryOfALongConversationIsBounded(t *testing.T) {
	const mailbox = "general@firm.example"
	var thread core.Thread
	for i := range maxMessageIDs + 5 {
		thread.Messages = append(thread.Messages, core.Message{ID: fmt.Sprint(i), From: core.Address{Email: fmt.Sprintf("p%d@other.example", i)},
			Subject: "x" + strings.Repeat("é", 400), MessageIDHeader: fmt.Sprintf("<%d@mail>", i)})
	}
	got := Summarise(thread, mailbox, []string{mailbox}, nil, nil)
	if n := len(got.MessageIDs); n != maxMessageIDs || got.MessageIDs[0] != "5@mail" || got.MessageIDs[n-1] != fmt.Sprintf("%d@mail", maxMessageIDs+4) {
		t.Errorf("%d message ids, from %s to %s", n, got.MessageIDs[0], got.MessageIDs[n-1])
	}
	if want := "x" + strings.Repeat("é", 149); got.Subject != want || !utf8.ValidString(got.Subject) {
		t.Errorf("the subject has %d bytes: %q", len(got.Subject), got.Subject)
	}
	if got.Messages != maxMessageIDs+5 || len(got.People) != maxPeople {
		t.Errorf("%d messages and %d people", got.Messages, len(got.People))
	}
}
