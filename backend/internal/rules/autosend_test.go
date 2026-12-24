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
