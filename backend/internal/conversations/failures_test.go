package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/store"
)

// failing is the program's database, going away in the middle of the work. In one run it fails at
// the first statement that has not failed before, and is back right after. The same statement
// for the second time in a run counts as another one.
type failing struct {
	mu     sync.Mutex
	before map[string]bool // what failed in earlier runs
	run    map[string]int  // how often each statement came in this run
	at     string          // the statement that failed in this run
}

func (f *failing) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.run[q.SQL]++
	key := fmt.Sprint(q.SQL, " #", f.run[q.SQL])
	if f.at != "" || q.SQL == "rollback" || f.before[key] {
		return ctx
	}
	f.before[key], f.at = true, strings.Join(strings.Fields(key), " ")
	ctx, cancel := context.WithCancel(ctx) // pgx then refuses to send the statement
	cancel()
	return ctx
}

func (*failing) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// atEachStatement runs work again and again, each time with the database failing at a statement
// that did not fail before, until a run meets no failure. That run must succeed. after is told
// of each failure. A worker that died holds its claim in the ledger for ten minutes: they pass
// between two runs.
func (w *world) atEachStatement(t *testing.T, work func(Deps) error, after func(statement string, err error)) {
	t.Helper()
	config, err := pgxpool.ParseConfig(w.DB.AppURL)
	if err != nil {
		t.Fatal(err)
	}
	f := &failing{before: map[string]bool{}}
	config.ConnConfig.Tracer = f
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	deps := w.deps
	deps.Pool = pool
	deps.Connectors.AI = connect.AIFromSettings(pool, w.Box, ai.Options{AllowPrivateAddresses: true})
	for range 200 {
		f.at, f.run = "", map[string]int{}
		err := work(deps)
		if f.at == "" {
			if err != nil {
				t.Errorf("with the database back: %v", err)
			}
			return
		}
		after(f.at, err)
		w.exec(t, "update action_executions set started_at = now() - interval '11 minutes' where execution_status = 'running'")
	}
	t.Fatal("the work never got through")
}

