package sync

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
	"google.golang.org/api/option"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
)

// secondFirm adds a firm with a connected mailbox and a connected Clio.
func (w *world) secondFirm(t *testing.T, timezone string) (firmID, mailboxID string) {
	t.Helper()
	firmID = w.DB.Firm(t, "Second Example")
	w.exec(t, "update firms set timezone = $2 where id = $1", firmID, timezone)
	w.exec(t, "insert into integrations (firm_id, provider, name, status) values ($1, 'gmail', 'Main', 'connected'), ($1, 'clio', 'Clio', 'connected')", firmID)
	return firmID, w.value(t, "select id from integrations where firm_id = $1 and provider = 'gmail'", firmID)
}

// clio opens the firm's stand-in as the adapters give it, so that a test can change one answer.
func (w *world) clio(t *testing.T) clio.Client {
	t.Helper()
	c, err := w.Connectors.Clio(context.Background(), w.FirmID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (w *world) gmail(t *testing.T) gmail.Client {
	t.Helper()
	m, err := w.Connectors.Gmail(context.Background(), w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// One installation, two firms: each is open by its own clock and works on its own date. Mail is
// read for both at any hour.
func TestEachFirmFollowsItsOwnClock(t *testing.T) {
	for _, c := range []struct {
		name, now, timezone string
		first, second       string // the date the monitor is asked for, "" when the firm is closed
	}{
		{"New York is open, Los Angeles not yet", "2026-12-21T15:00:00Z", "America/Los_Angeles", "2026-12-21", ""},
		{"both are open", "2026-12-21T18:00:00Z", "America/Los_Angeles", "2026-12-21", "2026-12-21"},
		{"New York has closed, Los Angeles is open and it is tomorrow in UTC", "2026-12-22T01:00:00Z", "America/Los_Angeles", "", "2026-12-21"},
		{"it is Tuesday in Auckland and Monday in New York", "2026-12-21T21:00:00Z", "Pacific/Auckland", "2026-12-21", "2026-12-22"},
		{"Friday in New York, Saturday in Auckland", "2026-12-18T21:00:00Z", "Pacific/Auckland", "2026-12-18", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, at(c.now))
			second, _ := w.secondFirm(t, c.timezone)
			asked := map[string]string{}
			w.deps.CheckFollowUps = func(ctx context.Context, tx pgx.Tx, firmID string, date core.Date) error {
				var seen string // the transaction is the firm's own
				if err := tx.QueryRow(ctx, "select string_agg(id::text, ',') from firms").Scan(&seen); err != nil || seen != firmID {
					t.Errorf("asked for firm %s in a transaction that sees %s, %v", firmID, seen, err)
				}
				asked[firmID] += date.String()
				return nil
			}
			w.mustTick(t, w.insertOnly(t))
			if asked[w.FirmID] != c.first || asked[second] != c.second {
				t.Errorf("the monitor was asked for %q and %q, want %q and %q", asked[w.FirmID], asked[second], c.first, c.second)
			}
			for firm, date := range map[string]string{w.FirmID: c.first, second: c.second} {
				w.want(t, "mailbox checks of a firm", "1", "select count(*) from river.river_job where kind = 'gmail_check' and args ->> 'firm_id' = $1", firm)
				want := "1"
				if date == "" {
					want = "0"
				}
				w.want(t, "Clio refreshes of a firm", want, "select count(*) from river.river_job where kind = 'clio_refresh' and args ->> 'firm_id' = $1", firm)
				w.want(t, "last day at work", date, "select last_daily_run_on from firms where id = $1", firm)
			}
			w.want(t, "job arguments", "firm_id,integration_id", `select string_agg(distinct k, ',' order by k) from river.river_job, jsonb_object_keys(args) k`)
		})
	}
}

// PRD FR-01 and Workflow D: the interval is the firm's setting, and Clio is read every 15 minutes.
func TestIntervals(t *testing.T) {
	for _, c := range []struct {
		name          string
		poll          int
		ago, mail, cl string
	}{
		{"a minute's interval, half a minute ago", 60, "30 seconds", "0", "0"},
		{"a minute's interval, a minute ago", 60, "60 seconds", "1", "0"},
		{"ten minutes' interval, nine minutes ago", 600, "9 minutes", "0", "0"},
		{"ten minutes' interval, ten minutes ago", 600, "10 minutes", "1", "0"},
		{"Clio 14 minutes ago", 3600, "14 minutes", "0", "0"},
		{"Clio 15 minutes ago", 3600, "15 minutes", "0", "1"},
		{"the longest interval, an hour ago", 3600, "60 minutes", "1", "1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, monday)
			w.exec(t, "update firms set gmail_poll_seconds = $1", c.poll)
			w.exec(t, "update integrations set last_successful_sync_at = $1::timestamptz - $2::interval", monday, c.ago)
			w.mustTick(t, w.insertOnly(t))
			if m, cl := w.queued(t, "gmail_check"), w.queued(t, "clio_refresh"); m != c.mail || cl != c.cl {
				t.Errorf("queued %s mailbox checks and %s Clio refreshes, want %s and %s", m, cl, c.mail, c.cl)
			}
		})
	}
}

// A firm with two mailboxes: each has its own position and its own trouble.
func TestTwoMailboxesOfOneFirm(t *testing.T) {
	w := newWorld(t, monday)
	other := gmailfake.New("bank@firm.example", w.Clock)
	server := httptest.NewServer(other)
	t.Cleanup(server.Close)
	client, err := gmail.New(context.Background(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "stand-in"}), option.WithEndpoint(server.URL))
	if err != nil {
		t.Fatal(err)
	}
	w.exec(t, "insert into integrations (firm_id, provider, name, status) values ($1, 'gmail', 'Bank', 'connected')", w.FirmID)
	bank := w.value(t, "select id from integrations where name = 'Bank'")
	first := w.deps.Connectors.Gmail
	w.deps.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
		if id == bank {
			return client, nil
		}
		return first(ctx, firmID, id)
	}
	ctx := w.start(t)
	tick := func() {
		t.Helper()
		w.Clock.Advance(time.Minute)
		w.mustTick(t, ctx)
		w.WaitForJobs(t)
	}
	tick()
	// Both servers count their ids in the same way, so the same ids mean different emails here.
	w.Mailbox.AddThread(mail("To the closings mailbox"))
	other.AddThread(mail("To the bank mailbox"))
	tick()
	const recorded = "select string_agg(i.name || ': ' || m.subject, ', ' order by i.name) from email_messages m join integrations i on i.id = m.integration_id"
	w.want(t, "recorded", "Bank: To the bank mailbox, Closings mailbox: To the closings mailbox", recorded)
	w.want(t, "ids in use", "1", "select count(distinct provider_message_id) from email_messages")

	w.Mailbox.SetRevoked(true)
	tick()
	w.want(t, "states", "Bank connected, Closings mailbox needs_reconnecting",
		"select string_agg(name || ' ' || status, ', ' order by name) from integrations where provider = 'gmail'")
	other.AddThread(mail("Later"))
	tick()
	w.want(t, "mail of the mailbox that still works", "2", "select count(*) from email_messages where integration_id = $1", bank)
}

