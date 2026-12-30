package ai

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db/dbtest"
)

// What the model says about a matter's conversations is shown to staff, so it is checked like an
// answer: complete, short enough, and resting on emails that were really supplied.
func TestTheContextOfAMatterIsChecked(t *testing.T) {
	good := fields{"summary": " Dana asked for the survey. ", "open_points": []string{" The survey "}, "evidence": []string{`id="o1"`}}
	in := ContextInput{Matter: core.Matter{DisplayNumber: "00012"}, Messages: []core.Message{msg("f1", "Hello."), msg("o1", "Did you get the survey?")}, FirmMessageIDs: []string{"f1"}}
	for name, c := range map[string]struct {
		change fields
		says   string // of the note to the model; empty when the answer is good
	}{
		"a good one":                     {nil, ""},
		"nothing open":                   {fields{"open_points": []string{}}, ""},
		"no summary":                     {fields{"summary": "DELETE"}, "a required field is missing"},
		"a blank summary":                {fields{"summary": "  "}, "summary is empty or too long"},
		"a summary that is too long":     {fields{"summary": strings.Repeat("a", maxContextBytes+1)}, "summary is empty or too long"},
		"too many open points":           {fields{"open_points": strings.Split(strings.Repeat("a ", maxOpenPoints)+"a", " ")}, "open_points is too long"},
		"a blank open point":             {fields{"open_points": []string{"a", " "}}, "open_points has an empty or too long entry"},
		"an open point that is too long": {fields{"open_points": []string{strings.Repeat("a", maxReasonBytes+1)}}, "open_points has an empty or too long entry"},
		"no evidence":                    {fields{"evidence": []string{}}, "evidence is empty"},
		"evidence that was not supplied": {fields{"evidence": []string{"o1", "o2"}}, "evidence names a message that was not supplied"},
		"a field that was not asked for": {fields{"advice": "Sue."}, "schema"},
	} {
		t.Run(name, func(t *testing.T) {
			client, fake := start(t, aifake.Answer{Content: good.with(c.change)}, aifake.Answer{Content: good.with(nil)})
			got, attempts, err := SummariseConversations(t.Context(), client, contextTokens, in)
			if err != nil || got.Summary != "Dana asked for the survey." || len(got.Evidence) != 1 || got.Evidence[0] != "o1" || len(got.OpenPoints) == 1 && got.OpenPoints[0] != "The survey" {
				t.Errorf("got %+v, %v", got, err)
			}
			requests := fake.Requests()
			if c.says == "" {
				if outcomes(attempts) != "ok" || len(requests) != 1 {
					t.Errorf("a good answer: %s", outcomes(attempts))
				}
				return
			}
			if len(attempts) != 2 || attempts[0].Outcome != "invalid_output" || attempts[1].Outcome != "ok" {
				t.Errorf("attempts: %+v, want an invalid one and a good one", attempts)
			}
			if len(requests) != 2 || c.says != "schema" && !strings.Contains(requests[1].System, c.says) {
				t.Errorf("the model was not told %q", c.says)
			}
		})
	}
}

func TestAContextThatCannotBeAskedFor(t *testing.T) {
	client, fake := start(t)
	uncertain := msg("o1", "Hidden words.")
	uncertain.BodyUncertain = true
	for name, messages := range map[string][]core.Message{"no email": nil, "an email a person may see differently": {uncertain}} {
		got, attempts, err := SummariseConversations(t.Context(), client, contextTokens, ContextInput{Messages: messages})
		if !errors.Is(err, ErrNeedsPerson) || got.Summary != "" || len(attempts) != 0 {
			t.Errorf("%s: %+v, %d attempts, %v", name, got, len(attempts), err)
		}
	}
	if n := len(fake.Requests()); n != 0 {
		t.Errorf("the model was asked %d times", n)
	}
}

