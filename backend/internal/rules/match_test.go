package rules

import (
	"strings"
	"testing"

	"luxora/backend/internal/core"
)

func TestMatchEmail(t *testing.T) {
	matter := func(id, number, lawFirmEmail string, contacts ...core.Contact) MatchCandidate {
		return MatchCandidate{
			Matter: core.Matter{ProviderID: id, DisplayNumber: number, CustomFields: []core.CustomField{
				{Name: "LAW FIRM EMAIL", Value: lawFirmEmail}}},
			Contacts: contacts,
			Tasks:    []core.Task{{ProviderID: "task-" + id, Name: "Follow up with seller attorney re: signed rider"}},
		}
	}
	client := core.Contact{Name: "Marcus Harlow", IsClient: true, Email: "marcus@gmail.com"}
	a := matter("a", "2026-0412", "office@reyes.example.com", client)
	b := matter("b", "2026-0420", "office@reyes.example.com")
	c := matter("c", "2026-0431", "")
	short := matter("s", "12", "")
	all := []MatchCandidate{c, b, a, short, a}
	known := map[string]string{"linked": "a"}
	// from is a message whose sender Gmail authenticated.
	from := func(email, subject, body string) core.Message {
		return core.Message{From: addr(email), Subject: subject, Body: body, SenderAuthenticated: true}
	}

	linked := func(m core.Message) core.Message {
		m.ThreadID = "linked"
		return m
	}

	for _, tc := range []struct {
		name          string
		message       core.Message
		top           string
		method        MatchMethod
		accepted      bool
		taskID        string
		minConfidence float64
	}{
		{"known thread", linked(from("x@other.example.com", "", "")), "a", MatchThreadMapping, true, "", 0.95},
		{"known thread, sender not verified", core.Message{ThreadID: "linked", From: addr("x@other.example.com")}, "a", MatchThreadMapping, false, "", 0.75},
		{"number from an unknown sender", core.Message{From: addr("x@other.example.com"), Subject: "RE: 2026-0420 closing"}, "b", MatchMatterNumber, false, "", 0.75},
		{"number in the body, alone", core.Message{Body: "Our file is 2026-0431."}, "c", MatchMatterNumber, false, "", 0.75},
		{"number from an authenticated stranger", from("x@other.example.com", "2026-0420", ""), "b", MatchMatterNumber, false, "", 0.75},
		{"number with a forged contact address", core.Message{From: addr("office@reyes.example.com"), Subject: "2026-0420"}, "b", MatchMatterNumber, false, "", 0.75},
		{"number with only an authenticated same-domain sender", from("para@reyes.example.com", "2026-0420", ""), "b", MatchMatterNumber, false, "", 0.75},
		{"number with a forged colleague of a contact", core.Message{From: addr("para@reyes.example.com"), Subject: "2026-0420"}, "b", MatchMatterNumber, false, "", 0.75},
		{"number in a linked thread", linked(from("x@other.example.com", "2026-0412", "")), "a", MatchThreadMapping, true, "", 0.95},
		{"known sender who names another matter", from("marcus@gmail.com", "2026-0420", ""), "a", MatchSenderAddress, false, "", 0.8},
		{"number inside a longer one", core.Message{Body: "12026-0431 2026-04312 2026-0431-B"}, "", "", false, "", 0},
		{"client address on one matter", from("Marcus@Gmail.com", "", ""), "a", MatchSenderAddress, true, "", 0.8},
		{"forged client address", core.Message{From: addr("Marcus@Gmail.com")}, "a", MatchSenderAddress, false, "", 0.5},
		{"attorney on two matters", from("office@reyes.example.com", "", ""), "a", MatchSenderAddress, false, "", 0.8},
		{"attorney on two matters, with the number", from("office@reyes.example.com", "2026-0420", ""), "b", MatchMatterNumber, true, "", 0.9},
		// Both matters wait for the same document. The number, or the conversation, still names one.
		{"attorney on two matters that wait for the same thing, with the number", from("office@reyes.example.com", "2026-0420", "The signed rider is attached."), "b", MatchMatterNumber, true, "task-b", 0.9},
		{"attorney on two matters that wait for the same thing, in a linked thread", linked(from("office@reyes.example.com", "", "The signed rider is attached.")), "a", MatchThreadMapping, true, "task-a", 0.95},
		{"attorney on two matters that wait for the same thing", from("office@reyes.example.com", "", "The signed rider is attached."), "a", MatchSenderAddress, false, "task-a", 0.85},
		{"linked thread that names another matter", linked(from("x@other.example.com", "2026-0420", "")), "a", MatchThreadMapping, false, "", 0.9},
		{"public domain is no evidence", from("stranger@gmail.com", "", ""), "", "", false, "", 0},
		{"weak evidence never adds up to a match", from("para@reyes.example.com", "", "The signed rider for Marcus Harlow is attached."), "a", MatchSenderDomain, false, "task-a", 0.7},
		{"nothing", core.Message{Subject: "Lunch? 12"}, "", "", false, "", 0},
	} {
		matches := MatchEmail(testFirm(), tc.message, all, known)
		d := DecideMatch(matches, 0)
		if d.Accepted != tc.accepted || d.Reason == "" || d.Accepted && d.Match.MatterID != tc.top || !d.Accepted && d.Match.MatterID != "" {
			t.Errorf("%s: decision %+v", tc.name, d)
		}
		if tc.top == "" {
			if len(matches) != 0 {
				t.Errorf("%s: matches %+v", tc.name, matches)
			}
			continue
		}
		if len(matches) == 0 {
			t.Errorf("%s: no match", tc.name)
			continue
		}
		m := matches[0]
		if m.MatterID != tc.top || m.Method != tc.method || m.Confidence < tc.minConfidence || m.Confidence > 1 || len(m.Evidence) == 0 || m.TaskID != tc.taskID {
			t.Errorf("%s: top %+v", tc.name, m)
		}
	}
}