// A job that names another firm's mailbox does nothing: the firm cannot see that connection.
func TestAMailboxIsCheckedOnlyForItsOwnFirm(t *testing.T) {
	w := newWorld(t, monday)
	second, _ := w.secondFirm(t, "America/New_York")
	opened := 0
	works := w.deps.Connectors.Gmail
	w.deps.Connectors.Gmail = func(ctx context.Context, _, id string) (gmail.Client, error) {
		opened++
		return works(ctx, w.FirmID, id)
	}
	ctx := w.start(t)
	w.run(t, ctx, MailboxArgs{FirmID: second, IntegrationID: w.MailboxID})
	if opened != 0 {
		t.Error("the second firm opened the first firm's mailbox")
	}
	w.want(t, "positions saved", "0", "select count(*) from integrations where sync_position is not null")
}

// ---- The mailbox check ----

// Only the new message of a conversation is new. What was in it before the mailbox was connected
// gets no answer (DECISIONS 5.4).
func TestANewMessageInAnOldConversation(t *testing.T) {
	w := newWorld(t, monday)
	thread := w.Mailbox.AddThread(mail("Before"), mail("Also before"))
	ctx := w.start(t)
	w.checkMail(t, ctx)
	w.Mailbox.AddMessage(thread, mail("After"))
	w.checkMail(t, ctx)
	w.want(t, "recorded", "After", "select string_agg(subject, ',') from email_messages")
	if len(w.mail) != 1 {
		t.Errorf("OnNewMessage was called %d times", len(w.mail))
	}
}

