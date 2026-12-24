// Package ai talks to the AI provider a firm chose: a local model served by Ollama, AWS
// Bedrock, the OpenAI API, or OpenRouter. All four accept the same OpenAI-style chat request,
// so one client serves them; only the address, the model name and the key differ (PRD FR-14).
//
// This file is the contract. Tests run the real client against the stand-in server in aifake.
//
// There is no automatic fallback from one provider to another. A firm that chose a local
// model never has its data sent to a cloud provider because the local model was down.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Client sends one chat request to one provider.
type Client interface {
	// Complete returns the model's answer as text, which should be JSON matching the schema.
	// The caller validates it: the model is never trusted to authorise anything.
	Complete(ctx context.Context, request Request) (Response, error)
}

type Request struct {
	// System holds our instructions. User holds the context, in which all email and Clio text
	// is fenced off as data.
	System string
	User   string
	// SchemaName and Schema describe the JSON the answer must match. Keep the schema to what
	// every provider accepts: type, enum, required, and additionalProperties false.
	SchemaName      string
	Schema          json.RawMessage
	MaxOutputTokens int
}

type Response struct {
	Content          string
	Model            string
	PromptTokens     int
	CompletionTokens int
	Latency          time.Duration
}

var (
	// ErrRefused means the model declined to answer.
	ErrRefused = errors.New("ai: the model refused")
	// ErrTruncated means the answer was cut off before it was complete.
	ErrTruncated = errors.New("ai: the answer was cut off")
	// ErrTimeout means the provider did not answer within the firm's timeout.
	ErrTimeout = errors.New("ai: the provider did not answer in time")
	// ErrUnavailable means the provider could not be reached or returned a server error.
	ErrUnavailable = errors.New("ai: the provider is unavailable")
	// ErrNotConfigured means the firm has no usable AI settings, for example no model name.
	ErrNotConfigured = errors.New("ai: the firm's AI provider is not configured")
)
