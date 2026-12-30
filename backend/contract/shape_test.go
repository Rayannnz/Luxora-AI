package contract

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestAnswersThatCannotBeCompared(t *testing.T) {
	if err := SameShape([]byte(`[]`), "no-such-file.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a contract that is not there: %v", err)
	}
	if err := SameShape([]byte(`<html>`), "users.json"); err == nil || !strings.HasPrefix(err.Error(), "the answer is not valid JSON") {
		t.Errorf("an answer that is not JSON: %v", err)
	}
}

// An empty list in a contract file says nothing about what may be in it, and everything beside it
// is still checked.
func TestAnEmptyListInTheContractAllowsAnyElement(t *testing.T) {
	s := &shape{}
	s.learn(map[string]any{"list": []any{}, "name": "x"})
	for name, c := range map[string]struct {
		got  map[string]any
		want string
	}{
		"any element":       {map[string]any{"list": []any{1.0, "a", map[string]any{"k": nil}}, "name": "y"}, ""},
		"no list":           {map[string]any{"list": "a", "name": "y"}, "$.list: is string"},
		"another name type": {map[string]any{"list": []any{1.0}, "name": 1.0}, "$.name: is number"},
	} {
		var problems []string
		s.check(c.got, "$", &problems)
		if got := strings.Join(problems, "\n"); c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
