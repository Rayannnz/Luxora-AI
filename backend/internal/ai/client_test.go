package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/core"
)

const testKey = "sk-invented-key-123"

// The tests' stand-in provider runs on this machine, as a firm's own local model does.
var onThisMachine = Options{AllowPrivateAddresses: true}

// start runs a stand-in provider and returns the real client pointed at it.
func start(t *testing.T, script ...aifake.Answer) (Client, *aifake.Server) {
	t.Helper()
	fake := aifake.New(script...)
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := New(core.AISettings{Provider: core.AIOpenAI, Endpoint: server.URL + "/v1/", Model: "test-model", TimeoutSeconds: 1}, core.NewSecret(testKey), onThisMachine)
	if err != nil {
		t.Fatal(err)
	}
	return client, fake
}

var plainRequest = Request{System: "rules", User: "PROMPT-TEXT", SchemaName: "s", Schema: json.RawMessage(replySchema), MaxOutputTokens: 50}

func TestNewChecksSettings(t *testing.T) {
	cases := []struct {
		name     string
		settings core.AISettings
		key      string
		wantURL  string // empty means ErrNotConfigured
	}{
		{"openai default address", core.AISettings{Provider: core.AIOpenAI, Model: "m"}, "k", "https://api.openai.com/v1/chat/completions"},
		{"local without a key", core.AISettings{Provider: core.AILocal, Model: "m", Endpoint: "http://ollama:11434/v1"}, "", "http://ollama:11434/v1/chat/completions"},
		{"bedrock", core.AISettings{Provider: core.AIBedrock, Model: "m", Endpoint: "https://bedrock-runtime.us-east-1.amazonaws.com/openai/v1/"}, "k", "https://bedrock-runtime.us-east-1.amazonaws.com/openai/v1/chat/completions"},
		{"openrouter default address", core.AISettings{Provider: core.AIOpenRouter, Model: "m"}, "k", "https://openrouter.ai/api/v1/chat/completions"},
		{"openrouter without a key", core.AISettings{Provider: core.AIOpenRouter, Model: "m"}, "", ""},
		{"openai without a key", core.AISettings{Provider: core.AIOpenAI, Model: "m"}, " ", ""},
		{"no model", core.AISettings{Provider: core.AIOpenAI}, "k", ""},
		{"local without an endpoint", core.AISettings{Provider: core.AILocal, Model: "m"}, "", ""},
		{"bedrock without an endpoint", core.AISettings{Provider: core.AIBedrock, Model: "m"}, "k", ""},
		{"cloud over plain http", core.AISettings{Provider: core.AIOpenAI, Model: "m", Endpoint: "http://ai.example.com/v1"}, "k", ""},
		{"not an address", core.AISettings{Provider: core.AILocal, Model: "m", Endpoint: "ollama:11434"}, "", ""},
		{"unknown provider", core.AISettings{Provider: "other", Model: "m", Endpoint: "http://x"}, "k", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.settings.TimeoutSeconds = 5
			client, err := New(c.settings, core.NewSecret(c.key), onThisMachine)
			if c.wantURL == "" {
				if !errors.Is(err, ErrNotConfigured) {
					t.Fatalf("got %v", err)
				}
				return
			}
			if err != nil || client.(*httpClient).url != c.wantURL {
				t.Fatalf("got %v, %v", client, err)
			}
		})
	}
}

func TestCompleteSendsTheSharedRequest(t *testing.T) {
	// The delay is longer than one step of the clock on Windows, so there is a latency to record.
	client, fake := start(t, aifake.Answer{Content: "hello", Delay: 20 * time.Millisecond})
	response, err := client.Complete(t.Context(), plainRequest)
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "hello" || response.PromptTokens == 0 || response.CompletionTokens == 0 || response.Latency <= 0 || response.Model != "test-model" {
		t.Fatalf("got %+v", response)
	}
	got := fake.Requests()[0]
	if got.Authorization != "Bearer "+testKey || got.System != "rules" || got.User != "PROMPT-TEXT" {
		t.Fatalf("got %+v", got)
	}
	for _, field := range []string{"temperature", "tool_choice", `"n"`, `"user":`, "logit_bias", "stream", "reasoning_effort", "provider"} {
		if strings.Contains(got.Body, field) {
			t.Errorf("the request has %s", field)
		}
	}
}

