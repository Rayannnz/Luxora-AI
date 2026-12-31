package sync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	gosync "sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/testkit"
)

var (
	dana   = core.Address{Name: "Dana Pike", Email: "dana@pike-law.example"}
	office = core.Address{Name: "Example Law", Email: testkit.MailboxAddress}
	monday = at("2026-12-21T15:00:00Z") // 10:00 AM in New York
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// world is a testkit firm whose jobs come from this package.
type world struct {
	*testkit.World
	deps Deps

	mu   gosync.Mutex
	runs []string // the dates CheckFollowUps was called with, one per call
	mail []string // the messages OnNewMessage was called with
	read []string // the conversations OnThread was called with, each with its number of messages
}

func newWorld(t *testing.T, now time.Time) *world {
	t.Parallel()
	w := &world{World: testkit.New(t, now)}
	w.deps = Deps{
		Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock, Log: slog.New(slog.DiscardHandler),
		CheckFollowUps: func(_ context.Context, _ pgx.Tx, _ string, date core.Date) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.runs = append(w.runs, date.String())
			return nil
		},
		OnNewMessage: func(_ context.Context, _ pgx.Tx, _, id string) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.mail = append(w.mail, id)
			return nil
		},
		OnThread: func(_ context.Context, _, mailboxID string, thread core.Thread) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.read = append(w.read, fmt.Sprintf("%s %s %d", mailboxID, thread.ID, len(thread.Messages)))
			return nil
		},
	}
	return w
}

// start works the jobs of this package until the test ends.
func (w *world) start(t *testing.T, periodic ...*river.PeriodicJob) context.Context {
	t.Helper()
	workers := river.NewWorkers()
	Register(workers, w.deps)
	return w.StartWorkers(t, workers, periodic...)
}

