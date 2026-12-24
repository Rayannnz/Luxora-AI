package ai

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"luxora/backend/internal/core"
)

// Model is one model a provider offers, for the list an administrator chooses from.
type Model struct {
	ID   string `json:"id"`   // what a request names
	Name string `json:"name"` // for people; the id when the provider gives no name
	// Group is the model's maker, for a provider that offers models of several. Empty otherwise.
	Group string `json:"group"`
	// ContextTokens is how much the model reads at once, or 0 when the provider does not say.
	ContextTokens int `json:"contextTokens"`
}

const (
	listTimeout  = 15 * time.Second
	maxListBytes = 16 << 20 // OpenRouter's list has a paragraph about each of several hundred models
)

// ponytail: OpenAI's list names every model it has and says nothing about what each can do,
// so the ones that are not for chat are left out by their names. A new kind of name shows up
// in the list, or is missing from it, until these two patterns are changed. Typing a name by
// hand still works, and Check is the real test of a model.
var (
	openAIChat    = regexp.MustCompile(`^(gpt-|chatgpt-|o[0-9])`)
	openAINotChat = regexp.MustCompile(`audio|realtime|tts|transcribe|image|embedding|instruct|search|moderation`)
)

// ListModels asks the provider which models it offers: GET <address>/models, as OpenAI,
// OpenRouter and Ollama all answer it. The key may be empty, which OpenRouter and a local
// model accept and OpenAI refuses with a StatusError. No firm data is sent.
//
// A model that the provider says cannot answer in a fixed form is left out: every request
// of ours asks for one (see Request.Schema).
func ListModels(ctx context.Context, settings core.AISettings, key core.Secret, options Options) ([]Model, error) {
	to, err := resolve(settings, options)
	if err != nil {
		return nil, err
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, listTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, to.base.JoinPath("models").String(), nil)
	if err != nil {
		return nil, ErrNotConfigured
	}
	if key = core.NewSecret(strings.TrimSpace(key.Reveal())); !key.IsEmpty() {
		request.Header.Set("Authorization", "Bearer "+key.Reveal())
	}
	response, err := to.http.Do(request)
	if err != nil {
		if errors.Is(err, errPrivateAddress) {
			return nil, fmt.Errorf("%w: %v", ErrNotConfigured, errPrivateAddress)
		}
		return nil, connectionError(parent, ctx)
	}
	defer response.Body.Close()
	switch code := response.StatusCode; {
	case code >= 500:
		return nil, fmt.Errorf("%w (status %d)", ErrUnavailable, code)
	case code != http.StatusOK:
		return nil, StatusError{Code: code}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxListBytes))
	if err != nil {
		return nil, connectionError(parent, ctx)
	}
	var list struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			ContextLength int    `json:"context_length"`
			// Only OpenRouter says this. A pointer, so that "does not say" is not "supports nothing".
			SupportedParameters *[]string `json:"supported_parameters"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil, fmt.Errorf("%w (its answer was not a list of models)", ErrUnavailable)
	}

	models := []Model{}
	for _, m := range list.Data {
		routed := strings.Contains(m.ID, "/") // maker/model, as OpenRouter writes it
		switch {
		case m.ID == "":
			continue
		case m.SupportedParameters != nil && !slices.Contains(*m.SupportedParameters, "structured_outputs"):
			continue
		case settings.Provider == core.AIOpenAI && !routed && (!openAIChat.MatchString(m.ID) || openAINotChat.MatchString(m.ID)):
			continue
		}
		model := Model{ID: m.ID, Name: strings.TrimSpace(m.Name), ContextTokens: max(m.ContextLength, 0)}
		// OpenRouter names a model "Maker: Model".
		if maker, name, found := strings.Cut(model.Name, ": "); found {
			model.Group, model.Name = maker, name
		} else if routed {
			model.Group, _, _ = strings.Cut(m.ID, "/")
		}
		if model.Name == "" {
			model.Name = m.ID
		}
		models = append(models, model)
	}
	slices.SortFunc(models, func(a, b Model) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Group), strings.ToLower(b.Group)),
			cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	return models, nil
}

// ErrBadAnswer means the model answered a Check, but not with the JSON that was asked for.
var ErrBadAnswer = errors.New("ai: the answer was not in the form that was asked for")

const checkSchema = `{"type": "object", "additionalProperties": false, "required": ["ok"], "properties": {"ok": {"type": "boolean"}}}`

// Check asks the model one small question, to show an administrator that the address, the
// key and the model work together, and that the model answers in a fixed form. It sends no
// firm data. It says nothing about how well the model writes: that is what RunEval is for.
func Check(ctx context.Context, client Client) error {
	response, err := client.Complete(ctx, Request{
		System: "Answer with the JSON that is asked for, and nothing else.", User: "Say that you are ready.",
		SchemaName: "model_check", Schema: json.RawMessage(checkSchema),
		// Far more than the answer needs: a model that thinks first spends its thinking from this too.
		MaxOutputTokens: 1000,
	})
	if err != nil {
		return err
	}
	var answer struct {
		OK *bool `json:"ok"`
	}
	if decodeStrict(response.Content, &answer) != nil || answer.OK == nil {
		return ErrBadAnswer
	}
	return nil
}
