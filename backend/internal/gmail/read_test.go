package gmail

import (
	"encoding/base64"
	"reflect"
	"testing"

	gmailapi "google.golang.org/api/gmail/v1"

	"luxora/backend/internal/core"
)

func part(mimeType, text string, headers ...string) *gmailapi.MessagePart {
	p := &gmailapi.MessagePart{MimeType: mimeType, Body: &gmailapi.MessagePartBody{Data: base64.RawURLEncoding.EncodeToString([]byte(text))}}
	for i := 0; i < len(headers); i += 2 {
		p.Headers = append(p.Headers, &gmailapi.MessagePartHeader{Name: headers[i], Value: headers[i+1]})
	}
	return p
}

func multi(kind string, parts ...*gmailapi.MessagePart) *gmailapi.MessagePart {
	return &gmailapi.MessagePart{MimeType: "multipart/" + kind, Parts: parts}
}

func TestBodyOfNestedParts(t *testing.T) {
	image := &gmailapi.MessagePart{MimeType: "image/png", Filename: "logo.png", Body: &gmailapi.MessagePartBody{Size: 9, AttachmentId: "x"}}
	large := &gmailapi.MessagePart{MimeType: "text/plain", Body: &gmailapi.MessagePartBody{Size: 9e6, AttachmentId: "x"}}
	attached := part("text/plain", "attached")
	attached.Filename = "notes.txt"
	forwarded := multi("mixed", part("text/plain", "forwarded"))
	forwarded.MimeType = "message/rfc822"
	for name, c := range map[string]struct {
		payload     *gmailapi.MessagePart
		want        string
		attachments int
	}{
		"HTML beside plain with an image": {multi("alternative", part("text/plain", "plain"), multi("related", part("text/html", "<p>html</p>"), image)), "html", 1},
		"HTML when plain is blank":        {multi("alternative", part("text/plain", " \r\n"), part("text/html", "<p>html</p>")), "html", 0},
		"HTML body with a plain footer":   {multi("mixed", part("text/html", "<p>body</p>"), part("text/plain", "footer")), "body\n\nfooter", 0},
		"text attachments are not body":   {multi("mixed", part("text/plain", "body"), attached, forwarded), "body", 2},
		"a body stored apart is listed":   {large, "", 1},
		"padded base64":                   {&gmailapi.MessagePart{MimeType: "TEXT/PLAIN", Body: &gmailapi.MessagePartBody{Data: "aGk_IQ=="}}, "hi?!", 0},
		"another character set":           {part("text/plain", "caf\xe9 \x93x\x94", "content-type", "text/plain; charset=windows-1252"), "café “x”", 0},
		"HTML that is cut off":            {part("text/html", "<div>a<div>b</div><table><tr><td>1<td>2<style>p{"), "a\nb\n1 2", 0},
		"escaped markup stays text":       {part("text/html", "&lt;b&gt;<iframe><b>x</b></iframe>"), "<b>", 0},
	} {
		got, err := readMessage(&gmailapi.Message{Payload: c.payload})
		if err != nil || got.Body != c.want || len(got.Attachments) != c.attachments {
			t.Errorf("%s: got %q with %d attachments, err %v", name, got.Body, len(got.Attachments), err)
		}
	}
	bad := &gmailapi.MessagePart{MimeType: "text/plain", Body: &gmailapi.MessagePartBody{Data: "***"}}
	if _, err := readMessage(&gmailapi.Message{Payload: bad}); err == nil {
		t.Error("a body that cannot be decoded was read as empty")
	}
}

func TestReadAddresses(t *testing.T) {
	for header, want := range map[string][]core.Address{
		"":                                nil,
		"a@example.com, B <b@x.com>":      {{Email: "a@example.com"}, {Name: "B", Email: "b@x.com"}},
		`"Lee, Ann" <ann@x.com>`:          {{Name: "Lee, Ann", Email: "ann@x.com"}},
		"Lee, Ann <ann@x.com>":            {{Name: "Lee, Ann", Email: "ann@x.com"}},
		"=?UTF-8?Q?Jos=C3=A9?= <j@x.com>": {{Name: "José", Email: "j@x.com"}},
		"undisclosed-recipients:;":        nil,
		"a@example.com, broken <":         {{Email: "a@example.com, broken <"}},
	} {
		if got := readAddresses(header); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %+v", header, got)
		}
	}
}