// insertOnly is a context whose jobs are queued but not worked: the worker is down.
func (w *world) insertOnly(t *testing.T) context.Context {
	t.Helper()
	client, err := queue.New(w.DB.App, queue.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return queue.WithClient(context.Background(), client)
}

func (w *world) tick(ctx context.Context) error {
	return (&tickWorker{Deps: w.deps}).Work(ctx, &river.Job[TickArgs]{})
}

func (w *world) mustTick(t *testing.T, ctx context.Context) {
	t.Helper()
	if err := w.tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
}

// run inserts one job and waits until nothing is left to do now.
func (w *world) run(t *testing.T, ctx context.Context, args river.JobArgs) {
	t.Helper()
	w.InFirm(t, func(tx pgx.Tx) error {
		_, err := queue.Insert(ctx, tx, args, nil)
		return err
	})
	w.WaitForJobs(t)
}

func (w *world) checkMail(t *testing.T, ctx context.Context) {
	t.Helper()
	w.run(t, ctx, MailboxArgs{FirmID: w.FirmID, IntegrationID: w.MailboxID})
}

func (w *world) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := w.DB.Owner.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// value reads one value as text. No row, or null, is "".
func (w *world) value(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var out *string
	err := w.DB.Owner.QueryRow(context.Background(), "select ("+sql+")::text", args...).Scan(&out)
	if err != nil {
		t.Fatal(err)
	}
	if out == nil {
		return ""
	}
	return *out
}

func (w *world) want(t *testing.T, what, want, sql string, args ...any) {
	t.Helper()
	if got := w.value(t, sql, args...); got != want {
		t.Errorf("%s: got %q, want %q", what, got, want)
	}
}

func (w *world) queued(t *testing.T, kind string) string {
	t.Helper()
	return w.value(t, "select count(*) from river.river_job where kind = $1", kind)
}

func mail(subject string) gmailfake.Message {
	return gmailfake.Message{From: dana, To: []core.Address{office}, Subject: subject, Text: "The private body."}
}

// ---- The tick ----

// The follow-up monitor is asked on every tick while the firm is open, and never outside.
func TestMonitorIsAskedWhileTheFirmIsOpen(t *testing.T) {
	everyDay := "{sun,mon,tue,wed,thu,fri,sat}"
	weekdays := "{mon,tue,wed,thu,fri}"
	for _, c := range []struct{ name, now, days, want string }{
		{"at opening", "2026-12-21T14:00:00Z", weekdays, "[2026-12-21]"},
		{"a second before opening", "2026-12-21T13:59:59Z", weekdays, "[]"},
		{"hours late, a second before closing", "2026-12-21T23:59:59Z", weekdays, "[2026-12-21]"},
		{"at closing", "2026-12-22T00:00:00Z", weekdays, "[]"},
		{"after closing, already tomorrow in UTC", "2026-12-22T02:00:00Z", weekdays, "[]"},
		{"Saturday", "2026-12-19T15:00:00Z", weekdays, "[]"},
		{"Sunday", "2026-12-20T15:00:00Z", weekdays, "[]"},
		// Clocks go forward: 9:00 AM is 13:00 UTC, an hour earlier than the day before.
		{"spring, day before, at the new time", "2026-03-07T13:00:00Z", everyDay, "[]"},
		{"spring, before opening", "2026-03-08T12:59:59Z", everyDay, "[]"},
		{"spring, at opening", "2026-03-08T13:00:00Z", everyDay, "[2026-03-08]"},
		{"spring, at closing", "2026-03-08T23:00:00Z", everyDay, "[]"},
		// Clocks go back: 9:00 AM is 14:00 UTC again.
		{"autumn, day before, at opening", "2026-10-31T13:00:00Z", everyDay, "[2026-10-31]"},
		{"autumn, 8:00 AM", "2026-11-01T13:00:00Z", everyDay, "[]"},
		{"autumn, at opening", "2026-11-01T14:00:00Z", everyDay, "[2026-11-01]"},
		{"autumn, a second before closing", "2026-11-01T23:59:59Z", everyDay, "[2026-11-01]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, at(c.now))
			w.exec(t, "update firms set working_days = $1::text[]", c.days)
			ctx := w.insertOnly(t)
			for range 3 {
				w.mustTick(t, ctx)
			}
			if got := fmt.Sprint(slices.Compact(slices.Clone(w.runs))); got != c.want {
				t.Errorf("the monitor was asked for %s, want %s", got, c.want)
			}
			if n := len(w.runs); n != 0 && n != 3 {
				t.Errorf("the monitor was asked %d times in 3 ticks", n)
			}
		})
	}
}

func TestMonitorIsAskedForEachNewDay(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.insertOnly(t)
	for range 3 {
		w.mustTick(t, ctx)
		w.Clock.Advance(12 * time.Hour)
		w.mustTick(t, ctx)
		w.Clock.Advance(12 * time.Hour)
	}
	if got := fmt.Sprint(w.runs); got != "[2026-12-21 2026-12-22 2026-12-23]" {
		t.Errorf("the monitor was asked for %s", got)
	}
	w.want(t, "last day at work", "2026-12-23", "select last_daily_run_on from firms")
}

