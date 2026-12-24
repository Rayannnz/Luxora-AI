package rules

import "testing"

// PRD FR-09: each sending has an idempotency key of its own. It is the same for whoever asks for the
// draft to be sent, and never that of another draft, another firm or the draft itself.
func TestSendKey(t *testing.T) {
	key := func(firm, draft string) string {
		t.Helper()
		k, err := SendKey(firm, draft)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	one := key("firm-1", "draft-1")
	if one != key("firm-1", "draft-1") {
		t.Error("one draft has two keys")
	}
	for what, other := range map[string]string{"another draft": key("firm-1", "draft-2"), "another firm": key("firm-2", "draft-1"), "the draft": "draft-1"} {
		if one == other {
			t.Errorf("the sending shares its key with %s", what)
		}
	}
	for _, missing := range [][2]string{{"", "draft-1"}, {"firm-1", ""}} {
		if _, err := SendKey(missing[0], missing[1]); err == nil {
			t.Errorf("a key was made from %q", missing)
		}
	}
}

// An answer is sent once per incoming email. Its key is made of the email's own Message-ID header,
// which is the same in every mailbox the email reached: nothing in the key names a mailbox.
func TestAnswerSendKey(t *testing.T) {
	key := func(firm, header string) string {
		t.Helper()
		k, err := AnswerSendKey(firm, header)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	const email = "<one@harlow.example>"
	one := key("firm-1", email)
	if one != key("firm-1", email) {
		t.Error("one email has two keys")
	}
	reminder, err := SendKey("firm-1", email)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := ReplyDraftKey("firm-1", email)
	if err != nil {
		t.Fatal(err)
	}
	for what, other := range map[string]string{"another email": key("firm-1", "<two@harlow.example>"), "another firm": key("firm-2", email),
		"a reminder": reminder, "the draft of the answer": draft} {
		if one == other {
			t.Errorf("the answer shares its key with %s", what)
		}
	}
	for _, missing := range [][2]string{{"", email}, {"firm-1", ""}} {
		if _, err := AnswerSendKey(missing[0], missing[1]); err == nil {
			t.Errorf("a key was made from %q", missing)
		}
	}
}