func TestPublicAddressesAreDialled(t *testing.T) {
	for address, refused := range map[string]bool{"203.0.114.7:443": false, "[2606:4700::1111]:443": false, "10.0.0.1:443": true, "[::1]:443": true, "a name:443": true, "": true} {
		if err := refusePrivate("tcp", address, nil); errors.Is(err, errPrivateAddress) != refused || !refused && err != nil {
			t.Errorf("%q: %v", address, err)
		}
	}
}

func TestATaskThatTheEvaluationDoesNotKnow(t *testing.T) {
	client, fake := start(t)
	report, err := RunEval(t.Context(), client, contextTokens, []Case{{Name: "c", Task: "translate"}})
	if err != nil || len(report.Results) != 1 || report.Results[0].NoAnswer == nil || report.Results[0].Valid || report.Passed() || len(fake.Requests()) != 0 {
		t.Errorf("got %+v, %v after %d requests", report, err, len(fake.Requests()))
	}
}

func TestAnEvaluationThatIsStoppedGivesNoVerdict(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	fake := aifake.New()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stop(); fake.ServeHTTP(w, r) }))
	t.Cleanup(server.Close)
	for name, value := range map[string]string{"PROVIDER": "local", "ENDPOINT": server.URL, "MODEL": "demo", "KEY": "", "ALLOW_PRIVATE_ADDRESSES": "1"} {
		t.Setenv("LUXORA_AI_"+name, value)
	}
	var out bytes.Buffer
	if passed, err := EvalFromEnv(ctx, &out); passed || !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Errorf("got %t, %v and %q", passed, err, out.String())
	}
}

// An address where nobody answers, or an answer that breaks off, is an outage and not an empty list.
func TestAListOfModelsThatDoesNotArrive(t *testing.T) {
	brokenOff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte(`{"data":[{"id":"half"`))
	}))
	t.Cleanup(brokenOff.Close)
	for name, endpoint := range map[string]string{
		"nobody answers":        "http://127.0.0.1:1/v1",
		"the answer breaks off": brokenOff.URL,
	} {
		if models, err := ListModels(t.Context(), core.AISettings{Provider: core.AILocal, Endpoint: endpoint}, core.Secret{}, onThisMachine); !errors.Is(err, ErrUnavailable) || models != nil {
			t.Errorf("%s: %v, %v; want ErrUnavailable", name, models, err)
		}
	}
}

// Without a slot the model is not asked, so a fault must not pass for "all taken", which waits, or
// for a slot.
func TestASlotThatTheDatabaseRefuses(t *testing.T) {
	d := dbtest.New(t)
	firm := d.Firm(t, "Firm A")
	settings := core.AISettings{ConcurrentJobs: 1, TimeoutSeconds: 5}
	exec := func(statement string) {
		t.Helper()
		if _, err := d.Owner.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	held, ok, err := AcquireSlot(t.Context(), d.App, firm, settings)
	if err != nil || !ok {
		t.Fatalf("%t, %v", ok, err)
	}
	exec(`create function refuse() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$;
		create trigger refuse before delete on ai_leases for each statement execute function refuse()`)
	if err := held.Release(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "ai: freeing a slot: ") {
		t.Errorf("releasing: %v", err)
	}
	if slot, ok, err := AcquireSlot(t.Context(), d.App, firm, settings); slot != nil || ok || err == nil || !strings.HasPrefix(err.Error(), "ai: taking a slot: ") {
		t.Errorf("taking: %v, %t, %v", slot, ok, err)
	}
	exec("drop trigger refuse on ai_leases")
	if _, ok, err := AcquireSlot(t.Context(), d.App, firm, settings); ok || err != nil {
		t.Errorf("the slot that was not released is free: %t, %v", ok, err)
	}
	if err := held.Release(t.Context()); err != nil {
		t.Error(err)
	}
	if _, ok, err := AcquireSlot(t.Context(), d.App, firm, settings); !ok || err != nil {
		t.Errorf("after the release: %t, %v", ok, err)
	}
}
