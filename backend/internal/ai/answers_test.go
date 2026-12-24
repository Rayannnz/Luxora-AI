package ai

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
)

// The limits of an answer, one step on each side.
func TestLimitsOfAnAnswer(t *testing.T) {
	list := func(n int, entry string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = entry
		}
		return out
	}
	word := func(length int) string { return strings.Repeat("a", length) }
	for _, c := range []struct {
		name   string
		change fields
		want   string // part of the error; empty means valid
	}{
		{"no confidence at all", fields{"confidence": 0}, ""},
		{"full confidence", fields{"confidence": 1}, ""},
		{"a reason of the greatest length", fields{"reason": word(1500)}, ""},
		{"a reason that is too long", fields{"reason": word(1501)}, "reason"},
		{"twenty points missing", fields{"missing_or_conflicting": list(20, "The date.")}, ""},
		{"twenty-one points missing", fields{"missing_or_conflicting": list(21, "The date.")}, "missing_or_conflicting"},
		{"a missing point that says nothing", fields{"missing_or_conflicting": []string{"The date.", " "}}, "missing_or_conflicting"},
		{"a missing point that is too long", fields{"missing_or_conflicting": []string{word(1501)}}, "missing_or_conflicting"},
		{"a text of the greatest length", fields{"text": word(700)}, ""},
		{"a text that is too long", fields{"text": word(701)}, "five lines"},
		{"five lines", fields{"text": "Please\nsend\nthe\nsurvey\nto us."}, ""},
		{"six lines", fields{"text": "Please\nsend\nthe\nsurvey\nto\nus."}, "five lines"},
		{"two sentences", fields{"text": "We have it. Thank you for sending it."}, ""},
		{"three sentences", fields{"text": "We have it. It is complete. Thank you for sending it."}, "two sentences"},
		{"evidence that names no message", fields{"evidence": []string{""}}, "not supplied"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := checkReply(goodReply.with(c.change), []string{"o1"}, textRules{})
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	for _, content := range []string{"", "null", `"text"`, "{", goodReply.with(nil) + goodReply.with(nil)} {
		if _, err := checkReply(content, []string{"o1"}, textRules{}); err == nil {
			t.Errorf("%.20q was accepted", content)
		}
	}
}

// PRD FR-12: a reminder never contains an amount. An answer to an email may, because the other
// side may have asked about one.
func TestAmountsOfMoney(t *testing.T) {
	for text, isAmount := range map[string]bool{
		"The deposit is $5,000 now.":           true,
		"The deposit is $ 5 now.":              true,
		"The deposit is €40 now.":              true,
		"The deposit is £40.50 now.":           true,
		"The deposit is 5,000 dollars now.":    true,
		"The deposit is 200 USD now.":          true,
		"Please send the 2 forms by June 4.":   false,
		"We are waiting for rider 12 of 2026.": false,
	} {
		if err := (textRules{noAmounts: true}).check(text); (err != nil) != isAmount {
			t.Errorf("in a reminder, %q: %v", text, err)
		}
		if err := (textRules{}).check(text); err != nil {
			t.Errorf("in an answer, %q: %v", text, err)
		}
	}
}

// What a provider can send back with a good status and still not have answered, and the
// statuses the stand-in's other tests leave out.
func TestAnswersThatAreNoAnswer(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"nothing", 200, "", ErrUnavailable},
		{"a web page", 200, "<html>PROMPT-TEXT</html>", ErrUnavailable},
		{"no choices", 200, `{"model":"m","choices":[]}`, ErrUnavailable},
		{"an error with a good status", 200, `{"error":{"message":"PROMPT-TEXT"}}`, ErrUnavailable},
		{"larger than is read", 200, `{"pad":"` + strings.Repeat("x", 5<<20) + `","choices":[{"message":{"content":"x"}}]}`, ErrUnavailable},
		{"accepted for later", 202, `{"choices":[{"message":{"content":"x"}}]}`, StatusError{202}},
		{"a bad request", 400, "PROMPT-TEXT", StatusError{400}},
		{"no permission", 403, "PROMPT-TEXT", StatusError{403}},
		{"no such model", 404, "PROMPT-TEXT", StatusError{404}},
		{"a bad gateway", 502, "PROMPT-TEXT", ErrUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}))
			t.Cleanup(server.Close)
			client, err := New(core.AISettings{Provider: core.AILocal, Endpoint: server.URL, Model: "m", TimeoutSeconds: 20}, core.NewSecret(testKey), onThisMachine)
			if err != nil {
				t.Fatal(err)
			}
			response, err := client.Complete(t.Context(), plainRequest)
			if !errors.Is(err, c.want) || response.Content != "" {
				t.Fatalf("got %q, %v; want %v", response.Content, err, c.want)
			}
			assertNoLeak(t, client, err)
		})
	}
}