func TestManyTicksAtOnceQueueWorkOnce(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.insertOnly(t)
	atOnce := func() {
		var wg gosync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if err := w.tick(ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
	atOnce()
	atOnce()
	// The monitor is asked every time: it is the one that knows whether a look is due.
	if len(w.runs) != 16 {
		t.Errorf("the monitor was asked %d times in 16 ticks", len(w.runs))
	}
	if m, c := w.queued(t, "gmail_check"), w.queued(t, "clio_refresh"); m != "1" || c != "1" {
		t.Errorf("queued %s mailbox checks and %s Clio refreshes, want one of each", m, c)
	}
}

func TestMonitorThatFailsIsAskedAgain(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.insertOnly(t)
	works := w.deps.CheckFollowUps
	w.deps.CheckFollowUps = func(context.Context, pgx.Tx, string, core.Date) error { return errors.New("no") }
	if err := w.tick(ctx); err == nil {
		t.Error("the tick hid the failure")
	}
	w.want(t, "last run", "", "select last_daily_run_on from firms")
	if w.queued(t, "gmail_check") != "1" {
		t.Error("the failure stopped the mailbox check")
	}
	w.deps.CheckFollowUps = works
	w.mustTick(t, ctx)
	if len(w.runs) != 1 {
		t.Errorf("the monitor was asked %d times", len(w.runs))
	}
}

func TestOneFirmsBadSettingsDoNotStopAnother(t *testing.T) {
	w := newWorld(t, monday)
	w.exec(t, `insert into firms (name, timezone) values ('Broken Example', 'Nowhere/Land')`)
	if err := w.tick(w.insertOnly(t)); err == nil {
		t.Error("the tick hid the bad timezone")
	}
	if len(w.runs) != 1 {
		t.Errorf("the other firm's monitor was asked %d times", len(w.runs))
	}
}

func TestWhatIsDue(t *testing.T) {
	for _, c := range []struct {
		name, now, prepare string
		mail, clio         string
	}{
		{"never checked", "2026-12-21T15:00:00Z", "", "1", "1"},
		{"checked a minute ago, give or take", "2026-12-21T15:00:00Z", "update integrations set last_successful_sync_at = '2026-12-21T14:59:00.4Z'", "1", "0"},
		{"checked just now", "2026-12-21T15:00:00Z", "update integrations set last_successful_sync_at = '2026-12-21T14:59:30Z'", "0", "0"},
		{"a slower firm", "2026-12-21T15:00:00Z", "update integrations set last_successful_sync_at = '2026-12-21T14:55:00Z'; update firms set gmail_poll_seconds = 600", "0", "0"},
		{"15 minutes ago", "2026-12-21T15:00:00Z", "update integrations set last_successful_sync_at = '2026-12-21T14:45:00Z'", "1", "1"},
		{"at night only mail is read", "2026-12-21T05:00:00Z", "", "1", "0"},
		{"at the weekend only mail is read", "2026-12-20T15:00:00Z", "", "1", "0"},
		{"needs reconnecting", "2026-12-21T15:00:00Z", "update integrations set status = 'needs_reconnecting'", "0", "0"},
		{"the follow-up monitor is at work", "2026-12-21T15:00:00Z", "insert into daily_runs (firm_id, run_date) select id, '2026-12-21' from firms", "1", "0"},
		{"the follow-up monitor has finished its look", "2026-12-21T15:00:00Z", "insert into daily_runs (firm_id, run_date, status) select id, '2026-12-21', 'completed' from firms", "1", "1"},
		{"yesterday's last look never finished", "2026-12-22T15:00:00Z", "insert into daily_runs (firm_id, run_date) select id, '2026-12-21' from firms", "1", "1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, at(c.now))
			w.exec(t, "update firms set last_daily_run_on = $1", core.On(at(c.now), time.UTC))
			if c.prepare != "" {
				w.exec(t, c.prepare)
			}
			w.mustTick(t, w.insertOnly(t))
			if m, cl := w.queued(t, "gmail_check"), w.queued(t, "clio_refresh"); m != c.mail || cl != c.clio {
				t.Errorf("queued %s mailbox checks and %s Clio refreshes, want %s and %s", m, cl, c.mail, c.clio)
			}
		})
	}
}

// The whole clockwork, as the program runs it.
func TestTickRunsAtStart(t *testing.T) {
	w := newWorld(t, monday)
	w.start(t, PeriodicJobs()...)
	deadline := time.Now().Add(30 * time.Second)
	for w.Jobs(t, "sync_tick", "completed") == 0 || w.Jobs(t, "gmail_check", "completed") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no tick ran, or it queued no mailbox check")
		}
		time.Sleep(15 * time.Millisecond)
	}
	w.WaitForJobs(t)
	w.want(t, "position", w.Mailbox.Position(), "select sync_position from integrations where id = $1", w.MailboxID)
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.runs) != 1 {
		t.Errorf("daily run started %d times", len(w.runs))
	}
}

