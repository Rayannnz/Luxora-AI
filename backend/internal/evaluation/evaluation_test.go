package evaluation_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/evaluation"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/testkit"
)

type world struct {
	*testkit.World
	ctx   context.Context // jobs inserted with it are queued, and worked once work was called
	alex  core.User
	model *aifake.Server
}

// newWorld is a firm whose AI provider gives these answers first.
func newWorld(t *testing.T, script ...aifake.Answer) *world {
	w := &world{World: testkit.New(t, time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)), model: aifake.New(script...)} // at night: an evaluation does not wait
	server := httptest.NewServer(w.model)
	t.Cleanup(server.Close)
	w.exec(t, "update firms set ai_endpoint = $1", server.URL+"/v1")
	w.alex = core.User{ID: w.AdminID, FirmID: w.FirmID, Name: "Alex Morgan", Role: core.RoleAdministrator}
	client, err := queue.New(w.DB.App, queue.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w.ctx = queue.WithClient(context.Background(), client)
	return w
}

func (w *world) work(t *testing.T) {
	workers := river.NewWorkers()
	evaluation.Register(workers, evaluation.Deps{Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	w.StartWorkers(t, workers)
}

func (w *world) start() error {
	return db.WithFirm(w.ctx, w.DB.App, w.FirmID, func(tx pgx.Tx) error { return evaluation.Start(w.ctx, tx, w.alex, w.Clock.Now()) })
}

func (w *world) mustStart(t *testing.T) {
	t.Helper()
	if err := w.start(); err != nil {
		t.Fatal(err)
	}
}

func (w *world) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	if _, err := w.DB.Owner.Exec(context.Background(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

func (w *world) one(t *testing.T, query string) (out string) {
	t.Helper()
	if err := w.DB.Owner.QueryRow(context.Background(), "select coalesce(("+query+")::text, 'null')").Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// latest is the newest run, as the settings screen shows it.
func (w *world) latest(t *testing.T) evaluation.Run {
	t.Helper()
	settings := w.Firm(t).AI
	var runs []evaluation.Run
	w.InFirm(t, func(tx pgx.Tx) (err error) {
		runs, err = evaluation.Latest(context.Background(), tx, settings)
		return err
	})
	if len(runs) == 0 {
		t.Fatal("no run")
	}
	return runs[0]
}

// untilDone lets the job's later attempts run now.
func (w *world) untilDone(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); w.Jobs(t, "ai_evaluation", "completed") == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the evaluation did not end")
		}
		w.RunWaitingJobsNow(t)
		w.WaitForJobs(t)
	}
}

func TestWhichProviderCanBeEvaluated(t *testing.T) {
	for _, c := range []struct {
		name, settings string
		ok             bool
	}{
		{"a local model", "ai_provider = 'local', ai_model = 'm', ai_endpoint = 'http://ollama.example/v1'", true},
		{"a local model without its name", "ai_provider = 'local', ai_model = '', ai_endpoint = 'http://ollama.example/v1'", false},
		{"a local model without an address", "ai_provider = 'local', ai_model = 'm', ai_endpoint = ''", false},
		{"OpenAI without a key", "ai_provider = 'openai', ai_model = 'm', ai_endpoint = ''", false},
		{"OpenAI with a key, at its usual address", "ai_provider = 'openai', ai_model = 'm', ai_endpoint = '', ai_key_encrypted = 'x'", true},
		{"Bedrock without a key", "ai_provider = 'bedrock', ai_model = 'm', ai_endpoint = 'https://bedrock.example/v1'", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.exec(t, "update firms set "+c.settings)
			err := w.start()
			if c.ok && err != nil || !c.ok && !errors.Is(err, evaluation.ErrNoProvider) {
				t.Errorf("got %v", err)
			}
			want := map[bool]string{true: "1 1 Alex Morgan", false: "0 0 "}[c.ok]
			if got := w.one(t, `select concat_ws(' ', (select count(*) from ai_evaluations), (select count(*) from river.river_job),
				coalesce((select string_agg(actor_name, ',') from audit_events where event_type = 'ai.evaluation_started'), ''))`); got != want {
				t.Errorf("runs, jobs and who started it: %q, want %q", got, want)
			}
		})
	}
}

func TestTwoAdministratorsStartAtOnce(t *testing.T) {
	w := newWorld(t)
	var group sync.WaitGroup
	results := make(chan error, 6)
	for range cap(results) {
		group.Go(func() { results <- w.start() })
	}
	group.Wait()
	close(results)
	started := 0
	for err := range results {
		if err == nil {
			started++
		} else if !errors.Is(err, evaluation.ErrRunning) {
			t.Error(err)
		}
	}
	if got := w.one(t, "select (select count(*) from ai_evaluations) || ' ' || (select count(*) from river.river_job)"); started != 1 || got != "1 1" {
		t.Errorf("%d started; runs and jobs: %s; want one", started, got)
	}
}

// PRD FR-14: an invalid answer gets one retry, then the case has failed. The run goes on.
func TestAnInvalidAnswerIsAFailedCaseAndNotAFailedRun(t *testing.T) {
	whole := newWorld(t)
	whole.mustStart(t)
	whole.work(t)
	whole.WaitForJobs(t)

	w := newWorld(t, aifake.Answer{Content: "not json"}, aifake.Answer{Content: "still not json"})
	w.mustStart(t)
	w.work(t)
	w.WaitForJobs(t)
	// The first case is one that the stand-in passes when it is let.
	got, best := w.latest(t), whole.latest(t)
	if got.Status != "finished" || got.Answered != 12 || got.Passed != best.Passed-1 {
		t.Errorf("got %+v, want one case fewer than %d passed", got, best.Passed)
	}
	if calls := w.one(t, "select count(*) filter (where outcome = 'invalid_output') || ' of ' || count(*) from ai_calls"); calls != "2 of 13" {
		t.Errorf("invalid calls: %s", calls)
	}
}

// A provider that fails for a moment says nothing about the model: the case is asked again.
func TestAShortOutageIsNotCountedAgainstTheModel(t *testing.T) {
	w := newWorld(t, aifake.Answer{Status: 503}, aifake.Answer{}, aifake.Answer{Status: 429})
	w.mustStart(t)
	w.work(t)
	w.untilDone(t)
	if got := w.latest(t); got.Status != "finished" || got.Answered != 12 || got.Problem != "" {
		t.Errorf("got %+v", got)
	}
	if n := len(w.model.Requests()); n != 14 {
		t.Errorf("%d requests, want 12 and the two that failed", n)
	}
	if got := w.one(t, "select count(*) from ai_leases"); got != "0" {
		t.Errorf("%s AI slots are still taken", got)
	}
}

// The program was restarted after five cases. They are not asked again.
func TestARestartGoesOnWhereItStopped(t *testing.T) {
	w := newWorld(t)
	w.mustStart(t)
	w.exec(t, "update ai_evaluations set answered = 5, passed = 2")
	if got := w.latest(t); got.Status != "running" || got.Answered != 5 {
		t.Errorf("while it waits: %+v", got)
	}
	w.work(t)
	w.WaitForJobs(t)
	if got := w.latest(t); got.Status != "finished" || got.Answered != 12 || got.Passed < 2 || got.Passed > 9 || len(w.model.Requests()) != 7 {
		t.Errorf("got %+v after %d requests, want seven more cases", got, len(w.model.Requests()))
	}
	cases, err := ai.BuiltinCases()
	if err != nil {
		t.Fatal(err)
	}
	for i, request := range w.model.Requests() {
		if c := cases[5+i]; !strings.Contains(request.User, c.Messages[0].ID) {
			t.Errorf("request %d was not about the case %q", i+1, c.Name)
		}
	}
}

// The administrator is told what to do, and the provider's own words, which can repeat the key,
// are not passed on.
func TestWhyAnEvaluationCouldNotFinish(t *testing.T) {
	always := func(status int) []aifake.Answer {
		return []aifake.Answer{{Status: status}, {Status: status}, {Status: status}, {Status: status}, {Status: status}}
	}
	for _, c := range []struct {
		name     string
		script   []aifake.Answer
		change   string // after the start
		problem  string
		requests int
	}{
		{"a wrong key", always(401), "", "status 401", 4},
		{"too many requests", always(429), "", "too many", 4},
		{"the provider is down", always(500), "", "could not be reached", 4},
		{"the program was updated and has other cases", nil, "update ai_evaluations set total = 11", "was updated", 0},
		{"an address that cannot be one", nil, "update firms set ai_endpoint = 'ftp://ai.example'; update ai_evaluations set endpoint = 'ftp://ai.example'", "cannot be used", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, c.script...)
			w.mustStart(t)
			if c.change != "" {
				w.exec(t, c.change)
			}
			w.work(t)
			w.untilDone(t)
			got := w.latest(t)
			if got.Status != "failed" || !strings.Contains(got.Problem, c.problem) || got.Answered != 0 || got.FinishedAt == nil {
				t.Errorf("got %+v, want a failed run that says %q", got, c.problem)
			}
			if n := len(w.model.Requests()); n != c.requests {
				t.Errorf("%d requests, want %d", n, c.requests)
			}
			if summary := w.one(t, "select summary from audit_events where event_type = 'ai.evaluation_failed'"); !strings.Contains(summary, got.Problem) {
				t.Errorf("the audit log says %q", summary)
			}
			// It is over: the settings screen can start another.
			if err := w.start(); err != nil {
				t.Errorf("starting again: %v", err)
			}
		})
	}
}