// The mailbox check hears of every failure, and a conversation is linked whole or not at all.
func TestADatabaseFailureNeverLeavesHalfALink(t *testing.T) {
	w := newWorld(t)
	id := w.Mailbox.AddThread(sent("2026-0377 survey", dana, nil))
	mailbox, err := w.Connectors.Gmail(context.Background(), w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := mailbox.Thread(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	check := func(d Deps) error { return d.OnThread(context.Background(), w.FirmID, w.MailboxID, thread) }
	w.atEachStatement(t, check, func(statement string, err error) {
		if err == nil || w.row(t, id) != "" {
			t.Errorf("failing at %q: error %v, kept %q", statement, err, w.row(t, id))
		}
	})
	if got := w.one(t, "select link_method || ' ' || message_count from matter_threads"); got != "matter_number 1" {
		t.Errorf("in the end: %s", got)
	}
}

// Whatever statement of a sweep fails, the sweep reports it, and the sweeps after it finish the
// work: the linked conversation is read, and the email that a person sent is the matter's,
// labelled and in the audit log once.
func TestASweepIsFinishedByTheNextWhereverItFails(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	matterID, ids := w.twoThreads(t)
	w.ask(t, matterID, ids)
	if err := (&newThreadWorker{Deps: w.deps}).Work(context.Background(), job(NewThreadArgs{FirmID: w.FirmID, MatterID: matterID})); err != nil {
		t.Fatal(err)
	}
	message := w.Mailbox.PersonSends(w.Mailbox.Drafts()[0].ID)

	sweep := func(d Deps) error { return (&sweepWorker{Deps: d}).Work(context.Background(), job(SweepArgs{})) }
	records := func() string {
		return w.one(t, `select c.status || ' ' || (select count(*) from matter_threads where provider_thread_id = c.new_thread_id) || ' ' ||
			(select count(*) from audit_events where event_type = 'conversation.started') from matter_conversations c`)
	}
	whole := func(statement string, err error) {
		if err == nil {
			t.Errorf("failing at %q was not reported", statement)
		}
		if got := records(); got != "consolidation_requested 0 0" && got != "consolidation_completed 1 1" {
			t.Errorf("failing at %q left half a record: %s", statement, got)
		}
	}
	// The sent email first, alone: a sweep that fails while it reads still settles the drafts.
	w.atEachStatement(t, func(d Deps) error { return (&sweepWorker{Deps: d}).watch(context.Background(), w.FirmID) }, whole)
	w.atEachStatement(t, sweep, whole)
	if got := records(); got != "consolidation_completed 1 1" {
		t.Errorf("in the end: %s", got)
	}
	if n := w.one(t, "select count(*)::text from matter_threads where summarised_at is null"); n != "0" {
		t.Errorf("%s conversations were never read", n)
	}
	if labels := w.Mailbox.MessageLabels(message); len(labels) != 2 {
		t.Errorf("the labels of the sent email: %v", labels)
	}
	if n := w.one(t, "select count(*)::text from audit_events where event_type = 'gmail.add_label'"); n != "1" || len(w.Mailbox.Sent()) != 0 {
		t.Errorf("%s records of the label, %d emails sent by the system", n, len(w.Mailbox.Sent()))
	}
}

// The same for a draft that a person deleted: the request ends with its audit record, or not yet.
func TestADeletedDraftIsRecordedWholeOrNotAtAll(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	matterID, ids := w.twoThreads(t)
	w.ask(t, matterID, ids)
	if err := (&newThreadWorker{Deps: w.deps}).Work(context.Background(), job(NewThreadArgs{FirmID: w.FirmID, MatterID: matterID})); err != nil {
		t.Fatal(err)
	}
	w.Mailbox.PersonDiscards(w.Mailbox.Drafts()[0].ID)
	records := func() string {
		return w.one(t, "select status || ' ' || (select count(*) from audit_events where event_type = 'conversation.draft_deleted') from matter_conversations")
	}
	w.atEachStatement(t, func(d Deps) error { return (&sweepWorker{Deps: d}).watch(context.Background(), w.FirmID) }, func(statement string, err error) {
		if err == nil || records() != "consolidation_requested 0" {
			t.Errorf("failing at %q: %v, %s", statement, err, records())
		}
	})
	if got := records(); got != "reviewed 1" {
		t.Errorf("in the end: %s", got)
	}
}

// A request for a new conversation survives a failure at any statement. The one known limit is a
// draft that Gmail made and the ledger could not record: the next attempt makes another one
// (see the note in newThreadWorker.draft). Nothing is ever sent.
func TestANewConversationIsDraftedWhereverTheDatabaseFails(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	matterID, ids := w.twoThreads(t)
	w.ask(t, matterID, ids)
	unrecorded := 0
	work := func(d Deps) error {
		return (&newThreadWorker{Deps: d}).Work(context.Background(), job(NewThreadArgs{FirmID: w.FirmID, MatterID: matterID}))
	}
	w.atEachStatement(t, work, func(statement string, err error) {
		if err == nil {
			t.Errorf("failing at %q was not reported", statement)
		} else if strings.Contains(err.Error(), "done but not recorded") {
			unrecorded++
		}
		if got := w.one(t, "select status || ' ' || (new_draft_id is null) || ' ' || (new_text <> '') || ' ' || new_problem from matter_conversations"); got != "consolidation_requested true true " {
			t.Errorf("failing at %q: %s", statement, got)
		}
	})
	if n := len(w.Mailbox.Drafts()); n != 1+unrecorded || len(w.Mailbox.Sent()) != 0 {
		t.Errorf("%d drafts after %d that were not recorded, %d sent", n, unrecorded, len(w.Mailbox.Sent()))
	}
	drafts := map[string]bool{}
	for _, d := range w.Mailbox.Drafts() {
		drafts[d.ID] = true
	}
	if !drafts[w.one(t, "select new_draft_id from matter_conversations")] ||
		w.one(t, "select count(*)::text from audit_events where event_type = 'gmail.create_draft'") != "1" {
		t.Error("the matter does not name its draft, or the draft is not in the audit log once")
	}
}

// A context is saved or still being written, never in between. The AI's place that could not be
// given back keeps the next job waiting, not failing.
func TestAContextIsWrittenWhereverTheDatabaseFails(t *testing.T) {
	w := newWorld(t)
	matterID, ids := w.twoThreads(t)
	again := func() {
		w.exec(t, `insert into matter_conversations (firm_id, matter_id, context_state, context_threads) values ($1, $2, 'writing', $3)
			on conflict (firm_id, matter_id) do update set context_state = 'writing', context_text = ''`, w.FirmID, matterID, ids)
	}
	again()
	args := ContextArgs{FirmID: w.FirmID, MatterID: matterID, Conversations: ids}
	kept := 0
	w.atEachStatement(t, func(d Deps) error { return (&contextWorker{Deps: d}).Work(context.Background(), job(args)) }, func(statement string, err error) {
		state := w.one(t, "select context_state from matter_conversations")
		if leases := w.one(t, "select count(*)::text from ai_leases"); leases == "1" {
			kept++
			// The text was written all the same. The next job finds the AI busy, and waits.
			again()
			var snooze *river.JobSnoozeError
			next := (&contextWorker{Deps: w.deps}).Work(context.Background(), job(args))
			if err != nil || state != "ready" || !errors.As(next, &snooze) || snooze.Duration != slotWait {
				t.Errorf("failing at %q: %v, %s, and the next job said %v", statement, err, state, next)
			}
			w.exec(t, "delete from ai_leases")
			return
		}
		if err == nil || state != "writing" {
			t.Errorf("failing at %q: %v, %s", statement, err, state)
		}
	})
	if kept == 0 {
		t.Error("the AI's place was never kept: the test does not reach that case")
	}
	if got := w.one(t, "select context_state || ' ' || (context_text <> '') || ' ' || (select count(*) from ai_leases) from matter_conversations"); got != "ready true 0" {
		t.Errorf("in the end: %s", got)
	}
}

// What cannot be done at all is said on the matter's page, in a sentence a person can act on,
// and the matter is open again. No draft is made.
func TestWhyANewConversationWasNotDrafted(t *testing.T) {
	for name, c := range map[string]struct {
		break_  string
		gmail   error
		problem string
	}{
		"the mailbox was removed":      {"update matter_conversations set new_mailbox_id = null", nil, "The mailbox was removed, so no new conversation was drafted."},
		"the hours are not valid":      {"update firms set working_days = '{}'", nil, "The firm's business hours are not set"},
		"no sign-off line":             {"update firms set sign_off_line = ''", nil, "The firm has no sign-off line"},
		"the mailbox is not connected": {"", connect.ErrNotConnected, "The mailbox Closings mailbox is not connected"},
		"the access has expired":       {"", gmail.ErrNeedsReconnect, "The mailbox Closings mailbox is not connected"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.Mailbox.AddLabel(string(core.LabelEmailReplies))
			matterID, ids := w.twoThreads(t)
			w.ask(t, matterID, ids)
			if c.break_ != "" {
				w.exec(t, c.break_)
			}
			if c.gmail != nil {
				w.deps.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return nil, c.gmail }
			}
			if err := (&newThreadWorker{Deps: w.deps}).Work(context.Background(), job(NewThreadArgs{FirmID: w.FirmID, MatterID: matterID})); err != nil {
				t.Fatal(err)
			}
			if got := w.one(t, "select status || ' | ' || new_problem from matter_conversations"); !strings.HasPrefix(got, "open | "+c.problem) {
				t.Errorf("the matter's page says: %s", got)
			}
			if len(w.Mailbox.Drafts()) != 0 {
				t.Error("a draft was created")
			}
		})
	}
}

