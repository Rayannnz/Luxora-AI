package ai

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/core"
)

// provider is a server that answers every request with one status and body, and remembers the
// key it was sent.
func provider(t *testing.T, status int, body string) (address string, key *string) {
	t.Helper()
	key = new(string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*key = r.Header.Get("Authorization")
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			status = http.StatusNotFound
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1/", key
}

func ids(models []Model) string {
	var out []string
	for _, m := range models {
		out = append(out, m.Group+"|"+m.Name+"|"+m.ID)
	}
	return strings.Join(out, " ")
}

// What OpenAI's own list looks like: ids only, and every kind of model it has.
const openAIList = `{"object": "list", "data": [
	{"id": "whisper-1", "object": "model"}, {"id": "gpt-4o", "object": "model"},
	{"id": "gpt-4o-audio-preview", "object": "model"}, {"id": "text-embedding-3-small", "object": "model"},
	{"id": "o3-mini", "object": "model"}, {"id": "dall-e-3", "object": "model"},
	{"id": "gpt-4o-realtime-preview", "object": "model"}, {"id": "chatgpt-4o-latest", "object": "model"},
	{"id": "gpt-image-1", "object": "model"}, {"id": "", "object": "model"}
]}`

func TestListModels(t *testing.T) {
	for name, c := range map[string]struct {
		provider core.AIProvider
		list     string
		want     string
	}{
		// Grouped by maker, each group by name; the model that cannot answer in a fixed form is left out.
		"a router's list":             {core.AIOpenRouter, aifake.Models, "|Stand-in|stand-in Alder|Small|alder/small Northwind|Large|northwind/large"},
		"openai: chat models only":    {core.AIOpenAI, openAIList, "|chatgpt-4o-latest|chatgpt-4o-latest |gpt-4o|gpt-4o |o3-mini|o3-mini"},
		"a local model's own list":    {core.AILocal, openAIList, "|chatgpt-4o-latest|chatgpt-4o-latest |dall-e-3|dall-e-3 |gpt-4o|gpt-4o |gpt-4o-audio-preview|gpt-4o-audio-preview |gpt-4o-realtime-preview|gpt-4o-realtime-preview |gpt-image-1|gpt-image-1 |o3-mini|o3-mini |text-embedding-3-small|text-embedding-3-small |whisper-1|whisper-1"},
		"a router as openai":          {core.AIOpenAI, `{"data": [{"id": "qwen/qwen-max", "supported_parameters": ["structured_outputs"]}, {"id": "whisper-1"}]}`, "qwen|qwen/qwen-max|qwen/qwen-max"},
		"a context size below zero":   {core.AILocal, `{"data": [{"id": "m", "context_length": -5}]}`, "|m|m"},
		"no models":                   {core.AILocal, `{"data": []}`, ""},
		"an answer of another shape":  {core.AILocal, `{"models": ["m"]}`, ""},
		"a name that is only a maker": {core.AILocal, `{"data": [{"id": "a/b", "name": "  "}]}`, "a|a/b|a/b"},
	} {
		t.Run(name, func(t *testing.T) {
			address, _ := provider(t, 200, c.list)
			models, err := ListModels(t.Context(), core.AISettings{Provider: c.provider, Endpoint: address}, core.NewSecret("k"), onThisMachine)
			if err != nil || models == nil || ids(models) != c.want {
				t.Errorf("got %q, %v\nwant %q", ids(models), err, c.want)
			}
		})
	}
}

func TestListModelsSendsTheKeyOnlyWhenThereIsOne(t *testing.T) {
	address, sent := provider(t, 200, aifake.Models)
	for key, want := range map[string]string{testKey: "Bearer " + testKey, " ": "", "": ""} {
		models, err := ListModels(t.Context(), core.AISettings{Provider: core.AIOpenRouter, Endpoint: address}, core.NewSecret(key), onThisMachine)
		if err != nil || len(models) != 3 || *sent != want {
			t.Errorf("key %q: sent %q, %d models, %v", key, *sent, len(models), err)
		}
		if len(models) == 3 && models[2].ContextTokens != 200000 {
			t.Errorf("context size %d", models[2].ContextTokens)
		}
	}
}

func TestListModelsReportsWhatWentWrong(t *testing.T) {
	var refused StatusError
	address, _ := provider(t, 401, testKey+" is wrong")
	if _, err := ListModels(t.Context(), core.AISettings{Provider: core.AIOpenAI, Endpoint: address}, core.NewSecret(testKey), onThisMachine); !errors.As(err, &refused) || refused.Code != 401 || strings.Contains(err.Error(), testKey) {
		t.Errorf("a refused key: %v", err)
	}
	for name, c := range map[string]struct {
		status int
		body   string
	}{"a server error": {503, ""}, "not JSON": {200, "<html>"}} {
		address, _ := provider(t, c.status, c.body)
		if _, err := ListModels(t.Context(), core.AISettings{Provider: core.AILocal, Endpoint: address}, core.Secret{}, onThisMachine); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The address is checked as it is for a chat request: an installation shared by several
	// firms asks nothing of this machine.
	for _, endpoint := range []string{address, "https://127.0.0.1/v1", "ollama:11434", ""} {
		if _, err := ListModels(t.Context(), core.AISettings{Provider: core.AILocal, Endpoint: endpoint}, core.Secret{}, Options{}); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("%q on a shared installation: %v", endpoint, err)
		}
	}
	if _, err := ListModels(t.Context(), core.AISettings{Provider: "other", Endpoint: address}, core.Secret{}, onThisMachine); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("an unknown provider: %v", err)
	}
}

func TestCheck(t *testing.T) {
	client, fake := start(t)
	if err := Check(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	// The question holds nothing of the firm's.
	if got := fake.Requests()[0]; got.SchemaName != "model_check" || len(got.System)+len(got.User) > 200 {
		t.Errorf("got %+v", got)
	}

	var refused StatusError
	for name, c := range map[string]struct {
		answer aifake.Answer
		is     func(error) bool
	}{
		"words, not JSON":        {aifake.Answer{Content: "I am ready."}, func(err error) bool { return errors.Is(err, ErrBadAnswer) }},
		"JSON of another shape":  {aifake.Answer{Content: `{"ready": true}`}, func(err error) bool { return errors.Is(err, ErrBadAnswer) }},
		"an object with nothing": {aifake.Answer{Content: `{}`}, func(err error) bool { return errors.Is(err, ErrBadAnswer) }},
		"a refusal":              {aifake.Answer{Refusal: "no"}, func(err error) bool { return errors.Is(err, ErrRefused) }},
		"a refused key":          {aifake.Answer{Status: 401}, func(err error) bool { return errors.As(err, &refused) && refused.Code == 401 }},
	} {
		client, _ := start(t, c.answer)
		if err := Check(t.Context(), client); !c.is(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// OpenRouter as a provider of its own is the same router as its address typed under OpenAI.
func TestTheOpenRouterProviderAsksForAProviderThatKeepsTheSchema(t *testing.T) {
	client, err := New(core.AISettings{Provider: core.AIOpenRouter, Model: "m", TimeoutSeconds: 1}, core.NewSecret(testKey), Options{})
	if err != nil || !client.(*httpClient).router {
		t.Fatalf("got %+v, %v", client, err)
	}
}
