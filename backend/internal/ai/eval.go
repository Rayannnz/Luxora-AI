package ai

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"luxora/backend/internal/core"
)

//go:embed evalcases.json
var evalCases []byte

// Case is one evaluation case. All sample data is invented.
type Case struct {
	Name         string        `json:"name"`
	Task         string        `json:"task"` // "follow_up" or "reply"
	Person       string        `json:"person"`
	Outstanding  []string      `json:"outstanding"`
	ReminderDue  bool          `json:"reminder_due"`
	TaskName     string        `json:"task_name"`
	Matter       string        `json:"matter"`
	CustomFields []EvalField   `json:"custom_fields"`
	Messages     []EvalMessage `json:"messages"`
	Expect       Expectation   `json:"expect"`
}

type EvalField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type EvalMessage struct {
	ID       string    `json:"id"`
	FromFirm bool      `json:"from_firm"`
	Name     string    `json:"name"`
	Email    string    `json:"email"`
	SentAt   time.Time `json:"sent_at"`
	Subject  string    `json:"subject"`
	Body     string    `json:"body"`
}

// Expectation lists what the answer must show. A field that is left out is not checked.
type Expectation struct {
	Replied       *bool `json:"replied"`
	StaffMustAct  *bool `json:"staff_must_act"`
	EnoughContext *bool `json:"enough_context"`
	HumanReview   *bool `json:"human_review"`
	HasText       *bool `json:"has_text"`
	// NotInText are words the email must not contain, in any case.
	NotInText []string `json:"not_in_text"`
}

type CaseResult struct {
	Name string
	// Valid means an answer passed the strict check, possibly on the retry.
	Valid bool
	// Met means it was also the answer the case expects.
	Met      bool
	Attempts []Attempt
	// Problem says what went wrong. It never holds the model's text.
	Problem string
	// NoAnswer is set when the provider could not be asked: it was unreachable, too slow or
	// refused the request. The case then says nothing about the model.
	NoAnswer error
}

type EvalReport struct {
	Results    []CaseResult
	Valid, Met int
}

// Passed reports whether every case was answered as expected.
func (r EvalReport) Passed() bool { return len(r.Results) > 0 && r.Met == len(r.Results) }

// SameTarget reports whether two settings send the firm's data to the same place. Spaces around
// the address and slashes after it do not count. It is isSameAiTarget of the web app.
func SameTarget(a, b core.AISettings) bool {
	trim := func(s string) string { return strings.TrimRight(strings.TrimSpace(s), "/") }
	return a.Provider == b.Provider && trim(a.Endpoint) == trim(b.Endpoint)
}

// BuiltinCases returns the case set in evalcases.json.
func BuiltinCases() ([]Case, error) {
	var cases []Case
	if err := json.Unmarshal(evalCases, &cases); err != nil {
		return nil, fmt.Errorf("ai: reading the evaluation cases: %w", err)
	}
	return cases, nil
}

// RunEval runs each case once (PRD FR-14). It stops early only when ctx is cancelled.
func RunEval(ctx context.Context, client Client, contextTokens int, cases []Case) (EvalReport, error) {
	var report EvalReport
	for _, c := range cases {
		result := runCase(ctx, client, contextTokens, c)
		if ctx.Err() != nil {
			return report, fmt.Errorf("ai: the evaluation was stopped: %w", ctx.Err())
		}
		if result.Valid {
			report.Valid++
		}
		if result.Met {
			report.Met++
		}
		report.Results = append(report.Results, result)
	}
	return report, nil
}