// Gmail that is down is asked again. After the last attempt the matter is open again and says so,
// instead of waiting for ever.
func TestGmailDownWhileANewConversationIsDrafted(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	matterID, ids := w.twoThreads(t)
	w.ask(t, matterID, ids)
	w.exec(t, `update matter_conversations set new_cc = '["robin@vale.example"]'`)
	args := NewThreadArgs{FirmID: w.FirmID, MatterID: matterID}
	worker := &newThreadWorker{Deps: w.deps}
	state := func() string {
		return w.one(t, "select status || ' | ' || new_problem from matter_conversations")
	}

	unopened := &newThreadWorker{Deps: w.deps}
	unopened.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return nil, errors.New("no network") }
	if err := unopened.Work(context.Background(), job(args)); err == nil || state() != "consolidation_requested | " {
		t.Errorf("a mailbox that could not be opened: %v, %s", err, state())
	}
	for _, method := range []string{"labels.list", "drafts.create"} {
		w.Mailbox.FailNext(1, gmailfake.Failure{Method: method, Status: 500})
		if err := worker.Work(context.Background(), job(args)); err == nil || state() != "consolidation_requested | " {
			t.Errorf("%s failed: %v, %s", method, err, state())
		}
	}

	// Another worker is at it right now: this one waits, and makes no draft of its own.
	w.exec(t, "update action_executions set execution_status = 'running', started_at = now()")
	var snooze *river.JobSnoozeError
	if err := worker.Work(context.Background(), job(args)); !errors.As(err, &snooze) || snooze.Duration != 15*time.Second || len(w.Mailbox.Drafts()) != 0 {
		t.Errorf("while another worker does it: %v, %d drafts", err, len(w.Mailbox.Drafts()))
	}
	w.exec(t, "update action_executions set execution_status = 'failed'")

	last := job(args)
	last.Attempt = last.MaxAttempts
	w.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.create", Status: 500})
	if err := worker.Work(context.Background(), last); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != "open | The draft could not be created in Gmail just now. Ask for the new conversation again." {
		t.Errorf("after the last attempt: %s", got)
	}
	if len(w.Mailbox.Drafts()) != 0 {
		t.Error("a draft was created")
	}

	// A person asks again, with someone in copy: one draft, to both.
	w.Clock.Advance(time.Minute)
	w.ask(t, matterID, ids)
	if err := worker.Work(context.Background(), job(args)); err != nil {
		t.Fatal(err)
	}
	if d := w.Mailbox.Drafts(); len(d) != 1 || len(d[0].To) != 1 || len(d[0].Cc) != 1 || d[0].Cc[0].Email != "robin@vale.example" {
		t.Errorf("the draft in the end: %+v", d)
	}
	if got := w.one(t, "select summary from audit_events where event_type = 'gmail.create_draft'"); !strings.Contains(got, "to 2 recipients. Nothing was sent.") {
		t.Errorf("the audit log: %s", got)
	}
}

