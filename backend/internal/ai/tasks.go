package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
)

// ErrNeedsPerson means asking again will not help: queue the item for a person. It covers two
// invalid answers in a row, a refusal, an answer that was cut off, and a conversation that
// cannot be sent. Other errors (ErrTimeout, ErrUnavailable, a StatusError) may pass: retry
// the job later, and queue the item for a person when the retries run out. No error ever
// means "no reminder needed".
var ErrNeedsPerson = errors.New("ai: a person must handle this")

// WhyNeedsPerson says why err is ErrNeedsPerson: the rule the last answer broke, that the model
// refused, or that the conversation could not be sent. Every such text is our own and fixed,
// never the model's, so it may be shown to staff and logged. It is empty for any other error.
func WhyNeedsPerson(err error) string {
	if !errors.Is(err, ErrNeedsPerson) {
		return ""
	}
	why := err.Error()
	if i := strings.Index(why, ErrNeedsPerson.Error()+": "); i >= 0 {
		why = why[i+len(ErrNeedsPerson.Error())+2:]
	}
	why = strings.TrimPrefix(why, "ai: ")
	if rule, isRule := strings.CutPrefix(why, "invalid answer: "); isRule {
		return "its answer was rejected twice, the last time because " + rule
	}
	return why
}

// Attempt is the record of one call to the provider. It holds no prompt and no answer.
type Attempt struct {
	Purpose          string // "follow_up" or "email_reply"
	Number           int    // 1, or 2 for the retry
	Outcome          string // a value the ai_calls.outcome column accepts
	PromptTokens     int    // 0 when the provider did not say
	CompletionTokens int
	Latency          time.Duration
}

// maxAttempts is one call and one retry on an invalid answer (PRD FR-14).
const maxAttempts = 2

// ReplyStatus says what happened in the thread after the firm's last message.
type ReplyStatus string

const (
	NoReply        ReplyStatus = "no_reply"  // nobody else has written
	Replied        ReplyStatus = "replied"   // the other party replied about the outstanding items
	UnrelatedReply ReplyStatus = "unrelated" // someone wrote, but not about the outstanding items
	AutomaticReply ReplyStatus = "automatic" // only an out-of-office or similar automatic message
)

// FollowUpInput is everything the follow-up analysis is given. It has no place for a Clio
// task description on purpose: staff keep internal notes, amounts and names there, and they
// must not reach an email. Do not copy any of it into OutstandingItems.
type FollowUpInput struct {
	Instructions     Instructions
	Person           string // who is being followed up
	OutstandingItems []string
	Thread           core.Thread // the whole conversation, oldest first; drafts are ignored
	FirmMessageIDs   []string    // the ids of the messages that the firm sent
	// ReminderDue is the backend's decision. Text is written only when it is true.
	ReminderDue bool
	// SignOffLine and Footer are never sent to the model. An answer that repeats them is invalid.
	SignOffLine string
	Footer      string
}

type FollowUpResult struct {
	Answer
	Status ReplyStatus
	// StaffMustAct and ReplySummary describe the reply, and are set only when Status is Replied.
	StaffMustAct bool
	ReplySummary string
}

const followUpSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["evidence", "reason", "reply_status", "staff_must_act", "reply_summary", "text", "missing_or_conflicting", "confidence", "requires_human_review"],
  "properties": {
    "evidence": {"type": "array", "items": {"type": "string"}},
    "reason": {"type": "string"},
    "reply_status": {"type": "string", "enum": ["no_reply", "replied", "unrelated", "automatic"]},
    "staff_must_act": {"type": "boolean"},
    "reply_summary": {"type": "string"},
    "text": {"type": "string"},
    "missing_or_conflicting": {"type": "array", "items": {"type": "string"}},
    "confidence": {"type": "number"},
    "requires_human_review": {"type": "boolean"}
  }
}`

const followUpTask = `You help a law firm follow up on items it asked for by email. Read the conversation and decide what happened after the firm's last message.
"reply_status" is one of:
- "no_reply": there is no message with sent_by=other_party after the firm's last message.
- "replied": the other party, or someone from their office, wrote about the outstanding items after the firm's last message. A partial answer, a question or a refusal about those items counts.
- "unrelated": someone wrote after the firm's last message, but only about another matter or subject.
- "automatic": the only later messages are automatic, such as an out-of-office notice.
When reply_status is not "no_reply", "evidence" must include the later message that shows it.
"staff_must_act" is true only when reply_status is "replied" and the reply needs someone at the firm to do something.
"reply_summary" is one sentence saying what the reply says when reply_status is "replied", and an empty string otherwise.
"text" is a reminder. Write it only when the user message says a reminder is due and reply_status is not "replied": say what is being followed up and politely ask for an update. Otherwise "text" is an empty string. Never mention an amount of money or a staff member's name.`

