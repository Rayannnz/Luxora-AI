package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"luxora/backend/contract"
	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/testkit"
)

const (
	modelsPath = "/v1/settings/ai/models"
	checkPath  = "/v1/settings/ai/check"
)

// aProvider is a stand-in provider of its own, with scripted answers.
func aProvider(t *testing.T, script ...aifake.Answer) (address string, fake *aifake.Server) {
	t.Helper()
	fake = aifake.New(script...)
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return server.URL + "/v1", fake
}

// answering is a provider that gives every request one status, and remembers the key it was sent.
func answering(t *testing.T, status int) (address string, key *string) {
	t.Helper()
	key = new(string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*key = r.Header.Get("Authorization")
		// As a real provider may: the answer repeats the key.
		http.Error(w, *key, status)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1", key
}

// wantField asks and expects a 422 that names one field.
func (s *site) wantField(t *testing.T, field, path string, body any) {
	t.Helper()
	status, raw := s.call(t, testkit.AdminEmail, "POST", path, body)
	var answer errorBody
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		t.Fatal(err)
	}
	if status != 422 || len(answer.Error.Fields) != 1 || answer.Error.Fields[field] == "" {
		t.Errorf("%s: %d %s, want 422 on %s only", path, status, raw, field)
	}
}

func TestTheModelsOfAProviderAreListed(t *testing.T) {
	s := newSite(t)
	standIn := s.Firm(t).AI.Endpoint
	before := s.fingerprint(t)

	form := map[string]any{"provider": "local", "endpoint": standIn, "apiKey": ""}
	answer := s.want(t, 200, `{"id":"alder/small","name":"Small","group":"Alder","contextTokens":32768}`, testkit.AdminEmail, "POST", modelsPath, form)
	if err := contract.SameShape([]byte(answer), "ai-models.json"); err != nil {
		t.Error(err)
	}
	if strings.Contains(answer, "free-form") {
		t.Errorf("a model that cannot answer in a fixed form is listed: %s", answer)
	}
	// The whole form may be sent: what the list does not need is not checked.
	s.want(t, 200, `"models":[`, testkit.AdminEmail, "POST", modelsPath, aiBody(map[string]any{"endpoint": standIn, "model": "", "timeoutSeconds": 1}))
	s.want(t, 403, `"administrators_only"`, testkit.StaffEmail, "POST", modelsPath, form)

	s.wantField(t, "provider", modelsPath, map[string]any{"provider": "other", "endpoint": standIn})
	s.wantField(t, "endpoint", modelsPath, map[string]any{"provider": "local", "endpoint": "ollama"})
	s.wantField(t, "apiKey", modelsPath, map[string]any{"provider": "openai", "endpoint": standIn, "apiKey": "sk-\nexample"})

	// OpenAI lists its models only for a key.
	closed, _ := answering(t, 401)
	s.wantField(t, "apiKey", modelsPath, map[string]any{"provider": "openai", "endpoint": closed, "apiKey": ""})
	s.want(t, 422, "The provider refused this key.", testkit.AdminEmail, "POST", modelsPath, map[string]any{"provider": "openai", "endpoint": closed, "apiKey": "sk-example"})
	none, _ := answering(t, 404)
	s.want(t, 409, `"no_model_list"`, testkit.AdminEmail, "POST", modelsPath, map[string]any{"provider": "bedrock", "endpoint": none, "apiKey": "sk-example"})
	down, _ := answering(t, 502)
	s.want(t, 503, `"provider_unavailable"`, testkit.AdminEmail, "POST", modelsPath, map[string]any{"provider": "local", "endpoint": down})

	// An installation shared by several firms asks nothing of its own machine.
	s.options.AllowPrivateAddresses = false
	s.wantField(t, "endpoint", modelsPath, map[string]any{"provider": "openrouter", "endpoint": strings.Replace(standIn, "http://", "https://", 1)})

	if after := s.fingerprint(t); after != before {
		t.Error("listing changed something")
	}
	if log := s.log.String(); strings.Contains(log, "sk-example") {
		t.Errorf("the log has a key: %s", log)
	}
}