// Why there is no context, as the matter's page says it. A tool that is only down is tried again.
func TestWhyAContextWasNotWritten(t *testing.T) {
	const later = "The context could not be written just now. Ask for it again."
	down := func(method string) func(*world) {
		return func(w *world) { w.Mailbox.FailNext(100, gmailfake.Failure{Method: method, Status: 500}) }
	}
	for name, c := range map[string]struct {
		change  func(*world)
		problem string
		again   bool // the first attempt fails, and another one follows
	}{
		"no AI is set up": {func(w *world) { w.exec(t, "update firms set ai_model = ''") },
			"The firm's AI provider is not set up, so no context was written. An administrator can set it up in Settings.", false},
		"nothing proves who wrote": {func(w *world) {
			id := w.Mailbox.AddThread(gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "2026-0377", Text: "Wire it here."})
			w.exec(t, "update matter_threads set provider_thread_id = $1 where provider_thread_id = (select min(provider_thread_id) from matter_threads)", id)
			w.exec(t, "update matter_threads set provider_thread_id = 'gone-from-gmail' where provider_thread_id <> $1", id)
		}, "No email of these conversations could be read reliably, so no context was written. Read them below.", false},
		"Gmail is down": {down("threads.get"), later, true},
		"the mailbox cannot be opened": {func(w *world) {
			w.deps.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return nil, connect.ErrNotConnected }
		}, later, true},
		"the AI is down": {func(w *world) {
			script := make([]aifake.Answer, 20)
			for i := range script {
				script[i].Status = 503
			}
			server := httptest.NewServer(aifake.New(script...))
			t.Cleanup(server.Close)
			w.exec(t, "update firms set ai_endpoint = $1", server.URL+"/v1")
		}, later, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			matterID, ids := w.twoThreads(t)
			w.exec(t, "insert into matter_conversations (firm_id, matter_id, context_state, context_threads) values ($1, $2, 'writing', $3)", w.FirmID, matterID, ids)
			c.change(w)
			worker := &contextWorker{Deps: w.deps}
			next := job(ContextArgs{FirmID: w.FirmID, MatterID: matterID, Conversations: ids})
			if c.again {
				if err := worker.Work(context.Background(), next); err == nil || w.one(t, "select context_state from matter_conversations") != "writing" {
					t.Errorf("the first attempt: %v", err)
				}
				next.Attempt = next.MaxAttempts
			}
			if err := worker.Work(context.Background(), next); err != nil {
				t.Fatal(err)
			}
			got := w.one(t, "select context_state || ' | ' || context_text || ' | ' || context_problem from matter_conversations")
			if got != "failed |  | "+c.problem {
				t.Errorf("the matter's page says: %s", got)
			}
		})
	}
}

// moved is a mailbox in which a person's change gave the draft another conversation.
type moved struct {
	gmail.Client
	to string
}

