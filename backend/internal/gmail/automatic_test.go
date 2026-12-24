package gmail

import (
	"testing"

	gmailapi "google.golang.org/api/gmail/v1"

	"luxora/backend/internal/core"
)

// Mail that a program wrote gets no answer from the system itself (PRD FR-09). These are the
// signs it goes by. It errs towards "automatic": all that follows is that a person looks first.
func TestWhichMailIsAutomatic(t *testing.T) {
	person := core.Address{Email: "dana@pike-law.example"}
	for _, c := range []struct {
		name    string
		headers map[string]string
		from    core.Address
		want    bool
	}{
		{"an ordinary email", nil, person, false},
		{"an ordinary email with its usual headers", map[string]string{"Precedence": "first-class", "X-Mailer": "Example Mail"}, person, false},
		{"says it is not automatic", map[string]string{"Auto-Submitted": "no"}, person, false},
		{"an out-of-office answer", map[string]string{"Auto-Submitted": "auto-replied"}, person, true},
		{"a generated notice", map[string]string{"auto-submitted": "Auto-Generated"}, person, true},
		{"bulk mail", map[string]string{"Precedence": "bulk"}, person, true},
		{"a list", map[string]string{"Precedence": "LIST"}, person, true},
		{"an automatic answer by its precedence", map[string]string{"Precedence": "auto_reply"}, person, true},
		{"a mailing list", map[string]string{"List-Id": "<news.pike-law.example>"}, person, true},
		{"a newsletter", map[string]string{"List-Unsubscribe": "<mailto:leave@pike-law.example>"}, person, true},
		{"asks for no automatic answers", map[string]string{"X-Auto-Response-Suppress": "OOF, AutoReply"}, person, true},
		{"an autoresponder", map[string]string{"X-Autoreply": "yes"}, person, true},
		{"a bounce", map[string]string{"Return-Path": "<>"}, person, true},
		{"an ordinary return path", map[string]string{"Return-Path": "<dana@pike-law.example>"}, person, false},
		{"a no-reply sender", nil, core.Address{Email: "no-reply@bank.example"}, true},
		{"a no-reply sender with a tag", nil, core.Address{Email: "NoReply+case42@bank.example"}, true},
		{"the mail system", nil, core.Address{Email: "MAILER-DAEMON@mail.example"}, true},
		{"a person whose name only begins like one", nil, core.Address{Email: "noreplyton@bank.example"}, false},
		{"a person at a domain named noreply", nil, core.Address{Email: "dana@noreply.example"}, false},
	} {
		part := &gmailapi.MessagePart{}
		for name, value := range c.headers {
			part.Headers = append(part.Headers, &gmailapi.MessagePartHeader{Name: name, Value: value})
		}
		if got := automatic(part, c.from); got != c.want {
			t.Errorf("%s: automatic = %t, want %t", c.name, got, c.want)
		}
	}
}