// AnalyzeFollowUp reads a follow-up conversation (PRD section 6A, steps 5 and 8).
// contextTokens is the firm's setting. The attempts are returned with an error too: record
// them with RecordCalls either way.
func AnalyzeFollowUp(ctx context.Context, client Client, contextTokens int, in FollowUpInput) (FollowUpResult, []Attempt, error) {
	messages := sentMessages(in.Thread)
	firmLast := lastFrom(messages, in.FirmMessageIDs)
	if firmLast < 0 {
		return FollowUpResult{}, nil, fmt.Errorf("%w: the conversation has no message from the firm", ErrNeedsPerson)
	}
	if len(in.OutstandingItems) == 0 {
		return FollowUpResult{}, nil, fmt.Errorf("%w: there are no outstanding items", ErrNeedsPerson)
	}

	f := newFence()
	system := strings.Join([]string{followUpTask, commonRules, f.rules(), instructionText(in.Instructions)}, "\n\n")
	due := "no"
	if in.ReminderDue {
		due = "yes"
	}
	user := "Reminder due: " + due + "\n" +
		f.block("person being followed up", in.Person) +
		f.block("outstanding items", "- "+strings.Join(in.OutstandingItems, "\n- "))
	request, shown, err := buildRequest(f, system, user, "follow_up_analysis", followUpSchema, contextTokens, messages, in.FirmMessageIDs, firmLast)
	if err != nil {
		return FollowUpResult{}, nil, err
	}

	// Messages after the firm's last one are never dropped, so this is complete.
	var later []string
	for _, m := range messages[firmLast+1:] {
		later = append(later, m.ID)
	}
	style := textRules{signOff: in.SignOffLine, footer: in.Footer, noAmounts: true}
	return run(ctx, client, "follow_up", request, func(content string) (FollowUpResult, error) {
		return checkFollowUp(content, messageIDs(shown), later, in.ReminderDue, style)
	})
}

func checkFollowUp(content string, ids, later []string, reminderDue bool, style textRules) (FollowUpResult, error) {
	var raw struct {
		commonFields
		ReplyStatus  *ReplyStatus `json:"reply_status"`
		StaffMustAct *bool        `json:"staff_must_act"`
		ReplySummary *string      `json:"reply_summary"`
	}
	var none FollowUpResult
	if err := decodeStrict(content, &raw); err != nil {
		return none, err
	}
	answer, err := checkCommon(raw.commonFields, ids, style)
	if err != nil {
		return none, err
	}
	if raw.ReplyStatus == nil || raw.StaffMustAct == nil || raw.ReplySummary == nil {
		return none, invalidAnswer("a required field is missing")
	}
	status, summary := *raw.ReplyStatus, strings.TrimSpace(*raw.ReplySummary)
	if !slices.Contains([]ReplyStatus{NoReply, Replied, UnrelatedReply, AutomaticReply}, status) {
		return none, invalidAnswer("reply_status is not one of the allowed values")
	}

	// The backend knows whether anyone wrote after the firm; the model only says what it means.
	if status == NoReply && len(later) > 0 {
		return none, invalidAnswer("reply_status is no_reply but there are messages after the firm's last message")
	}
	if status != NoReply && !slices.ContainsFunc(answer.Evidence, func(id string) bool { return slices.Contains(later, id) }) {
		return none, invalidAnswer("evidence does not name a message after the firm's last message")
	}
	if status == Replied {
		if summary == "" || len(summary) > maxTextBytes || countSentences(summary) > 1 {
			return none, invalidAnswer("reply_summary is not one short sentence")
		}
	} else if summary != "" || *raw.StaffMustAct {
		return none, invalidAnswer("reply_summary or staff_must_act is set without a reply")
	}

	if (status == Replied || !reminderDue) && answer.Text != "" {
		return none, invalidAnswer("text must be empty because no reminder is to be written")
	}
	if status != Replied && reminderDue && answer.Text == "" && !answer.RequiresHumanReview {
		return none, invalidAnswer("text is empty although a reminder is due")
	}
	return FollowUpResult{Answer: answer, Status: status, StaffMustAct: *raw.StaffMustAct, ReplySummary: summary}, nil
}