func (m moved) Draft(ctx context.Context, id string) (core.Message, error) {
	draft, err := m.Client.Draft(ctx, id)
	draft.ThreadID = m.to
	return draft, err
}

// The draft of a new conversation is followed through what can go wrong in Gmail: nothing is
// decided about it on a guess, and the label waits for the firm's hours.
func TestAWaitingDraftIsNotGuessedAbout(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	matterID, ids := w.twoThreads(t)
	w.ask(t, matterID, ids)
	ctx := context.Background()
	if err := (&newThreadWorker{Deps: w.deps}).Work(ctx, job(NewThreadArgs{FirmID: w.FirmID, MatterID: matterID})); err != nil {
		t.Fatal(err)
	}
	draft := w.Mailbox.Drafts()[0]
	sweep := &sweepWorker{Deps: w.deps}
	state := func() string { return w.one(t, "select status || ' ' || new_thread_id from matter_conversations") }

	// Gmail gave the draft another conversation. That one is followed from now on.
	real := w.deps.Connectors.Gmail
	client, err := real(ctx, w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	sweep.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return moved{client, "elsewhere"}, nil }
	if err := sweep.watch(ctx, w.FirmID); err != nil || state() != "consolidation_requested elsewhere" {
		t.Errorf("a draft that moved: %v, %s", err, state())
	}
	sweep.Connectors.Gmail = real
	if err := sweep.watch(ctx, w.FirmID); err != nil || state() != "consolidation_requested "+draft.ThreadID {
		t.Errorf("a draft that moved back: %v, %s", err, state())
	}

	// Not knowing whether the draft is there is no reason to call it deleted.
	waiting := "consolidation_requested " + draft.ThreadID
	sweep.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return nil, connect.ErrNotConnected }
	if err := sweep.watch(ctx, w.FirmID); !errors.Is(err, connect.ErrNotConnected) || state() != waiting {
		t.Errorf("without the mailbox: %v, %s", err, state())
	}
	sweep.Connectors.Gmail = real
	message := w.Mailbox.PersonSends(draft.ID)
	for _, method := range []string{"drafts.get", "threads.get", "labels.list", "messages.modify"} {
		w.Mailbox.FailNext(1, gmailfake.Failure{Method: method, Status: 500})
		if err := sweep.watch(ctx, w.FirmID); err == nil || state() != waiting {
			t.Errorf("%s failed: %v, %s", method, err, state())
		}
	}

	// It was sent, and the firm has closed since: the label is written at the next opening.
	w.Clock.Advance(12 * time.Hour)
	if err := sweep.watch(ctx, w.FirmID); err != nil || state() != waiting || len(w.Mailbox.MessageLabels(message)) != 1 {
		t.Errorf("while the firm is closed: %v, %s, labels %v", err, state(), w.Mailbox.MessageLabels(message))
	}
	w.Clock.Advance(12 * time.Hour)
	if err := sweep.watch(ctx, w.FirmID); err != nil || state() != "consolidation_completed "+draft.ThreadID || len(w.Mailbox.MessageLabels(message)) != 2 {
		t.Errorf("at the next opening: %v, %s, labels %v", err, state(), w.Mailbox.MessageLabels(message))
	}
}

// One mailbox that cannot be opened is asked for once in a sweep, however many of its
// conversations wait, and does not keep the other mailbox's from being read.
func TestASweepGoesOnPastAMailboxThatCannotBeOpened(t *testing.T) {
	w := newWorld(t)
	w.twoThreads(t)
	second, secondID := w.AddMailbox(t, "Second mailbox", "second@firm.example")
	there := second.AddThread(gmailfake.Message{From: core.Address{Email: "second@firm.example"}, To: []core.Address{dana}, Subject: "Deed", Text: "Attached.", Labels: []string{"SENT"}})
	w.InFirm(t, func(tx pgx.Tx) error {
		return store.LinkThread(context.Background(), tx, store.ThreadLink{IntegrationID: secondID, ThreadID: there, MatterProviderID: "m-1", Method: "follow_up", Confidence: 1})
	})
	asked := 0
	sweep := &sweepWorker{Deps: w.deps}
	sweep.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
		if id == w.MailboxID {
			asked++
			return nil, connect.ErrNotConnected
		}
		return w.Connectors.Gmail(ctx, firmID, id)
	}
	if err := sweep.Work(context.Background(), job(SweepArgs{})); !errors.Is(err, connect.ErrNotConnected) || asked != 1 {
		t.Errorf("error %v after asking %d times", err, asked)
	}
	if got := w.one(t, "select string_agg(provider_thread_id, ',') from matter_threads where summarised_at is not null"); got != there {
		t.Errorf("read: %s, want only %s", got, there)
	}

	// Gmail fails for one conversation: the other one is read, and the failed one stays to be read.
	w.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.get", Status: 500})
	if err := (&sweepWorker{Deps: w.deps}).Work(context.Background(), job(SweepArgs{})); err == nil {
		t.Error("the failure was not reported")
	}
	if n := w.one(t, "select count(*)::text from matter_threads where summarised_at is null"); n != "1" {
		t.Errorf("%s conversations are still to read, want 1", n)
	}
}