// OpenRouter passes a request on to one of several providers, and some drop the schema of the
// answer. So a request to OpenRouter, and to OpenRouter only, asks for a provider that takes
// every parameter: OpenAI itself refuses a request with a field it does not know.
func TestOpenRouterIsAskedForAProviderThatKeepsTheSchema(t *testing.T) {
	for address, want := range map[string]bool{
		"https://openrouter.ai/api/v1":         true,
		"https://OpenRouter.ai/api/v1/":        true,
		"https://eu.openrouter.ai/api/v1":      true,
		"":                                     false, // OpenAI's own address
		"https://api.openai.com/v1":            false,
		"https://openrouter.ai.example/api/v1": false,
		"https://notopenrouter.ai/api/v1":      false,
	} {
		client, err := New(core.AISettings{Provider: core.AIOpenAI, Endpoint: address, Model: "m", TimeoutSeconds: 1}, core.NewSecret(testKey), Options{})
		if err != nil {
			t.Fatalf("%s: %v", address, err)
		}
		if got := client.(*httpClient).router; got != want {
			t.Errorf("%q: asks for such a provider = %t, want %t", address, got, want)
		}
	}

	// The stand-in provider refuses a field it does not know, as OpenAI does, so this request
	// goes to a server that only writes it down.
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		fmt.Fprint(w, `{"model":"m","choices":[{"finish_reason":"stop","message":{"content":"hello"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	t.Cleanup(server.Close)
	client, err := New(core.AISettings{Provider: core.AIOpenAI, Endpoint: server.URL + "/v1", Model: "m", TimeoutSeconds: 1}, core.NewSecret(testKey), onThisMachine)
	if err != nil {
		t.Fatal(err)
	}
	client.(*httpClient).router = true
	if response, err := client.Complete(t.Context(), plainRequest); err != nil || response.Content != "hello" {
		t.Fatalf("%+v %v", response, err)
	}
	if !strings.Contains(string(body), `"provider":{"require_parameters":true}`) {
		t.Errorf("the request: %s", body)
	}
}

// A local model is asked to answer without thinking first. A cloud provider is not told
// anything about it (the test above).
func TestLocalModelIsAskedNotToThink(t *testing.T) {
	fake := aifake.New(aifake.Answer{Content: "hello"})
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := New(core.AISettings{Provider: core.AILocal, Endpoint: server.URL + "/v1", Model: "local-model", TimeoutSeconds: 1}, core.Secret{}, onThisMachine)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Complete(t.Context(), plainRequest); err != nil {
		t.Fatal(err)
	}
	if body := fake.Requests()[0].Body; !strings.Contains(body, `"reasoning_effort":"none"`) {
		t.Errorf("the request: %s", body)
	}
}

// Every failure maps to its own error, and neither the error nor a log line made from it holds
// the key or the prompt, although the stand-in's error body repeats both.
func TestCompleteErrors(t *testing.T) {
	cases := []struct {
		name   string
		answer aifake.Answer
		want   error
	}{
		{"refusal", aifake.Answer{Refusal: "no"}, ErrRefused},
		{"content filter", aifake.Answer{Content: "x", FinishReason: "content_filter"}, ErrRefused},
		{"truncated", aifake.Answer{Content: "{", FinishReason: "length"}, ErrTruncated},
		{"slow", aifake.Answer{Delay: time.Minute}, ErrTimeout},
		{"server error", aifake.Answer{Status: 503}, ErrUnavailable},
		{"wrong key", aifake.Answer{Status: 401}, StatusError{401}},
		{"too many requests", aifake.Answer{Status: 429}, StatusError{429}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			client, fake := start(t, c.answer)
			_, err := client.Complete(t.Context(), plainRequest)
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			assertNoLeak(t, client, err)
			if n := len(fake.Requests()); n != 1 {
				t.Fatalf("the client sent %d requests", n)
			}
		})
	}
}

func assertNoLeak(t *testing.T, client Client, err error) {
	t.Helper()
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Error("failed", "error", err, "client", client)
	text := log.String() + fmt.Sprintf("%v %+v %#v", err, err, err) + fmt.Sprintf("%+v %#v", client, client)
	for _, secret := range []string{testKey, "PROMPT-TEXT"} {
		if strings.Contains(text, secret) {
			t.Fatalf("%q leaked", secret)
		}
	}
}

func TestCompleteConnectionProblems(t *testing.T) {
	client, _ := start(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.Complete(ctx, plainRequest); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: got %v", err)
	}

	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	client, err := New(core.AISettings{Provider: core.AIOpenAI, Endpoint: server.URL, Model: "m", TimeoutSeconds: 5}, core.NewSecret(testKey), onThisMachine)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(t.Context(), plainRequest)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("nothing listening: got %v", err)
	}
	assertNoLeak(t, client, err)
}

// A redirect must not carry firm data to an address the administrator did not choose.
func TestCompleteDoesNotFollowRedirects(t *testing.T) {
	other := aifake.New()
	target := httptest.NewServer(other)
	defer target.Close()
	server := httptest.NewServer(http.RedirectHandler(target.URL+"/chat/completions", http.StatusTemporaryRedirect))
	defer server.Close()
	client, err := New(core.AISettings{Provider: core.AILocal, Endpoint: server.URL, Model: "m", TimeoutSeconds: 5}, core.Secret{}, onThisMachine)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Complete(t.Context(), plainRequest); !errors.Is(err, StatusError{307}) {
		t.Fatalf("got %v", err)
	}
	if len(other.Requests()) != 0 {
		t.Fatal("the prompt was sent to the redirect's target")
	}
}

// Both schemas use only what every provider accepts.
func TestSchemasArePortable(t *testing.T) {
	allowed := map[string]bool{"type": true, "enum": true, "required": true, "additionalProperties": true, "properties": true, "items": true}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		for key := range node {
			if !allowed[key] {
				t.Errorf("schema keyword %q", key)
			}
		}
		if items, ok := node["items"].(map[string]any); ok {
			walk(items)
		}
		if node["type"] != "object" {
			return
		}
		properties := node["properties"].(map[string]any)
		if node["additionalProperties"] != false || len(node["required"].([]any)) != len(properties) {
			t.Error("an object must list every property as required and allow no others")
		}
		for _, name := range node["required"].([]any) {
			walk(properties[name.(string)].(map[string]any))
		}
	}
	for _, schema := range []string{followUpSchema, replySchema} {
		var node map[string]any
		if err := json.Unmarshal([]byte(schema), &node); err != nil {
			t.Fatal(err)
		}
		walk(node)
	}
}
