package gmail

import (
	"strings"
	"testing"

	gmailapi "google.golang.org/api/gmail/v1"
)

// Ways to hide text that people seldom use, each beside the harmless form that looks like it.
func TestRareStylesHideOrShow(t *testing.T) {
	for _, source := range []string{
		`<button style="color:#eee">no</button>`, // light on the button's own grey
		`<div style="background:#000;color:#fff"><p style="color:initial">no</p></div>`,
		`<div style="background:#000;color:#fff"><p style="background:inherit;color:#000">no</p></div>`,
		strings.Repeat("<sub>", 12) + "no" + strings.Repeat("</sub>", 12),
		`<div style="font-size:5px"><p style="font-size:smaller">no</p></div>`,
		`<div style="opacity:50%"><p style="opacity:50%">no</p></div>`,
		`<p style="line-height:200">no</p>`,
		`<p style="unicode-bidi:bidi-override">no</p>`,
		`<p style="mso-hide:all">no</p>`,
		`<details class="more">no</details>`,
		// Where a browser ends a declaration is not certain.
		`<p style="foo:[;background:#000;];color:#fff">no</p>`, `<p style="foo:);color:#000">no</p>`,
		`<style>.x{background:#15c}</style>`, // the rule may be for a link, which is as blue
	} {
		if got, hidden := visible(t, source+`<p style="color:#000">Shown</p>`); got != "Shown" || !hidden {
			t.Errorf("%s: got %q, reported %t", source, got, hidden)
		}
	}
	for _, source := range []string{
		`<button>Shown</button>`, `<small>Shown</small>`, `<p color="#fff">Shown</p>`, `<p style="color:;">Shown</p>`, `<p style="color:auto">Shown</p>`,
		`<div style="background:#000;color:#fff"><p style="background:#fff;color:initial">Shown</p></div>`,
		`<div style="background:#000;color:#fff"><p style="background:inherit">Shown</p></div>`,
		`<p style="grid-template-columns:[full] auto">Shown</p>`, `<p style="font-size:smaller">Shown</p>`, `<p style="opacity:90%">Shown</p>`,
		`<p style="line-height:1.5">Shown</p>`, `<p style="width:auto;height:auto">Shown</p>`, `<p style="unicode-bidi:isolate">Shown</p>`,
		`<p style="mso-hide:none">Shown</p>`, `<details class="more" open>Shown</details>`, `<p style="font-size:larger">Shown</p>`,
		// A comment that never ends hides the rest of the sheet from a browser too.
		`<style>.x{color:#111} /* .y{color:#fff}</style><p>Shown</p>`,
	} {
		if got, hidden := visible(t, source); got != "Shown" || hidden {
			t.Errorf("%s: got %q, reported %t", source, got, hidden)
		}
	}
	for _, value := range []string{"hsl(10%,100%,50%)", "hsl(10,100,50%)"} {
		if c, ok := styleColour(value); ok {
			t.Errorf("%s was read as %v", value, c)
		}
	}
}

func TestWhoADelegateIs(t *testing.T) {
	for header, want := range map[string]string{
		"sam@firm.example Trusted Delivery":  "sam@firm.example",
		"Trusted Delivery Sam@Firm.example":  "Sam@Firm.example",
		"Trusted Delivery":                   "",
		"":                                   "",
		"<sam@firm.example> robin@x.example": "sam@firm.example",
	} {
		if got := delegate(header); !strings.EqualFold(got, want) {
			t.Errorf("%q: got %q, want %q", header, got, want)
		}
	}
}

func TestAMessageWithHardlyAnythingInIt(t *testing.T) {
	got, err := readMessage(&gmailapi.Message{Id: "m1", ThreadId: "t1", LabelIds: []string{"DRAFT"}})
	if err != nil || got.ID != "m1" || got.ThreadID != "t1" || !got.IsDraft || got.Body != "" || got.BodyUncertain || got.SenderAuthenticated {
		t.Errorf("no content at all: %+v, %v", got, err)
	}
	got, err = readMessage(&gmailapi.Message{Payload: &gmailapi.MessagePart{MimeType: "text/plain"}})
	if err != nil || got.Body != "" {
		t.Errorf("a part without a body: %+v, %v", got, err)
	}
	// People may see the one version there is. This code cannot read it, so a person must.
	got, err = readMessage(&gmailapi.Message{Payload: multi("alternative", part("text/x-amp-html", "<p>Wire it today.</p>"))})
	if err != nil || strings.Contains(got.Body, "Wire") || !got.BodyUncertain {
		t.Errorf("only an interactive version: %+v, %v", got, err)
	}
}

func TestAnAuthenticationResultInItsRarerForms(t *testing.T) {
	for value, want := range map[string]bool{
		"mx.google.com; dkim=pass header.d=title.example;":                         true, // no header.i, and an empty piece at the end
		"mx.google.com; ; dkim=pass header.d=title.example":                        true,
		"mx.google.com; dkim=pass header.d=other.example;":                         false,
		"mx.google.com; dkim=pass header.i=@other.example header.d=title.example;": false, // header.i counts when it is there
		"mx.google.com;":            false,
		"mx.google.com; dkim=pass;": false,
	} {
		if got := gmailVouchesFor(value, "title.example"); got != want {
			t.Errorf("%q: %t, want %t", value, got, want)
		}
	}
}