// The three jobs as the program runs them, from the queue. Only one sweep waits at a time.
func TestTheJobsRunFromTheQueue(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	matterID, ids := w.twoThreads(t)
	w.ask(t, matterID, ids)
	w.exec(t, "update matter_conversations set context_state = 'writing', context_threads = $1", ids)
	workers := river.NewWorkers()
	Register(workers, w.deps)
	ctx := w.StartWorkers(t, workers, PeriodicJobs()...)
	w.InFirm(t, func(tx pgx.Tx) error {
		first, err := queue.Insert(ctx, tx, SweepArgs{}, nil)
		if err != nil {
			return err
		}
		second, err := queue.Insert(ctx, tx, SweepArgs{}, nil)
		if err != nil {
			return err
		}
		if first.UniqueSkippedAsDuplicate || !second.UniqueSkippedAsDuplicate {
			t.Error("two sweeps wait at the same time")
		}
		if _, err := queue.Insert(ctx, tx, NewThreadArgs{FirmID: w.FirmID, MatterID: matterID}, nil); err != nil {
			return err
		}
		_, err = queue.Insert(ctx, tx, ContextArgs{FirmID: w.FirmID, MatterID: matterID, Conversations: ids}, nil)
		return err
	})
	w.WaitForJobs(t)
	if a, b, c := w.Jobs(t, "conversations_sweep", "completed"), w.Jobs(t, "conversation_new_thread", "completed"), w.Jobs(t, "conversation_context", "completed"); a != 1 || b != 1 || c != 1 {
		t.Errorf("completed: %d sweeps, %d drafts, %d contexts", a, b, c)
	}
	got := w.one(t, `select context_state || ' ' || (new_draft_id is not null) || ' ' ||
		(select count(*) from matter_threads where summarised_at is not null) from matter_conversations`)
	if got != "ready true 2" || len(w.Mailbox.Drafts()) != 1 {
		t.Errorf("after the jobs: %s, %d drafts", got, len(w.Mailbox.Drafts()))
	}
	if n := w.one(t, "select max_attempts || ' ' || queue from river.river_job where kind = 'conversations_sweep'"); n != "1 default" {
		t.Errorf("a sweep's attempts and queue: %s", n)
	}
}

// The firm's data was reset, or the request was taken back, while its jobs waited. There is nothing
// to write, and that is no failure.
func TestJobsWhoseRequestIsGoneEndQuietly(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	_, ids := w.twoThreads(t)
	workers := river.NewWorkers()
	Register(workers, w.deps)
	ctx := w.StartWorkers(t, workers)
	const gone = "7d0c5c0e-3f0b-4c5e-9d53-0a1f4c1b2e77"
	w.InFirm(t, func(tx pgx.Tx) error {
		_, err := queue.Insert(ctx, tx, NewThreadArgs{FirmID: w.FirmID, MatterID: gone}, nil)
		if err != nil {
			return err
		}
		_, err = queue.Insert(ctx, tx, ContextArgs{FirmID: w.FirmID, MatterID: gone, Conversations: ids}, nil)
		return err
	})
	w.WaitForJobs(t)
	got := w.one(t, "select string_agg(kind || ' ' || state || ' ' || attempt || ' ' || coalesce(array_length(errors, 1), 0), ', ' order by kind) from river.river_job")
	if got != "conversation_context completed 1 0, conversation_new_thread completed 1 0" {
		t.Errorf("the jobs: %s", got)
	}
	if len(w.Mailbox.Drafts())+len(w.Mailbox.Sent()) != 0 || len(w.AI.Requests()) != 0 ||
		w.one(t, "select ((select count(*) from action_executions) + (select count(*) from matter_conversations) + (select count(*) from audit_events))::text") != "0" {
		t.Error("something was done for a request that is gone")
	}
}

