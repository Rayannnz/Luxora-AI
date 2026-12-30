package ai

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"luxora/backend/internal/core"
)

// ContextInput is what the context of a matter's conversations is written from (PRD FR-17).
type ContextInput struct {
	// Matter is what the conversations are about. Only its number and description are sent.
	Matter core.Matter
	// Messages are the emails of the chosen conversations, oldest first. The caller leaves
	// out drafts, and mail from outside that could not be relied on: the model never reads
	// text that a person may not have seen.
	Messages       []core.Message
	FirmMessageIDs []string // the ids of the messages that the firm sent
}

// ContextResult is the context for the firm's own staff. It is the model's text: shown as
// plain text, marked as written by AI, and never sent to anybody.
type ContextResult struct {
	Summary    string
	OpenPoints []string // what is still unanswered or undecided; may be empty
	Evidence   []string // the ids of the messages it rests on
}

const contextSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["summary", "open_points", "evidence"],
  "properties": {
    "summary": {"type": "string"},
    "open_points": {"type": "array", "items": {"type": "string"}},
    "evidence": {"type": "array", "items": {"type": "string"}}
  }
}`

const contextTask = `You help the staff of a law firm get the picture of one matter. The emails below come from several separate email conversations about that matter.
Write for the firm's own staff what was said: who asked for what, what was answered, what was agreed, and where two conversations say different things.
"summary" is plain text of at most 150 words, in short sentences, with no greeting and no heading.
"open_points" lists, in short phrases, what is still unanswered or undecided. It is empty when there is none.
"evidence" lists the ids of the messages your answer rests on: at least one. An id is only what stands between the quotes of id="..." in the first line of a message block.
Use only facts stated in the data. Do not guess. Never state a legal conclusion, an advice, a promise or a deadline that the data does not contain.
Answer only with JSON that matches the schema.`

const (
	maxContextBytes = 2000
	maxOpenPoints   = 12
)

// SummariseConversations writes the context of a matter's conversations. contextTokens is the
// firm's setting. When the emails do not all fit, the oldest are left out and the model is
// told so. The attempts are returned with an error too: record them with RecordCalls either way.
func SummariseConversations(ctx context.Context, client Client, contextTokens int, in ContextInput) (ContextResult, []Attempt, error) {
	if len(in.Messages) == 0 {
		return ContextResult{}, nil, fmt.Errorf("%w: there is no email to read", ErrNeedsPerson)
	}
	f := newFence()
	system := strings.Join([]string{contextTask, f.rules()}, "\n\n")
	user := f.block("matter", fmt.Sprintf("Number: %s\nDescription: %s", in.Matter.DisplayNumber, in.Matter.Description))
	// Every email but the last may be left out for room: an old one first.
	request, shown, err := buildRequest(f, system, user, "matter_context", contextSchema, contextTokens, in.Messages, in.FirmMessageIDs, len(in.Messages)-1)
	if err != nil {
		return ContextResult{}, nil, err
	}
	return run(ctx, client, "matter_context", request, func(content string) (ContextResult, error) {
		return checkContext(content, messageIDs(shown))
	})
}

func checkContext(content string, ids []string) (ContextResult, error) {
	var raw struct {
		Summary    *string  `json:"summary"`
		OpenPoints []string `json:"open_points"`
		Evidence   []string `json:"evidence"`
	}
	if err := decodeStrict(content, &raw); err != nil {
		return ContextResult{}, err
	}
	if raw.Summary == nil || raw.OpenPoints == nil || raw.Evidence == nil {
		return ContextResult{}, invalidAnswer("a required field is missing")
	}
	summary := strings.TrimSpace(*raw.Summary)
	if summary == "" || len(summary) > maxContextBytes {
		return ContextResult{}, invalidAnswer("summary is empty or too long")
	}
	if len(raw.OpenPoints) > maxOpenPoints {
		return ContextResult{}, invalidAnswer("open_points is too long")
	}
	for i, point := range raw.OpenPoints {
		if point = strings.TrimSpace(point); point == "" || len(point) > maxReasonBytes {
			return ContextResult{}, invalidAnswer("open_points has an empty or too long entry")
		}
		raw.OpenPoints[i] = point
	}
	if len(raw.Evidence) == 0 {
		return ContextResult{}, invalidAnswer("evidence is empty")
	}
	for i, id := range raw.Evidence {
		id = strings.Trim(strings.TrimPrefix(strings.TrimSpace(id), "id="), `"'`)
		if !slices.Contains(ids, id) {
			return ContextResult{}, invalidAnswer("evidence names a message that was not supplied")
		}
		raw.Evidence[i] = id
	}
	return ContextResult{Summary: summary, OpenPoints: raw.OpenPoints, Evidence: raw.Evidence}, nil
}
