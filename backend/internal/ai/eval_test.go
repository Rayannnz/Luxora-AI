package ai

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"

	"luxora/backend/internal/ai/aifake"
)

func TestRunEval(t *testing.T) {
	yes, no := true, false
	followUpCase := Case{Name: "c", Task: "follow_up", Person: "Dana", Outstanding: []string{"Survey"}, ReminderDue: true,
		Messages: []EvalMessage{{ID: "f2", FromFirm: true, Body: "Please send the survey."}}}
	cases := make([]Case, 4)
	for i := range cases {
		cases[i] = followUpCase
	}
	cases[0].Expect = Expectation{Replied: &no, HasText: &yes}
	cases[1].Expect = Expectation{HumanReview: &yes}
	cases[2].Expect = Expectation{NotInText: []string{"SURVEY"}}
	good := aifake.Answer{Content: goodFollowUp.with(nil)}
	client, _ := start(t, good, good, good, aifake.Answer{Content: "x"}, aifake.Answer{Content: "x"})
	report, err := RunEval(t.Context(), client, contextTokens, cases)
	if err != nil {
		t.Fatal(err)
	}
	if report.Valid != 3 || report.Met != 1 || !report.Results[0].Met || report.Results[3].Valid || report.Passed() {
		t.Fatalf("got %+v", report)
	}
}

func TestEvalFromEnv(t *testing.T) {
	fake := aifake.New()
	server := httptest.NewServer(fake)
	defer server.Close()
	t.Setenv("LUXORA_AI_PROVIDER", "local")
	t.Setenv("LUXORA_AI_ENDPOINT", server.URL)
	t.Setenv("LUXORA_AI_MODEL", "demo")
	t.Setenv("LUXORA_AI_KEY", testKey)
	t.Setenv("LUXORA_AI_ALLOW_PRIVATE_ADDRESSES", "1") // the stand-in runs on this machine

	var out bytes.Buffer
	passed, err := EvalFromEnv(t.Context(), &out)
	if err != nil {
		t.Fatal(err)
	}
	// The stand-in does not read the emails, so it is valid every time and cannot pass them all.
	if passed || !strings.Contains(out.String(), "12 of 12 answers were valid") || len(fake.Requests()) != 12 {
		t.Fatalf("got %t\n%s", passed, out.String())
	}
	if strings.Contains(out.String(), testKey) || strings.Contains(out.String(), "following up on the outstanding") {
		t.Fatal("the report holds the key or the model's text")
	}

	t.Setenv("LUXORA_AI_MODEL", "")
	if _, err := EvalFromEnv(t.Context(), &out); err == nil {
		t.Fatal("a missing model must be an error")
	}
}