// The right to read a table can go while the program runs, and PostgreSQL then refuses in the middle
// of a query. A new conversation is not drafted without the files a person attached to it.
func TestFilesThatCannotBeReadHoldTheDraftBack(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	matterID, ids := w.twoThreads(t)
	w.ask(t, matterID, ids)
	w.attach(t, matterID, survey)
	work := func() error {
		return (&newThreadWorker{Deps: w.deps}).Work(context.Background(), job(NewThreadArgs{FirmID: w.FirmID, MatterID: matterID}))
	}
	w.exec(t, "revoke select on new_thread_files from luxora_app")
	if err := work(); err == nil || !strings.Contains(err.Error(), "permission denied") || len(w.Mailbox.Drafts()) != 0 {
		t.Errorf("without the files: %v, %d drafts", err, len(w.Mailbox.Drafts()))
	}
	w.exec(t, "grant select on new_thread_files to luxora_app")
	if got := w.one(t, "select status || ' [' || new_problem || ']' from matter_conversations"); got != "consolidation_requested []" || w.waiting(t) != "1" {
		t.Errorf("the request: %s, %s files", got, w.waiting(t))
	}
	if err := work(); err != nil {
		t.Fatal(err)
	}
	if d := w.Mailbox.Drafts(); len(d) != 1 || len(d[0].Files) != 1 || d[0].Files[0].Name != survey.Name {
		t.Errorf("the next attempt: %+v", d)
	}
}

// Not knowing which conversations are the matter's is no reason to say that there was nothing to read.
func TestConversationsThatCannotBeReadAreAskedForAgain(t *testing.T) {
	w := newWorld(t)
	matterID, ids := w.twoThreads(t)
	w.exec(t, "insert into matter_conversations (firm_id, matter_id, context_state, context_threads) values ($1, $2, 'writing', $3)", w.FirmID, matterID, ids)
	work := func() error {
		return (&contextWorker{Deps: w.deps}).Work(context.Background(), job(ContextArgs{FirmID: w.FirmID, MatterID: matterID, Conversations: ids}))
	}
	state := func() string {
		return w.one(t, "select context_state || ' [' || context_problem || ']' from matter_conversations")
	}
	w.exec(t, "revoke select on matter_threads from luxora_app")
	if err := work(); err == nil || !strings.Contains(err.Error(), "permission denied") || state() != "writing []" || len(w.AI.Requests()) != 0 {
		t.Errorf("without them: %v, %s, %d requests to the AI", err, state(), len(w.AI.Requests()))
	}
	w.exec(t, "grant select on matter_threads to luxora_app")
	if err := work(); err != nil || !strings.HasPrefix(state(), "ready ") {
		t.Errorf("the next attempt: %v, %s", err, state())
	}
}

// A draft that waits in a conversation was sent to nobody. The AI is not told of it: its context would
// say that the firm wrote something that the other side never saw.
func TestTheContextLeavesDraftsOut(t *testing.T) {
	w := newWorld(t)
	matterID, ids := w.twoThreads(t)
	thread := w.one(t, "select provider_thread_id from matter_threads where id = $1", ids[0])
	w.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Re: 2026-0377 survey",
		Text: "We withdraw from the sale.", Labels: []string{"DRAFT"}})
	w.exec(t, "insert into matter_conversations (firm_id, matter_id, context_state, context_threads) values ($1, $2, 'writing', $3)", w.FirmID, matterID, ids[:1])
	if err := (&contextWorker{Deps: w.deps}).Work(context.Background(), job(ContextArgs{FirmID: w.FirmID, MatterID: matterID, Conversations: ids[:1]})); err != nil {
		t.Fatal(err)
	}
	requests := w.AI.Requests()
	if len(requests) != 1 || strings.Contains(requests[0].Body, "withdraw") || !strings.Contains(requests[0].User, "It comes on Friday.") {
		t.Errorf("%d requests; the draft was given to the AI, or the emails were not", len(requests))
	}
	// Nor is it called an email that could not be relied on.
	if got := w.one(t, "select context_state || ' [' || context_problem || ']' from matter_conversations"); got != "ready []" {
		t.Errorf("the matter's page says: %s", got)
	}
}