// An answer that breaks off in the middle is an outage, and one that comes too slowly is a
// timeout. Neither is an empty answer.
func TestAnAnswerThatBreaksOff(t *testing.T) {
	for _, c := range []struct {
		name    string
		hang    bool
		timeout int // seconds
		want    error
	}{{"the connection is cut", false, 20, ErrUnavailable}, {"the rest never comes", true, 1, ErrTimeout}} {
		t.Run(c.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Length", "1000")
				_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"x"}}`)
				w.(http.Flusher).Flush()
				if c.hang {
					<-r.Context().Done()
				}
			}))
			t.Cleanup(server.Close)
			client, err := New(core.AISettings{Provider: core.AILocal, Endpoint: server.URL, Model: "m", TimeoutSeconds: c.timeout}, core.Secret{}, onThisMachine)
			if err != nil {
				t.Fatal(err)
			}
			if response, err := client.Complete(t.Context(), plainRequest); !errors.Is(err, c.want) || response.Content != "" {
				t.Errorf("got %q, %v; want %v", response.Content, err, c.want)
			}
		})
	}
}

// A provider that forgets to count, or to name the model, still gave an answer.
func TestAnAnswerWithoutTheExtras(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"hello"}}]}`)
	}))
	t.Cleanup(server.Close)
	client, err := New(core.AISettings{Provider: core.AILocal, Endpoint: server.URL, Model: "asked-for", TimeoutSeconds: 5}, core.Secret{}, onThisMachine)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Complete(t.Context(), plainRequest)
	if err != nil || response.Content != "hello" || response.Model != "asked-for" || response.PromptTokens != 0 {
		t.Errorf("got %+v, %v", response, err)
	}
}

// Client email and the key cross a network only encrypted when the provider is a cloud one,
// also where private addresses are allowed.
func TestWhereACloudProviderMayBe(t *testing.T) {
	for endpoint, ok := range map[string]bool{
		"https://ai.example.com/v1":  true,
		"https://10.0.0.8/v1":        true,
		"http://127.0.0.1:9999/v1":   true, // on this machine nothing crosses a network
		"http://localhost:9999/v1":   true,
		"http://10.0.0.8/v1":         false,
		"http://localhost.example/v": false,
		"ftp://ai.example.com/v1":    false,
	} {
		for _, provider := range []core.AIProvider{core.AIOpenAI, core.AIBedrock} {
			_, err := New(core.AISettings{Provider: provider, Endpoint: endpoint, Model: "m", TimeoutSeconds: 5}, core.NewSecret("k"), onThisMachine)
			if ok && err != nil || !ok && !errors.Is(err, ErrNotConfigured) {
				t.Errorf("%s at %s: %v", provider, endpoint, err)
			}
		}
	}
	if _, err := New(core.AISettings{Provider: core.AIOpenAI, Model: "m"}, core.NewSecret("k"), onThisMachine); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("without a timeout: %v", err)
	}
}

// A slot must outlast the call it was taken for with its one retry, or a second job would run
// beside the first.
func TestASlotOutlastsTheLongestCall(t *testing.T) {
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	for _, timeout := range []int{5, 600} {
		if _, ok, err := AcquireSlot(t.Context(), d.App, firm, core.AISettings{ConcurrentJobs: 9, TimeoutSeconds: timeout}); err != nil || !ok {
			t.Fatal(ok, err)
		}
		var left float64
		if err := d.Owner.QueryRow(t.Context(), "select extract(epoch from max(expires_at) - clock_timestamp())::float8 from ai_leases").Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left <= float64(2*timeout) {
			t.Errorf("with a timeout of %d s the slot lasts %.0f s", timeout, left)
		}
	}
}

// What is recorded of two calls: how each ended, and the review item that came of them. Another
// firm sees none of it.
func TestTheRecordOfAnInvalidAnswer(t *testing.T) {
	d := dbtest.New(t)
	firm, other := d.Firm(t, "Firm A"), d.Firm(t, "Firm B")
	client, _ := start(t, aifake.Answer{Content: "PRIVATE"}, aifake.Answer{Status: 503})
	_, attempts, err := DraftReply(t.Context(), client, contextTokens, replyInput())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	for i := range attempts {
		attempts[i].Latency = time.Second
	}
	settings := core.AISettings{Provider: core.AIOpenAI, Model: "test-model"}
	if err := db.WithFirm(t.Context(), d.App, firm, func(tx pgx.Tx) error {
		return RecordCalls(t.Context(), tx, settings, attempts, "")
	}); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := d.Owner.QueryRow(t.Context(), `select string_agg(concat_ws(' ', purpose, attempt, outcome, prompt_tokens > 0), ', ' order by attempt)
		from ai_calls where firm_id = $1`, firm).Scan(&got); err != nil || got != "email_reply 1 invalid_output t, email_reply 2 error" {
		t.Errorf("recorded %q, %v", got, err)
	}
	var seen int
	if err := db.WithFirm(t.Context(), d.App, other, func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), "select count(*) from ai_calls").Scan(&seen)
	}); err != nil || seen != 0 {
		t.Errorf("another firm sees %d calls, %v", seen, err)
	}
}