// The result is about an address and a model. Writing the same address with a slash changes
// nothing, another model does.
func TestWhenAResultIsOutOfDate(t *testing.T) {
	w := newWorld(t)
	w.mustStart(t)
	for _, c := range []struct {
		change  string
		current bool
	}{
		{"update firms set ai_timeout_seconds = 60", true},
		{"update firms set ai_endpoint = ai_endpoint || '/'", true},
		{"update firms set ai_model = 'another'", false},
		{"update firms set ai_model = 'stand-in', ai_provider = 'bedrock'", false},
		{"update firms set ai_provider = 'local'", true},
		{"update firms set ai_endpoint = 'http://elsewhere.example/v1'", false},
	} {
		w.exec(t, c.change)
		if got := w.latest(t); got.Current != c.current {
			t.Errorf("after %q the result counts: %t, want %t", c.change, got.Current, c.current)
		}
	}
}

// Each firm evaluates its own provider: one firm's run neither blocks nor ends another's, and is not
// among the other's results.
func TestEachFirmHasItsOwnEvaluation(t *testing.T) {
	w := newWorld(t)
	w.mustStart(t)
	other := w.DB.Firm(t, "Other Law")
	w.exec(t, "update firms set ai_provider = 'local', ai_endpoint = 'http://other.example/v1', ai_model = 'theirs' where id = $1", other)
	kim := core.User{ID: w.DB.User(t, other, "kim@other.example", "administrator"), FirmID: other, Name: "Kim Park", Role: core.RoleAdministrator}
	theirs := func() (runs []evaluation.Run) {
		t.Helper()
		if err := db.WithFirm(w.ctx, w.DB.App, other, func(tx pgx.Tx) error {
			firm, err := db.LoadFirm(w.ctx, tx)
			if err != nil {
				return err
			}
			runs, err = evaluation.Latest(w.ctx, tx, firm.AI)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return runs
	}
	if runs := theirs(); len(runs) != 0 {
		t.Errorf("another firm's run is shown: %+v", runs)
	}
	// The first firm's worker died: its run has no job any more. That is not the other firm's to end.
	w.exec(t, "delete from river.river_job")
	if err := db.WithFirm(w.ctx, w.DB.App, other, func(tx pgx.Tx) error { return evaluation.Start(w.ctx, tx, kim, w.Clock.Now()) }); err != nil {
		t.Fatalf("while another firm's evaluation runs: %v", err)
	}
	if runs := theirs(); len(runs) != 1 || runs[0].Model != "theirs" || runs[0].Status != "running" {
		t.Errorf("the other firm sees %+v", runs)
	}
	if got := w.one(t, "select string_agg(model || ' ' || status, ', ' order by model) from ai_evaluations"); got != "stand-in running, theirs running" {
		t.Errorf("the runs: %s", got)
	}
}