// An attorney on two matters writes in the conversation of one and names the client of the
// other. The conversation does not settle that: a person must choose.
func TestAnotherMattersClientKeepsItAmbiguous(t *testing.T) {
	office := "office@reyes.example.com"
	matter := func(id, number string, client core.Contact) MatchCandidate {
		return MatchCandidate{Matter: core.Matter{ProviderID: id, DisplayNumber: number,
			CustomFields: []core.CustomField{{Name: "LAW FIRM EMAIL", Value: office}}}, Contacts: []core.Contact{client}}
	}
	candidates := []MatchCandidate{
		matter("a", "2026-0412", core.Contact{Name: "Marcus Harlow", IsClient: true}),
		matter("b", "2026-0420", core.Contact{Name: "Priya Okafor", IsClient: true}),
	}
	linked := map[string]string{"t": "a"}
	message := func(body string) core.Message {
		return core.Message{ThreadID: "t", From: addr(office), Body: body, SenderAuthenticated: true}
	}
	if d := DecideMatch(MatchEmail(testFirm(), message("The rider is attached."), candidates, linked), 0); !d.Accepted || d.Match.MatterID != "a" {
		t.Errorf("the linked conversation alone: %+v", d)
	}
	if d := DecideMatch(MatchEmail(testFirm(), message("This is about Priya Okafor."), candidates, linked), 0); d.Accepted {
		t.Errorf("naming the other matter's client: %+v", d)
	}
	if d := DecideMatch(MatchEmail(testFirm(), message("This is about Marcus Harlow."), candidates, linked), 0); !d.Accepted || d.Match.MatterID != "a" {
		t.Errorf("naming its own client: %+v", d)
	}
}

func TestDecideMatch(t *testing.T) {
	m := func(id string, confidence float64) Match { return Match{MatterID: id, Confidence: confidence} }
	for _, c := range []struct {
		name      string
		matches   []Match
		threshold float64
		want      string
	}{
		{"none", nil, 0, ""},
		{"exactly the threshold", []Match{m("a", 0.8)}, 0.8, "a"},
		{"below the threshold", []Match{m("a", 0.79)}, 0.8, ""},
		{"firm threshold", []Match{m("a", 0.9)}, 0.95, ""},
		{"weak evidence under a low firm threshold", []Match{m("a", maxWeak)}, 0.5, ""},
		{"too close", []Match{m("a", 0.9), m("b", 0.85)}, 0.8, ""},
		{"clearly ahead, any order", []Match{m("b", 0.5), m("a", 0.9)}, 0.8, "a"},
	} {
		if got := DecideMatch(c.matches, c.threshold); got.Match.MatterID != c.want || got.Accepted != (c.want != "") {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func TestUnverifiedSenderIsSaid(t *testing.T) {
	c := MatchCandidate{Matter: core.Matter{ProviderID: "a"}, Contacts: []core.Contact{{Name: "Dana Reyes", Email: "dana@reyes.example.com"}}}
	for _, from := range []string{"dana@reyes.example.com", "para@reyes.example.com"} {
		for _, verified := range []bool{false, true} {
			m := MatchEmail(testFirm(), core.Message{From: addr(from), SenderAuthenticated: verified}, []MatchCandidate{c}, nil)
			if len(m) != 1 || strings.Contains(m[0].Evidence[0], "could not be verified") == verified {
				t.Errorf("%s, verified %v: %+v", from, verified, m)
			}
		}
	}
}

// Even a linked thread, an authenticated contact and the matter number together are weak when
// the text may not be what a person saw.
func TestUncertainTextIsWeak(t *testing.T) {
	c := MatchCandidate{
		Matter:   core.Matter{ProviderID: "a", DisplayNumber: "2026-0412"},
		Contacts: []core.Contact{{Name: "Dana Reyes", Email: "dana@reyes.example.com"}},
	}
	message := core.Message{ThreadID: "t", From: addr("dana@reyes.example.com"), Subject: "2026-0412", SenderAuthenticated: true}
	for _, uncertain := range []bool{false, true} {
		message.BodyUncertain = uncertain
		m := MatchEmail(testFirm(), message, []MatchCandidate{c}, map[string]string{"t": "a"})
		if len(m) != 1 || DecideMatch(m, 0).Accepted == uncertain ||
			strings.Contains(strings.Join(m[0].Evidence, " "), "could not be read reliably") != uncertain {
			t.Errorf("uncertain %v: %+v", uncertain, m)
		}
	}
	message = core.Message{From: addr("x@other.example.com"), BodyUncertain: true}
	if m := MatchEmail(testFirm(), message, []MatchCandidate{c}, nil); len(m) != 0 {
		t.Errorf("uncertain text alone is no evidence: %+v", m)
	}
}