// When Gmail no longer accepts the position, the mailbox is read again from an hour before the
// last check (DECISIONS 5.2).
func TestHowFarBackAFullResyncLooks(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.checkMail(t, ctx)
	w.Clock.Advance(3 * 24 * time.Hour)
	for subject, before := range map[string]time.Duration{"62 minutes before": 62 * time.Minute, "58 minutes before": 58 * time.Minute, "an hour after": -time.Hour} {
		m := mail(subject)
		m.SentAt = monday.Add(-before)
		w.Mailbox.AddThread(m)
	}
	w.Mailbox.ExpireHistory()
	w.checkMail(t, ctx)
	w.want(t, "recorded", "58 minutes before, an hour after", "select string_agg(subject, ', ' order by received_at) from email_messages")
}

// A conversation can be gone by the time it is read. That is no failure, and the check goes on.
func TestADeletedConversationIsPassedOver(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.checkMail(t, ctx)
	w.Mailbox.AddThread(mail("Deleted"))
	w.Mailbox.AddThread(mail("Still there"))
	w.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.get", Status: 404})
	w.checkMail(t, ctx)
	w.want(t, "recorded", "Still there", "select string_agg(subject, ',') from email_messages")
	w.want(t, "position", w.Mailbox.Position(), "select sync_position from integrations where id = $1", w.MailboxID)
	if w.Jobs(t, "gmail_check", "completed") != 2 {
		t.Error("the check did not finish")
	}
}

// Gmail stops answering in the middle of a check. Nothing is lost and nothing comes twice.
func TestACheckThatIsCutShort(t *testing.T) {
	for _, c := range []struct {
		name    string
		failure gmailfake.Failure
		state   string // of the job
		status  string // of the connection
	}{
		{"too many requests", gmailfake.Failure{Method: "threads.get", Status: 429, RetryAfter: 5 * time.Minute}, "scheduled", "connected"},
		{"access withdrawn", gmailfake.Failure{Method: "threads.get", Status: 401, Reason: "authError"}, "completed", "needs_reconnecting"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, monday)
			ctx := w.start(t)
			w.checkMail(t, ctx)
			before := w.Mailbox.Position()
			w.Mailbox.AddThread(mail("One"))
			w.Mailbox.AddThread(mail("Two"))
			w.Clock.Advance(time.Minute)
			w.Mailbox.FailNext(1, c.failure)
			w.checkMail(t, ctx)
			w.want(t, "position", before, "select sync_position from integrations where id = $1", w.MailboxID)
			w.want(t, "status", c.status, "select status from integrations where id = $1", w.MailboxID)
			w.want(t, "last successful check", "true", "select last_successful_sync_at = $2 from integrations where id = $1", w.MailboxID, monday)
			w.want(t, "job", c.state, "select state from river.river_job where kind = 'gmail_check' order by id desc limit 1")

			w.exec(t, "update integrations set status = 'connected' where id = $1", w.MailboxID)
			w.RunWaitingJobsNow(t)
			w.Clock.Advance(time.Minute)
			w.mustTick(t, ctx)
			w.WaitForJobs(t)
			w.want(t, "recorded in the end", "One,Two", "select string_agg(subject, ',' order by subject) from email_messages")
			if len(w.mail) != 2 {
				t.Errorf("OnNewMessage was called %d times", len(w.mail))
			}
		})
	}
}