// ---- The mailbox check ----

func TestMailboxCheck(t *testing.T) {
	w := newWorld(t, monday)
	w.Mailbox.AddThread(mail("From before the product was connected"))
	ctx := w.start(t)

	w.checkMail(t, ctx)
	w.want(t, "messages after the first check", "0", "select count(*) from email_messages")
	w.want(t, "position", w.Mailbox.Position(), "select sync_position from integrations where id = $1", w.MailboxID)

	thread := w.Mailbox.AddThread(mail("Survey\x00 for Cedar Street"))
	labelled := func(subject string, labels ...string) {
		m := mail(subject)
		m.Labels = labels
		w.Mailbox.AddMessage(thread, m)
	}
	labelled("sent", "SENT")
	labelled("sent to itself", "SENT", "INBOX")
	labelled("draft", "DRAFT")
	labelled("spam", "SPAM")
	labelled("trash", "TRASH")
	forged := mail("claims to be the firm")
	forged.From = office
	w.Mailbox.AddMessage(thread, forged)
	w.Clock.Advance(time.Minute)
	w.checkMail(t, ctx)

	w.want(t, "recorded", "Survey for Cedar Street|claims to be the firm", "select string_agg(subject, '|' order by subject desc) from email_messages")
	w.want(t, "row", "dana@pike-law.example new "+thread, "select sender || ' ' || processing_status || ' ' || provider_thread_id from email_messages where subject like 'Survey%'")
	w.want(t, "last check", "true", "select last_successful_sync_at = $2 from integrations where id = $1", w.MailboxID, w.Clock.Now())
	w.want(t, "a body in the database", "0", "select count(*) from email_messages m where m::text like '%private body%'")
	if len(w.mail) != 2 {
		t.Errorf("OnNewMessage was called %d times, want 2", len(w.mail))
	}
	// Whoever keeps the conversations of a matter is given the whole conversation once.
	if want := []string{fmt.Sprintf("%s %s 7", w.MailboxID, thread)}; !slices.Equal(w.read, want) {
		t.Errorf("OnThread was called with %v, want %v", w.read, want)
	}

	// Mail that the firm sent starts no reply, but its conversation is passed on all the same:
	// that is how a conversation the firm began is found (FR-17).
	began := w.Mailbox.AddThread()
	sent := mail("We wrote first")
	sent.From, sent.To, sent.Labels = office, []core.Address{dana}, []string{"SENT"}
	w.Mailbox.AddMessage(began, sent)
	w.Clock.Advance(time.Minute)
	w.checkMail(t, ctx)
	if len(w.mail) != 2 || len(w.read) != 2 || w.read[1] != fmt.Sprintf("%s %s 1", w.MailboxID, began) {
		t.Errorf("after the firm sent an email: %d messages, conversations %v", len(w.mail), w.read)
	}
	w.want(t, "sent mail recorded as arrived", "2", "select count(*) from email_messages")
}

func TestMessageReportedTwiceIsRecordedOnce(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.checkMail(t, ctx)
	thread := w.Mailbox.AddThread()
	id := w.Mailbox.AddMessage(thread, mail("Survey"))
	w.Mailbox.RepeatChange(id)
	w.checkMail(t, ctx)
	w.Mailbox.RepeatChange(id)
	w.checkMail(t, ctx)
	w.want(t, "messages", "1", "select count(*) from email_messages")
	w.want(t, "position", w.Mailbox.Position(), "select sync_position from integrations where id = $1", w.MailboxID)
	if len(w.mail) != 1 {
		t.Errorf("OnNewMessage was called %d times", len(w.mail))
	}
}