// ReplyInput is everything the reply drafting is given.
type ReplyInput struct {
	Instructions   Instructions
	Thread         core.Thread // the whole conversation, oldest first; drafts are ignored
	IncomingID     string      // the message to answer
	FirmMessageIDs []string    // the ids of the messages that the firm sent
	// Task and Matter are what the email was matched to; nil when there is none. The task's
	// description and assignee are not sent: they hold internal notes and staff names.
	Task      *core.Task
	DueStatus core.DueStatus
	Matter    *core.Matter
	// CustomFields are the only matter fields sent. Leave out fields staff use for notes,
	// such as SPECIAL INSTRUCTIONS. Matter.CustomFields is ignored.
	CustomFields []core.CustomField
	// SignOffLine and Footer are never sent to the model. An answer that repeats them is invalid.
	SignOffLine string
	Footer      string
	// Unread is true when the answer may be sent without a person reading it first (PRD
	// FR-09). Then the task's name and dates, the due status and the matter's description
	// and status are left out: they are the firm's own words about its work, and the other
	// side could simply ask for them. The matter's number and the chosen fields are sent.
	Unread bool
}

type ReplyResult struct {
	Answer
	// EnoughContext is false when the model could not write a reply from what it was given.
	// Text is then empty and RequiresHumanReview is true.
	EnoughContext bool
}

const replySchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["evidence", "reason", "enough_context", "text", "missing_or_conflicting", "confidence", "requires_human_review"],
  "properties": {
    "evidence": {"type": "array", "items": {"type": "string"}},
    "reason": {"type": "string"},
    "enough_context": {"type": "boolean"},
    "text": {"type": "string"},
    "missing_or_conflicting": {"type": "array", "items": {"type": "string"}},
    "confidence": {"type": "number"},
    "requires_human_review": {"type": "boolean"}
  }
}`

// The firm has one set of instructions, and it is written for reminders ("say what is being
// followed up and ask for an update"). With a real model every answer then ended with a
// request for an update, also after the other side had reported the thing as delivered
// (28 December 2026). So the task says that an answer is not a reminder; it stands above the
// firm's instructions, which lose where the two conflict.
const replyTask = `You help a law firm answer email. Write the reply to the one email named in the user message, using the conversation and the firm's records.
"enough_context" is true only when the data contains what a correct reply needs. When it is false, "text" is an empty string, "missing_or_conflicting" says what is missing, and "requires_human_review" is true.
When "enough_context" is true, "text" is the reply.
The reply answers what that email asks, and stops there. It is an answer, not a reminder: do not ask for an update and do not repeat a request the firm made earlier, even where the firm's instructions below describe a reminder. Ask a question only when the reply cannot be given without its answer.
Do not reveal internal notes or the names of staff.`

// DraftReply writes a short reply to an incoming email (PRD Workflow A, step 9).
// contextTokens is the firm's setting. The attempts are returned with an error too: record
// them with RecordCalls either way.
func DraftReply(ctx context.Context, client Client, contextTokens int, in ReplyInput) (ReplyResult, []Attempt, error) {
	messages := sentMessages(in.Thread)
	keep := lastFrom(messages, []string{in.IncomingID})
	if keep < 0 {
		return ReplyResult{}, nil, fmt.Errorf("%w: the email to answer is not in the conversation", ErrNeedsPerson)
	}
	if firmLast := lastFrom(messages, in.FirmMessageIDs); firmLast >= 0 {
		keep = min(keep, firmLast)
	}

	f := newFence()
	system := strings.Join([]string{replyTask, commonRules, f.rules(), instructionText(in.Instructions)}, "\n\n")
	user := fmt.Sprintf("The email to answer is the message with id=%q.\n", in.IncomingID)
	if in.Task != nil && !in.Unread {
		task := "Name: " + in.Task.Name
		if in.Task.DueDate != nil {
			task += "\nDue date: " + in.Task.DueDate.String()
		}
		if in.DueStatus != "" {
			task += "\nDue status: " + string(in.DueStatus)
		}
		user += f.block("matched task", task)
	}
	switch {
	case in.Matter != nil && in.Unread:
		user += f.block("matched matter", "Number: "+in.Matter.DisplayNumber)
	case in.Matter != nil:
		user += f.block("matched matter", fmt.Sprintf("Number: %s\nDescription: %s\nStatus: %s",
			in.Matter.DisplayNumber, in.Matter.Description, in.Matter.Status))
	}
	for _, field := range in.CustomFields {
		user += f.block("matter field", field.Name+": "+field.Value)
	}
	request, shown, err := buildRequest(f, system, user, "reply_draft", replySchema, contextTokens, messages, in.FirmMessageIDs, keep)
	if err != nil {
		return ReplyResult{}, nil, err
	}
	style := textRules{signOff: in.SignOffLine, footer: in.Footer}
	return run(ctx, client, "email_reply", request, func(content string) (ReplyResult, error) {
		return checkReply(content, messageIDs(shown), style)
	})
}

func checkReply(content string, ids []string, style textRules) (ReplyResult, error) {
	var raw struct {
		commonFields
		EnoughContext *bool `json:"enough_context"`
	}
	if err := decodeStrict(content, &raw); err != nil {
		return ReplyResult{}, err
	}
	answer, err := checkCommon(raw.commonFields, ids, style)
	if err != nil {
		return ReplyResult{}, err
	}
	switch {
	case raw.EnoughContext == nil:
		return ReplyResult{}, invalidAnswer("a required field is missing")
	case *raw.EnoughContext && answer.Text == "":
		return ReplyResult{}, invalidAnswer("text is empty although enough_context is true")
	case !*raw.EnoughContext && answer.Text != "":
		return ReplyResult{}, invalidAnswer("text must be empty when enough_context is false")
	case !*raw.EnoughContext:
		answer.RequiresHumanReview = true
	}
	return ReplyResult{Answer: answer, EnoughContext: *raw.EnoughContext}, nil
}

func messageIDs(messages []core.Message) []string {
	ids := make([]string, len(messages))
	for i, m := range messages {
		ids[i] = m.ID
	}
	return ids
}

// retryNoteTokens leaves room for the sentence that the retry adds to the system message.
const retryNoteTokens = 60

func buildRequest(f fence, system, user, schemaName, schema string, contextTokens int, messages []core.Message, firmIDs []string, keep int) (Request, []core.Message, error) {
	output := outputTokens(contextTokens)
	budget := contextTokens - output - retryNoteTokens - estimateTokens(system) - estimateTokens(user) - estimateTokens(schema)
	thread, shown, ok := f.fitThread(messages, firmIDs, keep, budget)
	if !ok {
		return Request{}, nil, fmt.Errorf("%w: the conversation does not fit the firm's context size", ErrNeedsPerson)
	}
	// The rules package holds such a conversation for staff before it gets here. This is the
	// second lock on the same door: the model never reads text that a person may not have seen.
	for _, m := range shown {
		if m.BodyUncertain && !slices.Contains(firmIDs, m.ID) {
			return Request{}, nil, fmt.Errorf("%w: a message in the conversation could not be read as a person sees it", ErrNeedsPerson)
		}
	}
	return Request{
		System: system, User: user + "The conversation, oldest message first:\n" + thread,
		SchemaName: schemaName, Schema: json.RawMessage(schema), MaxOutputTokens: output,
	}, shown, nil
}

// run calls the model, checks the answer, and asks once more when the answer is invalid.
func run[T any](ctx context.Context, client Client, purpose string, request Request, check func(string) (T, error)) (T, []Attempt, error) {
	var none T
	var attempts []Attempt
	system := request.System
	for number := 1; ; number++ {
		response, err := client.Complete(ctx, request)
		attempt := Attempt{
			Purpose: purpose, Number: number, Outcome: "ok", Latency: response.Latency,
			PromptTokens: response.PromptTokens, CompletionTokens: response.CompletionTokens,
		}
		if err != nil {
			switch {
			case errors.Is(err, ErrRefused):
				attempt.Outcome, err = "refused", fmt.Errorf("%w: %w", ErrNeedsPerson, err)
			case errors.Is(err, ErrTruncated):
				attempt.Outcome, err = "truncated", fmt.Errorf("%w: %w", ErrNeedsPerson, err)
			case errors.Is(err, ErrTimeout):
				attempt.Outcome = "timeout"
			default:
				attempt.Outcome = "error"
			}
			return none, append(attempts, attempt), err
		}
		result, err := check(response.Content)
		if err == nil {
			return result, append(attempts, attempt), nil
		}
		attempt.Outcome = "invalid_output"
		attempts = append(attempts, attempt)
		if number == maxAttempts {
			return none, attempts, fmt.Errorf("%w: %w", ErrNeedsPerson, err)
		}
		request.System = system + "\n\nYour previous answer was rejected. " + err.Error() + ". Answer again and follow every rule."
	}
}

// RecordCalls writes the attempts to ai_calls for the firm the transaction belongs to.
// Record failed attempts too, in a transaction that commits. reviewItemID may be empty.
func RecordCalls(ctx context.Context, tx pgx.Tx, settings core.AISettings, attempts []Attempt, reviewItemID string) error {
	for _, a := range attempts {
		_, err := tx.Exec(ctx, `
			insert into ai_calls
				(firm_id, purpose, provider, model, prompt_tokens, completion_tokens, latency_ms, outcome, attempt, review_item_id)
			values (current_firm(), $1, $2, $3, nullif($4::int, 0), nullif($5::int, 0), $6, $7, $8, nullif($9::text, '')::uuid)`,
			a.Purpose, string(settings.Provider), settings.Model, a.PromptTokens, a.CompletionTokens,
			a.Latency.Milliseconds(), a.Outcome, a.Number, reviewItemID)
		if err != nil {
			return fmt.Errorf("ai: recording a call: %w", err)
		}
	}
	return nil
}