// during is a mailbox in which something happens while its changes are being read.
type during struct {
	gmail.Client
	happens func()
}

func (d during) Changes(ctx context.Context, position string) (gmail.ChangeSet, error) {
	changes, err := d.Client.Changes(ctx, position)
	d.happens()
	return changes, err
}

// An administrator connects another account to the mailbox while a check is under way. The check
// may not write the old account's position over the new one's.
func TestAPositionThatChangedMeanwhileIsKept(t *testing.T) {
	w := newWorld(t, monday)
	mailbox := during{w.gmail(t), func() { w.exec(t, "update integrations set sync_position = '77' where id = $1", w.MailboxID) }}
	w.deps.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return mailbox, nil }
	ctx := w.start(t)
	w.checkMail(t, ctx)
	w.Mailbox.AddThread(mail("From the old account"))
	w.checkMail(t, ctx)
	w.want(t, "position", "77", "select sync_position from integrations where id = $1", w.MailboxID)
	w.want(t, "messages of the old account", "0", "select count(*) from email_messages")
	if w.Jobs(t, "gmail_check", "retryable") != 1 {
		t.Error("the check is not repeated")
	}
}

// Reading the labels is separate from reading the mail: a failure there costs no email.
func TestLabelsThatCannotBeReadDoNotHoldBackMail(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.Mailbox.FailNext(1, gmailfake.Failure{Method: "labels.list", Status: 400})
	w.checkMail(t, ctx)
	w.want(t, "position", w.Mailbox.Position(), "select sync_position from integrations where id = $1", w.MailboxID)
	w.want(t, "labels known", "0", "select count(*) from gmail_labels")
	if w.Jobs(t, "gmail_check", "retryable") != 1 {
		t.Error("the failure was hidden")
	}
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "labels known", "2", "select count(*) from gmail_labels")
}

// ---- The copy of Clio ----

// oddClio is the firm's Clio with some records that cannot be read.
type oddClio struct {
	clio.Client
	broken map[string]error
}

func (c oddClio) Task(ctx context.Context, id string) (core.Task, error) {
	if err := c.broken[id]; err != nil {
		return core.Task{}, err
	}
	return c.Client.Task(ctx, id)
}

func (c oddClio) RelatedContacts(ctx context.Context, matterID string) ([]core.Contact, error) {
	if err := c.broken[matterID]; err != nil {
		return nil, err
	}
	return c.Client.RelatedContacts(ctx, matterID)
}

func (w *world) breaks(t *testing.T) map[string]error {
	t.Helper()
	odd := oddClio{w.clio(t), map[string]error{}}
	w.deps.Connectors.Clio = func(context.Context, string) (clio.Client, error) { return odd, nil }
	return odd.broken
}

func (w *world) addTask(name, due, matter string) core.Task {
	date := core.MustDate(due)
	task := core.Task{Name: name, DueDate: &date, MatterProviderID: matter}
	task.ProviderID = w.Clio.AddTask(task)
	return task
}

// PRD FR-03: a task is classified again when the date changes, by the firm's calendar.
func TestTheCopyIsClassifiedAgainOnANewDay(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.addTask("a", "2026-12-20", "")
	w.addTask("b", "2026-12-21", "")
	w.addTask("c", "2026-12-22", "")
	const state = "select string_agg(name || '=' || due_status, ' ' order by name) from clio_tasks"
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "on Monday", "a=overdue b=due_today c=upcoming", state)
	w.Clock.Advance(24 * time.Hour)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "on Tuesday", "a=overdue b=overdue c=due_today", state)
}