func TestExpiredHistoryLeadsToFullResync(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	old := mail("Too old to import")
	old.SentAt = monday.AddDate(0, 0, -30)
	w.Mailbox.AddThread(old)
	w.checkMail(t, ctx)
	w.Mailbox.AddThread(mail("Already recorded"))
	w.checkMail(t, ctx)

	// More conversations than are saved in one go.
	w.Clock.Advance(20 * 24 * time.Hour)
	for i := range saveEvery + 5 {
		w.Mailbox.AddThread(mail(fmt.Sprintf("While we were away %d", i)))
	}
	w.Mailbox.ExpireHistory()
	w.checkMail(t, ctx)

	w.want(t, "messages", fmt.Sprint(saveEvery+6), "select count(*) from email_messages")
	w.want(t, "old messages", "0", "select count(*) from email_messages where subject like 'Too old%'")
	w.want(t, "position", w.Mailbox.Position(), "select sync_position from integrations where id = $1", w.MailboxID)
	if len(w.mail) != saveEvery+6 {
		t.Errorf("OnNewMessage was called %d times", len(w.mail))
	}
}

// A check that fails half way leaves nothing behind, and the next try finds the message again.
func TestFailedCheckLosesNothing(t *testing.T) {
	w := newWorld(t, monday)
	works, calls := w.deps.OnNewMessage, 0
	w.deps.OnNewMessage = func(ctx context.Context, tx pgx.Tx, firmID, id string) error {
		if calls++; calls == 2 {
			return errors.New("the process died")
		}
		return works(ctx, tx, firmID, id)
	}
	ctx := w.start(t)
	w.checkMail(t, ctx)
	before := w.Mailbox.Position()
	w.Mailbox.AddThread(mail("One"))
	w.Mailbox.AddThread(mail("Two"))
	w.checkMail(t, ctx)
	w.want(t, "messages after the failure", "0", "select count(*) from email_messages")
	w.want(t, "position after the failure", before, "select sync_position from integrations where id = $1", w.MailboxID)
	if w.Jobs(t, "gmail_check", "retryable") != 1 {
		t.Error("the failed check is not waiting to be tried again")
	}
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "messages", "2", "select count(*) from email_messages")
}

// One conversation that cannot be read holds back the position, not the other mail.
func TestUnreadableConversationIsAnErrorAndDoesNotHideOthers(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.checkMail(t, ctx)
	before := w.Mailbox.Position()
	w.Mailbox.AddThread(mail("One"))
	w.Mailbox.AddThread(mail("Two"))
	w.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.get", Status: 400})
	w.checkMail(t, ctx)
	w.want(t, "messages", "Two", "select string_agg(subject, '|') from email_messages")
	w.want(t, "position", before, "select sync_position from integrations where id = $1", w.MailboxID)
	if w.Jobs(t, "gmail_check", "retryable") != 1 {
		t.Error("the failure was hidden")
	}
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "messages", "2", "select count(*) from email_messages")
}

func TestRestartWithJobsWaiting(t *testing.T) {
	w := newWorld(t, monday)
	w.exec(t, "update integrations set sync_position = $2 where id = $1", w.MailboxID, w.Mailbox.Position())
	due := core.MustDate("2026-12-21")
	w.Clio.AddTask(core.Task{Name: "Follow up", DueDate: &due})
	w.Mailbox.AddThread(mail("Arrived while the worker was down"))
	down := w.insertOnly(t)
	w.mustTick(t, down)
	w.mustTick(t, down)
	w.want(t, "messages", "0", "select count(*) from email_messages")

	w.start(t)
	w.WaitForJobs(t)
	w.want(t, "messages", "1", "select count(*) from email_messages")
	w.want(t, "tasks", "1", "select count(*) from clio_tasks")
}