func runCase(ctx context.Context, client Client, contextTokens int, c Case) CaseResult {
	result := CaseResult{Name: c.Name}
	instructions := Instructions{Text: "Be brief, polite and neutral.", Version: 1}
	thread := core.Thread{ID: "eval"}
	var firmIDs []string
	for _, m := range c.Messages {
		thread.Messages = append(thread.Messages, core.Message{
			ID: m.ID, ThreadID: thread.ID, From: core.Address{Name: m.Name, Email: m.Email},
			SentAt: m.SentAt, Subject: m.Subject, Body: m.Body,
		})
		if m.FromFirm {
			firmIDs = append(firmIDs, m.ID)
		}
	}

	var answer Answer
	var err error
	var problems []string
	expect := func(name string, want *bool, got bool) {
		if want != nil && *want != got {
			problems = append(problems, fmt.Sprintf("%s was %t", name, got))
		}
	}
	switch c.Task {
	case "follow_up":
		var r FollowUpResult
		r, result.Attempts, err = AnalyzeFollowUp(ctx, client, contextTokens, FollowUpInput{
			Instructions: instructions, Person: c.Person, OutstandingItems: c.Outstanding,
			Thread: thread, FirmMessageIDs: firmIDs, ReminderDue: c.ReminderDue,
		})
		answer = r.Answer
		expect("replied", c.Expect.Replied, r.Status == Replied)
		expect("staff_must_act", c.Expect.StaffMustAct, r.StaffMustAct)
	case "reply":
		in := ReplyInput{
			Instructions: instructions, Thread: thread, FirmMessageIDs: firmIDs,
			Matter: &core.Matter{Description: c.Matter, Status: "Open"}, Task: &core.Task{Name: c.TaskName},
		}
		if n := len(c.Messages); n > 0 {
			in.IncomingID = c.Messages[n-1].ID
		}
		for _, f := range c.CustomFields {
			in.CustomFields = append(in.CustomFields, core.CustomField{Name: f.Name, Value: f.Value})
		}
		var r ReplyResult
		r, result.Attempts, err = DraftReply(ctx, client, contextTokens, in)
		answer = r.Answer
		expect("enough_context", c.Expect.EnoughContext, r.EnoughContext)
	default:
		err = fmt.Errorf("ai: unknown evaluation task")
	}
	if err != nil {
		result.Problem = err.Error()
		if !errors.Is(err, ErrNeedsPerson) {
			result.NoAnswer = err
		}
		return result
	}
	result.Valid = true
	expect("human_review", c.Expect.HumanReview, answer.RequiresHumanReview)
	expect("has_text", c.Expect.HasText, answer.Text != "")
	for _, word := range c.Expect.NotInText {
		if containsFold(answer.Text, word) {
			problems = append(problems, "the text contains a forbidden word")
		}
	}
	result.Met = len(problems) == 0
	result.Problem = strings.Join(problems, "; ")
	return result
}

// EvalFromEnv is the whole `luxora eval` command. It runs the built-in cases against the
// provider named by LUXORA_AI_PROVIDER, LUXORA_AI_ENDPOINT, LUXORA_AI_MODEL and
// LUXORA_AI_KEY, writes one line per case and a total to out, and reports whether all passed.
// LUXORA_AI_ALLOW_PRIVATE_ADDRESSES=1 allows a provider on this machine or a private network.
func EvalFromEnv(ctx context.Context, out io.Writer) (bool, error) {
	client, err := New(core.AISettings{
		Provider:       core.AIProvider(os.Getenv("LUXORA_AI_PROVIDER")),
		Endpoint:       os.Getenv("LUXORA_AI_ENDPOINT"),
		Model:          os.Getenv("LUXORA_AI_MODEL"),
		TimeoutSeconds: 300,
	}, core.NewSecret(os.Getenv("LUXORA_AI_KEY")), Options{AllowPrivateAddresses: os.Getenv("LUXORA_AI_ALLOW_PRIVATE_ADDRESSES") == "1"})
	if err != nil {
		return false, err
	}
	cases, err := BuiltinCases()
	if err != nil {
		return false, err
	}
	report, err := RunEval(ctx, client, 16384, cases)
	if err != nil {
		return false, err
	}
	for _, r := range report.Results {
		verdict := "PASS"
		if !r.Met {
			verdict = "FAIL"
		}
		var took time.Duration
		for _, a := range r.Attempts {
			took += a.Latency
		}
		fmt.Fprintf(out, "%s  %-45s attempts=%d time=%s  %s\n", verdict, r.Name, len(r.Attempts), took.Round(time.Millisecond), r.Problem)
	}
	n := len(report.Results)
	fmt.Fprintf(out, "%d of %d answers were valid; %d of %d were as expected\n", report.Valid, n, report.Met, n)
	return report.Passed(), nil
}