// One task that Clio cannot give does not hide the others, and the copy does not pass as fresh.
func TestOneUnreadableTaskDoesNotHideTheOthers(t *testing.T) {
	w := newWorld(t, monday)
	broken := w.breaks(t)
	ctx := w.start(t)
	stuck, done := w.addTask("stuck", "2026-12-21", ""), w.addTask("done", "2026-12-21", "")
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	const state = "select string_agg(name || '=' || due_status, ' ' order by name) from clio_tasks"

	// Both were completed, so neither is in Clio's list any more and each is read by itself.
	for _, task := range []core.Task{stuck, done} {
		task.Complete = true
		w.Clio.AddTask(task)
	}
	w.addTask("new", "2026-12-21", "")
	broken[stuck.ProviderID] = &clio.StatusError{Code: 500}
	w.Clock.Advance(15 * time.Minute)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "the copy", "done=completed new=due_today stuck=due_today", state)
	w.want(t, "last successful refresh", "true", "select last_successful_sync_at = $2 from integrations where id = $1", w.ClioID, monday)
	if w.Jobs(t, "clio_refresh", "retryable") != 1 {
		t.Error("the failure was hidden")
	}
	delete(broken, stuck.ProviderID)
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "the copy after the next try", "done=completed new=due_today stuck=completed", state)
	w.want(t, "last successful refresh", "true", "select last_successful_sync_at = $2 from integrations where id = $1", w.ClioID, w.Clock.Now())
}

func TestContactsOfTheMattersInUse(t *testing.T) {
	w := newWorld(t, monday)
	broken := w.breaks(t)
	ctx := w.start(t)
	matters, tasks := map[string]string{}, map[string]core.Task{}
	for _, name := range []string{"open", "stuck", "hidden", "finished"} {
		matters[name] = w.Clio.AddMatter(core.Matter{DisplayNumber: name})
		w.Clio.AddRelatedContact(matters[name], core.Contact{Name: "Dana Pike", Role: "Seller Attorney", Email: dana.Email})
		tasks[name] = w.addTask(name, "2026-12-21", matters[name])
	}
	broken[matters["stuck"]] = &clio.StatusError{Code: 500}
	broken[matters["hidden"]] = clio.ErrNotFound
	// We hold the last matter with a task that turns out to be completed.
	w.exec(t, "insert into clio_tasks (firm_id, provider_task_id, name, due_status) values ($1, $2, 'finished', 'overdue')", w.FirmID, tasks["finished"].ProviderID)
	finished := tasks["finished"]
	finished.Complete = true
	w.Clio.AddTask(finished)

	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	const contacts = `select string_agg(m.display_reference || ':' || (select count(*) from matter_contacts c where c.matter_id = m.id) || ':' || (m.contacts_synced_at is not null), ' ' order by m.display_reference) from matters m`
	w.want(t, "contacts", "finished:0:false hidden:0:true open:1:true stuck:0:false", contacts)
	if w.Jobs(t, "clio_contacts", "retryable") != 1 {
		t.Error("the matter that could not be read was forgotten")
	}
	delete(broken, matters["stuck"])
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "contacts after the next try", "finished:0:false hidden:0:true open:1:true stuck:1:true", contacts)

	// A contact that is taken off the matter is gone from the copy a day later. Then we may no
	// longer see another matter at all, and what we held of it goes too.
	broken[matters["open"]] = clio.ErrNotFound
	w.Clock.Advance(25 * time.Hour)
	w.run(t, ctx, ContactsArgs{FirmID: w.FirmID})
	w.want(t, "contacts a day later", "finished:0:false hidden:0:true open:0:true stuck:1:true", contacts)
}