func TestLabels(t *testing.T) {
	w := newWorld(t, monday)
	id := w.Mailbox.AddLabel(string(core.LabelTaskDraft))
	ctx := w.start(t)
	const state = "select string_agg(label_name || ':' || found || ':' || coalesce(label_id, '-'), '|' order by label_name) from gmail_labels"
	first := "Email Replies:false:-|Task Draft (Clio):true:" + id
	w.checkMail(t, ctx)
	w.want(t, "labels", first, state)

	w.Mailbox.DeleteLabel(string(core.LabelTaskDraft))
	other := w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	w.Clock.Advance(59 * time.Minute)
	w.checkMail(t, ctx)
	w.want(t, "labels within the hour", first, state)
	w.Clock.Advance(time.Minute)
	w.checkMail(t, ctx)
	w.want(t, "labels an hour later", "Email Replies:true:"+other+"|Task Draft (Clio):false:-", state)
}

// ---- Connection health ----

func TestRevokedAccess(t *testing.T) {
	for _, provider := range []string{"gmail", "clio"} {
		t.Run(provider, func(t *testing.T) {
			w := newWorld(t, monday)
			id, kind := w.MailboxID, "gmail_check"
			if provider == "gmail" {
				w.Mailbox.SetRevoked(true)
			} else {
				w.Clio.SetRevoked(true)
				id, kind = w.ClioID, "clio_refresh"
			}
			ctx := w.start(t)
			for range 4 {
				w.mustTick(t, ctx)
				w.WaitForJobs(t)
				w.Clock.Advance(20 * time.Minute)
			}
			w.want(t, "status", "needs_reconnecting", "select status from integrations where id = $1", id)
			w.want(t, "note", "true", "select status_note like '%Reconnect%' from integrations where id = $1", id)
			w.want(t, "the other connection", "connected", "select status from integrations where id <> $1", id)
			w.want(t, "audit events", "1", "select count(*) from audit_events where event_type = $1 and resource_id = $2", provider+".needs_reconnecting", id)
			if w.queued(t, kind) != "1" || w.Jobs(t, kind, "completed") != 1 {
				t.Errorf("%s jobs: %s, of which completed %d; want one, finished", kind, w.queued(t, kind), w.Jobs(t, kind, "completed"))
			}

			// Reconnected: the checks go on.
			w.Mailbox.SetRevoked(false)
			w.Clio.SetRevoked(false)
			w.exec(t, "update integrations set status = 'connected', status_note = '', updated_at = now()")
			w.mustTick(t, ctx)
			w.WaitForJobs(t)
			w.want(t, "checked again", "true", "select last_successful_sync_at is not null from integrations where id = $1", id)
		})
	}
}

// An administrator reconnects while a job still uses the old access.
func TestReconnectedMeanwhileStaysConnected(t *testing.T) {
	w := newWorld(t, monday)
	var c connection
	w.InFirm(t, func(tx pgx.Tx) (err error) {
		c, err = loadConnection(context.Background(), tx, "clio", "")
		return err
	})
	w.exec(t, "update integrations set updated_at = updated_at + interval '1 second'")
	if err := w.deps.finish(context.Background(), w.FirmID, c, clio.ErrNeedsReconnect); err != nil {
		t.Fatal(err)
	}
	w.want(t, "status", "connected", "select status from integrations where id = $1", w.ClioID)
	w.want(t, "audit events", "0", "select count(*) from audit_events")
}

func TestRateLimitSnoozes(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.Mailbox.FailNext(1, gmailfake.Failure{Status: 429, RetryAfter: 10 * time.Minute})
	w.Clio.FailNext(1, 429, 10*time.Minute)
	w.checkMail(t, ctx)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	for _, kind := range []string{"gmail_check", "clio_refresh"} {
		w.want(t, kind, "true", `select state = 'scheduled' and coalesce(cardinality(errors), 0) = 0
			and scheduled_at between now() + interval '9 minutes' and now() + interval '10 minutes'
			from river.river_job where kind = $1`, kind)
	}
	// The snoozed job is still the only one.
	w.mustTick(t, ctx)
	w.mustTick(t, ctx)
	if w.queued(t, "gmail_check") != "1" || w.queued(t, "clio_refresh") != "1" {
		t.Error("a second job was queued while the first was snoozed")
	}
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	if w.Jobs(t, "gmail_check", "completed") != 1 || w.Jobs(t, "clio_refresh", "completed") != 1 {
		t.Error("the snoozed jobs did not finish")
	}
}

