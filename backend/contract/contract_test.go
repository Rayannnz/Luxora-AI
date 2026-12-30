package contract

import (
	"strings"
	"testing"
)

func TestEveryFileMatchesItself(t *testing.T) {
	for _, name := range []string{
		"audit-events.json", "authorization.json", "connections.json", "conversation.json", "conversations.json", "daily-report.json",
		"failed-jobs.json", "me.json",
		"review-item.json", "review-items.json", "session.json", "settings.json", "users.json",
	} {
		body, err := File(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := SameShape(body, name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSameShapeFindsDifferences(t *testing.T) {
	cases := []struct {
		name, got, wantProblem string
	}{
		{"values may differ", `[{"id":"x","name":"N","email":"e","role":"staff","lastSignInAt":null,"allMailboxes":true,"mailboxes":[],"hasPassword":false}]`, ""},
		{"a null where the contract allows null", `[{"id":"x","name":"N","email":"e","role":"staff","lastSignInAt":"2026-01-01T00:00:00Z","allMailboxes":false,"mailboxes":["m"],"hasPassword":true}]`, ""},
		{"a missing key", `[{"id":"x","name":"N","email":"e","role":"staff"}]`, "lastSignInAt: missing"},
		{"an extra key", `[{"id":"x","name":"N","email":"e","role":"staff","lastSignInAt":null,"allMailboxes":true,"mailboxes":[],"hasPassword":true,"password":"p"}]`, "password: not in the contract"},
		{"a wrong type", `[{"id":7,"name":"N","email":"e","role":"staff","lastSignInAt":null}]`, "$[0].id: is number"},
		{"not an array", `{"id":"x"}`, "$: is object"},
	}
	for _, c := range cases {
		err := SameShape([]byte(c.got), "users.json")
		switch {
		case c.wantProblem == "" && err != nil:
			t.Errorf("%s: unexpected problem: %v", c.name, err)
		case c.wantProblem != "" && (err == nil || !strings.Contains(err.Error(), c.wantProblem)):
			t.Errorf("%s: want a problem containing %q, got %v", c.name, c.wantProblem, err)
		}
	}

	// reviewId is present on some daily-report rows and absent on others, so it is optional.
	report, _ := File("daily-report.json")
	if err := SameShape(report, "daily-report.json"); err != nil {
		t.Errorf("optional keys: %v", err)
	}
}