func TestAModelIsCheckedBeforeItIsSaved(t *testing.T) {
	s := newSite(t)
	before := s.fingerprint(t)
	address, fake := aProvider(t)
	form := func(changes map[string]any) map[string]any {
		body := aiBody(map[string]any{"provider": "openrouter", "endpoint": address, "apiKey": "sk-example-typed"})
		for k, v := range changes {
			body[k] = v
		}
		return body
	}
	s.want(t, 204, "", testkit.AdminEmail, "POST", checkPath, form(nil))
	requests := fake.Requests()
	if len(requests) != 1 || requests[0].SchemaName != "model_check" || requests[0].Model != "qwen" || requests[0].Authorization != "Bearer sk-example-typed" {
		t.Fatalf("the provider was asked %+v", requests)
	}
	// Nothing of the firm goes with the question.
	if asked := requests[0].System + requests[0].User; len(asked) > 200 || strings.Contains(asked, "Example Law") {
		t.Errorf("the question: %s", asked)
	}
	s.want(t, 403, `"administrators_only"`, testkit.StaffEmail, "POST", checkPath, form(nil))

	s.wantField(t, "apiKey", checkPath, form(map[string]any{"apiKey": ""}))
	s.wantField(t, "model", checkPath, form(map[string]any{"model": " "}))
	s.wantField(t, "endpoint", checkPath, form(map[string]any{"endpoint": "http://models.example.com/v1"})) // a key in the clear
	if got := len(fake.Requests()); got != 1 {
		t.Errorf("a refused form still asked the provider: %d requests", got)
	}

	for name, c := range map[string]struct {
		answer aifake.Answer
		field  string // or empty for a 503
	}{
		"a refused key":        {aifake.Answer{Status: 401}, "apiKey"},
		"a key without rights": {aifake.Answer{Status: 403}, "apiKey"},
		"no credit":            {aifake.Answer{Status: 402}, "apiKey"},
		"an unknown model":     {aifake.Answer{Status: 404}, "model"},
		"a refused request":    {aifake.Answer{Status: 400}, "model"},
		"words, not JSON":      {aifake.Answer{Content: "I am ready."}, "model"},
		"a refusal":            {aifake.Answer{Refusal: "no"}, "model"},
		"a cut-off answer":     {aifake.Answer{FinishReason: "length"}, "model"},
		"too many requests":    {aifake.Answer{Status: 429}, ""},
		"a server error":       {aifake.Answer{Status: 500}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			address, _ := aProvider(t, c.answer)
			if c.field != "" {
				s.wantField(t, c.field, checkPath, form(map[string]any{"endpoint": address}))
				return
			}
			answer := s.want(t, 503, `"provider_unavailable"`, testkit.AdminEmail, "POST", checkPath, form(map[string]any{"endpoint": address}))
			// The stand-in repeats the key and the request in its error, as a provider may.
			if strings.Contains(answer, "sk-example") || strings.Contains(answer, "model_check") {
				t.Errorf("the answer repeats the provider's: %s", answer)
			}
		})
	}

	if after := s.fingerprint(t); after != before {
		t.Error("checking changed something")
	}
	if log := s.log.String(); strings.Contains(log, "sk-example") {
		t.Errorf("the log has a key: %s", log)
	}
}

// The saved key goes with a list or a check only to the provider and address it was saved for.
func TestTheSavedKeyStaysWithItsAddress(t *testing.T) {
	const saved = "sk-example-saved-key"
	s := newSite(t)
	home, fake := aProvider(t)
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/ai", aiBody(map[string]any{"provider": "openai", "endpoint": home, "apiKey": saved}))

	s.want(t, 204, "", testkit.AdminEmail, "POST", checkPath, aiBody(map[string]any{"provider": "openai", "endpoint": home + "/ "}))
	if requests := fake.Requests(); len(requests) != 1 || requests[0].Authorization != "Bearer "+saved {
		t.Fatalf("the check at the saved address: %+v", requests)
	}

	for name, target := range map[string]map[string]any{
		"another address":  {"provider": "openai"},
		"another provider": {"provider": "openrouter", "endpoint": home},
	} {
		t.Run(name, func(t *testing.T) {
			elsewhere, sent := answering(t, 401)
			if target["endpoint"] == nil {
				target["endpoint"] = elsewhere
			}
			s.wantField(t, "apiKey", checkPath, aiBody(target))
			s.call(t, testkit.AdminEmail, "POST", modelsPath, target)
			if *sent != "" {
				t.Errorf("the saved key was sent: %q", *sent)
			}
		})
	}
	if requests := fake.Requests(); len(requests) != 1 {
		t.Errorf("the saved address was asked %d times, want 1", len(requests))
	}
	// At the saved address the list gets the key too.
	listed, sent := answering(t, 401)
	s.exec(t, "update firms set ai_endpoint = $1", listed)
	s.want(t, 422, "The provider refused this key.", testkit.AdminEmail, "POST", modelsPath, map[string]any{"provider": "openai", "endpoint": listed, "apiKey": ""})
	if *sent != "Bearer "+saved {
		t.Errorf("the list at the saved address was sent %q", *sent)
	}
	if log := fmt.Sprint(s.log.String()); strings.Contains(log, saved) {
		t.Errorf("the log has the key: %s", log)
	}
}