func TestOtherFailuresAreRetriedNotHidden(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.Mailbox.FailNext(1, gmailfake.Failure{Method: "getProfile", Status: 400})
	w.Clio.FailNext(1, 500, 0)
	w.checkMail(t, ctx)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	if w.Jobs(t, "gmail_check", "retryable") != 1 || w.Jobs(t, "clio_refresh", "retryable") != 1 {
		t.Error("a failed job is not waiting to be tried again")
	}
	w.want(t, "successful checks", "0", "select count(*) from integrations where last_successful_sync_at is not null")
}

func TestNotConnectedFinishesWithoutWork(t *testing.T) {
	w := newWorld(t, monday)
	w.deps.Connectors.Clio = func(context.Context, string) (clio.Client, error) {
		return nil, fmt.Errorf("opening Clio: %w", connect.ErrNotConnected)
	}
	w.exec(t, "update integrations set status = 'not_connected' where id = $1", w.MailboxID)
	ctx := w.start(t)
	w.checkMail(t, ctx)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	if w.Jobs(t, "gmail_check", "completed") != 1 || w.Jobs(t, "clio_refresh", "completed") != 1 {
		t.Error("the jobs did not finish")
	}
	w.want(t, "successful checks", "0", "select count(*) from integrations where last_successful_sync_at is not null")
}

func TestRetryWaitsStayShort(t *testing.T) {
	t.Parallel()
	for attempt := 1; attempt <= 25; attempt++ {
		wait := time.Until(retryAt(attempt, 5*time.Minute))
		if wait < 5*time.Second || wait > 5*time.Minute {
			t.Errorf("attempt %d waits %s", attempt, wait)
		}
	}
}

// ---- The Clio copy ----

func TestClioCopy(t *testing.T) {
	w := newWorld(t, at("2026-12-22T03:00:00Z")) // still December 21 in New York
	ctx := w.start(t)
	matter := w.Clio.AddMatter(core.Matter{DisplayNumber: "00012-Rivera",
		CustomFields: []core.CustomField{{Name: "DEAD", Value: "No"}, {Name: "TITLE COMPANY", Value: "Example Title"}}}, "DEAD")
	w.Clio.AddRelatedContact(matter, core.Contact{Name: "Dana Pike", Role: "Seller Attorney", Email: dana.Email})
	add := func(name, due string) core.Task {
		date := core.MustDate(due)
		task := core.Task{Name: name, MatterProviderID: matter, DueDate: &date}
		task.ProviderID = w.Clio.AddTask(task)
		return task
	}
	completed := add("a overdue", "2026-12-20")
	deleted := add("b today", "2026-12-21")
	moved := add("c tomorrow", "2026-12-22")
	add("d last day", "2027-02-19")
	add("e too far", "2027-02-20")

	const state = "select string_agg(name || '=' || due_status, ' ' order by name) from clio_tasks"
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "tasks", "a overdue=overdue b today=due_today c tomorrow=upcoming d last day=upcoming", state)
	w.want(t, "tasks with their matter", "4", "select count(*) from clio_tasks t join matters m on m.id = t.matter_id where m.display_reference = '00012-Rivera'")
	w.want(t, "custom fields", "DEAD=No TITLE COMPANY=Example Title", "select string_agg(field_name || '=' || field_value, ' ' order by field_name) from matter_custom_fields")
	w.want(t, "contacts", "dana@pike-law.example Seller Attorney", "select string_agg(email || ' ' || role, '|') from matter_contacts")

	// One completed, one deleted, one moved out of sight and to a matter we do not hold yet.
	completed.Complete = true
	w.Clio.AddTask(completed)
	w.exec(t, "update clio_tasks set provider_task_id = '999999' where provider_task_id = $1", deleted.ProviderID)
	later := core.MustDate("2027-06-01")
	deleted.DueDate, deleted.Name = &later, "b replaced" // so the list no longer has it under its old id
	w.Clio.AddTask(deleted)
	moved.DueDate = &later
	moved.MatterProviderID = w.Clio.AddMatter(core.Matter{DisplayNumber: "00013-Osei"})
	w.Clio.AddTask(moved)

	w.Clock.Advance(15 * time.Minute)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "tasks", "a overdue=completed b today=inactive c tomorrow=upcoming d last day=upcoming", state)
	w.want(t, "the moved task", "2027-06-01 00013-Osei", "select t.due_date || ' ' || m.display_reference from clio_tasks t join matters m on m.id = t.matter_id where t.name = 'c tomorrow'")

	// Nothing is left to read one by one: the list and the matters are two requests, and the
	// clients of the address book, which the refresh has read after it, a third.
	before := w.Clio.Requests()
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	if n := w.Clio.Requests() - before; n != 3 {
		t.Errorf("a refresh with nothing new made %d requests, want 3", n)
	}
}

