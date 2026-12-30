// Package aifake is a stand-in AI provider. It speaks the same chat completions request as
// Ollama, AWS Bedrock and OpenAI, for tests and for a demo with no real provider.
//
//	fake := aifake.New(aifake.Answer{Content: "not json"}, aifake.Answer{}) // invalid, then valid
//	server := httptest.NewServer(fake)
//
// It keeps the requests it receives in memory, so never point real client data at it.
package aifake

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Answer scripts one answer. The zero Answer is the built-in one: valid and plausible.
type Answer struct {
	Content      string // the model's text; empty means the built-in answer
	Refusal      string // sent as message.refusal when set
	FinishReason string // "stop" when empty
	Status       int    // an HTTP error status, sent with a body that repeats the request
	Delay        time.Duration
}

// Request is one request the server received.
type Request struct {
	Authorization string
	Model         string
	System        string
	User          string
	SchemaName    string
	Body          string // the raw JSON
}

const keepRequests = 1000

// Server is an http.Handler, safe for concurrent use.
type Server struct {
	mu       sync.Mutex
	script   []Answer
	requests []Request
}

// New returns a server that gives these answers in order, then the built-in answer forever.
func New(script ...Answer) *Server { return &Server{script: script} }

// Requests returns the latest requests, oldest first.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Models is what the stand-in answers to GET .../models, in the shape of OpenRouter's list:
// two makers, and one model that cannot answer in a fixed form. OpenAI's own list has only the id.
const Models = `{"data": [
	{"id": "stand-in", "name": "Stand-in", "context_length": 16384},
	{"id": "northwind/large", "name": "Northwind: Large", "context_length": 200000, "supported_parameters": ["max_tokens", "structured_outputs"]},
	{"id": "northwind/free-form", "name": "Northwind: Free-form", "context_length": 8192, "supported_parameters": ["max_tokens"]},
	{"id": "alder/small", "name": "Alder: Small", "context_length": 32768, "supported_parameters": ["structured_outputs"]}
]}`

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, Models)
		return
	}
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}
	var in struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		MaxCompletionTokens int `json:"max_completion_tokens"`
		ResponseFormat      struct {
			Type       string `json:"type"`
			JSONSchema struct {
				Name   string          `json:"name"`
				Strict bool            `json:"strict"`
				Schema json.RawMessage `json:"schema"`
			} `json:"json_schema"`
		} `json:"response_format"`
		// What a local model is sent, so that it answers without thinking first.
		ReasoningEffort string `json:"reasoning_effort"`
	}
	// Any other parameter is refused, because not every provider accepts it.
	d := json.NewDecoder(strings.NewReader(string(body)))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || in.Model == "" || in.MaxCompletionTokens <= 0 || len(in.Messages) != 2 ||
		in.Messages[0].Role != "system" || in.Messages[1].Role != "user" ||
		in.ResponseFormat.Type != "json_schema" || !in.ResponseFormat.JSONSchema.Strict ||
		(in.ReasoningEffort != "" && in.ReasoningEffort != "none") {
		http.Error(w, "unsupported request", http.StatusBadRequest)
		return
	}
	request := Request{
		Authorization: r.Header.Get("Authorization"), Model: in.Model,
		System: in.Messages[0].Content, User: in.Messages[1].Content,
		SchemaName: in.ResponseFormat.JSONSchema.Name, Body: string(body),
	}

	s.mu.Lock()
	s.requests = append(s.requests, request)
	if len(s.requests) > keepRequests {
		s.requests = slices.Clone(s.requests[1:])
	}
	var answer Answer
	if len(s.script) > 0 {
		answer, s.script = s.script[0], s.script[1:]
	}
	s.mu.Unlock()

	if answer.Delay > 0 {
		select {
		case <-time.After(answer.Delay):
		case <-r.Context().Done():
			return
		}
	}
	if answer.Status != 0 {
		// Real providers can repeat the key or the prompt in an error. Callers must not pass it on.
		http.Error(w, request.Authorization+"\n"+request.Body, answer.Status)
		return
	}
	message := map[string]any{"role": "assistant", "content": answer.Content, "refusal": nil}
	if answer.Refusal != "" {
		message["content"], message["refusal"] = nil, answer.Refusal
	} else if answer.Content == "" {
		message["content"] = builtin(request)
	}
	finish := answer.FinishReason
	if finish == "" {
		finish = "stop"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "chat.completion", "model": in.Model,
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}},
		"usage":   map[string]int{"prompt_tokens": len(body) / 4, "completion_tokens": 80},
	})
}

// The opening line of a message block, as internal/ai writes it.
var messageLine = regexp.MustCompile(`(?m)^<<<DATA ([0-9a-f]{32}) message id="([^"]+)" sent_by=(\w+)`)

// builtin answers from the structure of the conversation alone. It does not read the emails,
// so it calls any later message a reply.
func builtin(r Request) string {
	if r.SchemaName == "model_check" {
		return `{"ok": true}`
	}
	var ids, sides []string
	boundary := ""
	for _, m := range messageLine.FindAllStringSubmatch(r.User, -1) {
		if boundary == "" {
			boundary = m[1]
		}
		if m[1] == boundary {
			ids, sides = append(ids, m[2]), append(sides, m[3])
		}
	}
	if len(ids) == 0 {
		return "{}"
	}
	last := len(ids) - 1
	if r.SchemaName == "matter_context" {
		out, _ := json.Marshal(map[string]any{
			"summary": "The firm asked the other side for documents in these conversations and reminded them. " +
				"This is the stand-in model, which does not read the emails: a real model says here who asked for what, what was answered and what was agreed.",
			"open_points": []string{"Whether the firm's latest request was answered."},
			"evidence":    []string{ids[last]},
		})
		return string(out)
	}
	answer := map[string]any{
		"evidence": []string{ids[last]}, "missing_or_conflicting": []string{},
		"confidence": 0.9, "requires_human_review": false, "text": "",
	}
	switch r.SchemaName {
	case "follow_up_analysis":
		answer["reply_status"], answer["staff_must_act"], answer["reply_summary"] = "no_reply", false, ""
		answer["reason"] = "Nobody has written since the firm's last message."
		if sides[last] != "firm" {
			answer["reply_status"], answer["staff_must_act"] = "replied", true
			answer["reply_summary"] = "The other party answered the firm's request."
			answer["reason"] = "There is a message after the firm's last message."
		} else if strings.HasPrefix(r.User, "Reminder due: yes") {
			answer["text"] = "We are following up on the outstanding items from our earlier email. Would you please let us know the current status?"
		}
	case "reply_draft":
		answer["enough_context"] = true
		answer["reason"] = "The email can be acknowledged from the conversation alone."
		answer["text"] = "Thank you for your email, which we have received. We are reviewing it with the file."
	}
	out, _ := json.Marshal(answer)
	return string(out)
}