// Clio refuses the saved access while contacts are read: an administrator must hear of it.
func TestAccessWithdrawnWhileContactsAreRead(t *testing.T) {
	w := newWorld(t, monday)
	broken := w.breaks(t)
	ctx := w.start(t)
	matter := w.Clio.AddMatter(core.Matter{})
	w.addTask("Follow up", "2026-12-21", matter)
	broken[matter] = clio.ErrNeedsReconnect
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "status", "needs_reconnecting", "select status from integrations where id = $1", w.ClioID)
	w.want(t, "audit records", "1", "select count(*) from audit_events where event_type = 'clio.needs_reconnecting' and resource_id = $1", w.ClioID)
	w.want(t, "tasks", "1", "select count(*) from clio_tasks")
	if w.Jobs(t, "clio_contacts", "completed") != 1 {
		t.Error("the job goes on asking")
	}
}

// Two firms can have records with the same ids: Clio numbers each account by itself.
func TestTheCopyOfOneFirmLeavesAnotherAlone(t *testing.T) {
	w := newWorld(t, monday)
	second, _ := w.secondFirm(t, "America/New_York")
	matter := w.Clio.AddMatter(core.Matter{DisplayNumber: "Ours"})
	task := w.addTask("Ours", "2026-12-21", matter)
	w.exec(t, "insert into matters (firm_id, provider_matter_id, display_reference) values ($1, $2, 'Theirs')", second, matter)
	w.exec(t, `insert into clio_tasks (firm_id, provider_task_id, name, due_status, due_date) values
		($1, $2, 'Theirs', 'upcoming', '2026-12-30'), ($1, '88', 'Not in our list', 'overdue', '2026-12-01')`, second, task.ProviderID)
	w.start(t)
	w.run(t, w.insertOnly(t), ClioArgs{FirmID: w.FirmID})
	w.want(t, "their copy", "Not in our list overdue,Theirs upcoming", "select string_agg(name || ' ' || due_status, ',' order by name) from clio_tasks where firm_id = $1", second)
	w.want(t, "their matter", "Theirs", "select display_reference from matters where firm_id = $1", second)
	w.want(t, "our copy", "Ours due_today Ours", "select t.name || ' ' || t.due_status || ' ' || m.display_reference from clio_tasks t join matters m on m.id = t.matter_id where t.firm_id = $1", w.FirmID)
	w.want(t, "their last refresh", "", "select last_successful_sync_at from integrations where firm_id = $1 and provider = 'clio'", second)
}

// A failing tick or refresh is tried again soon: a short outage must not stop the clockwork for
// hours, as the queue's own waits would.
func TestEveryClockworkJobComesBackSoon(t *testing.T) {
	w := newWorld(t, monday)
	w.exec(t, "update firms set timezone = 'Nowhere/Land'") // the tick and the Clio jobs cannot work
	w.deps.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) {
		return nil, errors.New("the key cannot be read")
	}
	w.exec(t, "update integrations set last_successful_sync_at = $1", monday) // so the tick itself queues nothing
	// Each has failed nine times already.
	for kind, args := range map[string]any{"sync_tick": TickArgs{}, "clio_refresh": ClioArgs{w.FirmID}, "clio_contacts": ContactsArgs{w.FirmID}, "clio_clients": ClientsArgs{w.FirmID}, "gmail_check": MailboxArgs{w.FirmID, w.MailboxID}} {
		w.exec(t, "insert into river.river_job (kind, args, state, attempt, max_attempts) values ($1, $2, 'available', 9, 25)", kind, args)
	}
	w.start(t)
	w.WaitForJobs(t)
	got := w.value(t, `select string_agg(kind || ' ' || state || ' ' || (scheduled_at between now() + interval '30 seconds' and now() + $1::interval), ', ' order by kind)
		from river.river_job where kind <> 'sync_tick'`, "5 minutes")
	if want := "clio_clients retryable true, clio_contacts retryable true, clio_refresh retryable true, gmail_check retryable true"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	w.want(t, "the tick", "retryable true", "select state || ' ' || (scheduled_at between now() + interval '30 seconds' and now() + interval '1 minute') from river.river_job where kind = 'sync_tick'")
}