func TestMissingTasksAreReadAFewAtATime(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	due := core.MustDate("2026-12-21")
	var tasks []core.Task
	for i := range rereadLimit + 5 {
		task := core.Task{Name: fmt.Sprintf("Task %d", i), DueDate: &due}
		task.ProviderID = w.Clio.AddTask(task)
		tasks = append(tasks, task)
	}
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	for _, task := range tasks {
		task.Complete = true
		w.Clio.AddTask(task)
	}
	const open = "select count(*) from clio_tasks where due_status <> 'completed'"
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "open after one refresh", "5", open)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "open after two", "0", open)
}

func TestContactsInBatchesOnceADay(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	due := core.MustDate("2026-12-21")
	for range contactsBatch + 3 { // most have no contacts at all
		matter := w.Clio.AddMatter(core.Matter{})
		w.Clio.AddTask(core.Task{Name: "Follow up", MatterProviderID: matter, DueDate: &due})
	}
	const read = "select count(*) from matters where contacts_synced_at is not null"
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "matters after one batch", fmt.Sprint(contactsBatch), read)
	if w.Jobs(t, "clio_contacts", "scheduled") != 1 {
		t.Error("the rest is not waiting")
	}
	// The follow-up monitor starts a look: the rest waits for it.
	w.exec(t, "insert into daily_runs (firm_id, run_date) values ($1, '2026-12-21')", w.FirmID)
	before := w.Clio.Requests()
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	if w.Clio.Requests() != before || w.Jobs(t, "clio_contacts", "scheduled") != 1 || w.Jobs(t, "clio_refresh", "scheduled") != 1 {
		t.Error("Clio was read while the follow-up monitor was at work, or the work was dropped")
	}
	w.exec(t, "update daily_runs set status = 'completed'")
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "matters", fmt.Sprint(contactsBatch+3), read)

	contactRequests := func() int {
		before := w.Clio.Requests()
		w.run(t, ctx, ContactsArgs{FirmID: w.FirmID})
		return w.Clio.Requests() - before
	}
	w.Clock.Advance(23 * time.Hour)
	if n := contactRequests(); n != 0 {
		t.Errorf("%d requests within the day", n)
	}
	w.Clock.Advance(time.Hour)
	// Two requests for a matter: its related contacts, and its own client.
	if n := contactRequests(); n != 2*contactsBatch {
		t.Errorf("%d requests a day later, want %d", n, 2*contactsBatch)
	}
}
