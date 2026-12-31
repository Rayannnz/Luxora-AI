package sync

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/riverqueue/river"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
)

// fault is something the database refuses, and the way back.
type fault struct{ breaks, restores string }

// without makes every statement that names the column fail.
func without(table, column string) fault {
	return fault{fmt.Sprintf("alter table %s rename column %s to out_of_reach", table, column),
		fmt.Sprintf("alter table %s rename column out_of_reach to %s", table, column)}
}

// refusing makes writes to a table fail. when says which: "insert on t for each statement".
func refusing(when, table string) fault {
	return fault{`create or replace function refuse() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$;
		create trigger refuse before ` + when + " execute function refuse()", "drop trigger refuse on " + table}
}

// everything a job of this package may write, but the queue.
const everything = `select concat_ws(' | ', (select string_agg(i::text, ',' order by i.id) from integrations i), (select string_agg(m::text, ',' order by m.id) from matters m),
	(select string_agg(c::text, ',' order by c.id) from clio_tasks c), (select string_agg(x::text, ',') from matter_contacts x),
	(select string_agg(e::text, ',' order by e.id) from email_messages e), (select string_agg(l::text, ',' order by l.label_name) from gmail_labels l),
	(select string_agg(f::text, ',' order by f.id) from firms f), (select count(*) from river.river_job), (select count(*) from audit_events),
	(select string_agg(w::text, ',' order by w.kind, w.email) from watched_contacts w))`

// A database that refuses one step of a job fails the job, so that it is tried again. What the
// step belonged to is not half saved, and nothing says that the check went well.
func TestAJobThatCannotSaveSavesNothing(t *testing.T) {
	refresh := func(w *world, ctx context.Context) error {
		return (&clioWorker{Deps: w.deps}).Work(ctx, &river.Job[ClioArgs]{Args: ClioArgs{FirmID: w.FirmID}})
	}
	contacts := func(w *world, ctx context.Context) error {
		return (&contactsWorker{Deps: w.deps}).Work(ctx, &river.Job[ContactsArgs]{Args: ContactsArgs{FirmID: w.FirmID}})
	}
	clients := func(w *world, ctx context.Context) error { return w.follow(ctx) }
	mailbox := func(w *world, ctx context.Context) error {
		return (&mailboxWorker{Deps: w.deps}).Work(ctx, &river.Job[MailboxArgs]{Args: MailboxArgs{FirmID: w.FirmID, IntegrationID: w.MailboxID}})
	}
	tick := func(w *world, ctx context.Context) error { return w.tick(ctx) }
	for _, c := range []struct {
		name  string
		job   func(w *world, ctx context.Context) error
		fault fault
	}{
		{"Clio, the firm", refresh, without("firms", "footer")},
		{"Clio, whether the monitor is at work", refresh, without("daily_runs", "status")},
		{"Clio, the connection", refresh, without("integrations", "sync_position")},
		{"Clio, the tasks it did not list", refresh, without("clio_tasks", "last_synced_at")},
		{"Clio, a matter", refresh, refusing("insert on matters for each statement", "matters")},
		{"Clio, a task", refresh, refusing("insert on clio_tasks for each statement", "clio_tasks")},
		{"Clio, a task that is gone", refresh, refusing("update on clio_tasks for each row when (new.due_status = 'inactive')", "clio_tasks")},
		{"Clio, the time of the refresh", refresh, refusing("update on integrations for each statement", "integrations")},
		{"Clio, the job for the contacts", refresh, refusing("insert on river.river_job for each statement", "river.river_job")},
		{"contacts, the matters", contacts, without("matters", "contacts_synced_at")},
		{"contacts, one matter's", contacts, refusing("insert on matter_contacts for each statement", "matter_contacts")},
		{"contacts, when they were read", contacts, refusing("update on matters for each statement", "matters")},
		{"clients, the contacts staff took", clients, without("watched_contacts", "provider_contact_id")},
		{"clients, an address that left", clients, refusing("delete on watched_contacts for each statement", "watched_contacts")},
		{"clients, an address that came", clients, refusing("insert on watched_contacts for each statement", "watched_contacts")},
		// After the contacts that staff took have been changed: those changes go too.
		{"clients, a client who left", clients, refusing("delete on watched_contacts for each row when (old.automatic)", "watched_contacts")},
		{"clients, a client who came", clients, refusing("insert on watched_contacts for each row when (new.automatic)", "watched_contacts")},
		{"mailbox, the connection", mailbox, without("integrations", "sync_position")},
		{"mailbox, the messages it has", mailbox, without("email_messages", "provider_message_id")},
		{"mailbox, a message", mailbox, refusing("insert on email_messages for each statement", "email_messages")},
		{"mailbox, how far it got", mailbox, refusing("update on integrations for each statement", "integrations")},
		{"tick, the firms", tick, fault{"alter function system_firms() rename to out_of_reach", "alter function out_of_reach() rename to system_firms"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, monday)
			ctx := w.insertOnly(t)
			matter := w.Clio.AddMatter(core.Matter{DisplayNumber: "00012-Rivera"})
			w.Clio.AddRelatedContact(matter, core.Contact{Name: "Dana Pike", Role: "Seller Attorney", Email: dana.Email})
			// A client whom the priority list lacks, and an address on it that is no client's any more.
			w.Clio.SetClient(matter, core.Contact{Name: "Rosa Rivera", Email: "rosa@rivera.example"})
			w.exec(t, `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id, automatic)
				values ($1, 'priority', 'Ada Okafor', 'ada@okafor.example', '5', true)`, w.FirmID)
			// A contact that staff took, whose address changed in Clio since.
			title := w.Clio.AddContact(core.Contact{Name: "Northgate Title", Email: "desk@northgate-title.example"})
			w.exec(t, `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id) values ($1, 'vip', 'Northgate Title', 'orders@northgate-title.example', $2)`, w.FirmID, title)
			w.addTask("a", "2026-12-21", matter)
			w.exec(t, "insert into matters (firm_id, provider_matter_id) values ($1, $2)", w.FirmID, matter)
			w.exec(t, `insert into clio_tasks (firm_id, provider_task_id, matter_id, name, due_status)
				select $1, '999999', id, 'deleted in Clio', 'overdue' from matters`, w.FirmID)
			w.exec(t, "update integrations set sync_position = $2 where id = $1", w.MailboxID, w.Mailbox.Position())
			w.Mailbox.AddThread(mail("One"))

			before := w.value(t, everything)
			w.exec(t, c.fault.breaks)
			err := c.job(w, ctx)
			var refused *pgconn.PgError
			if !errors.As(err, &refused) {
				t.Errorf("got %v, want the database's error", err)
			}
			w.exec(t, c.fault.restores)
			if after := w.value(t, everything); after != before {
				t.Errorf("saved all the same:\n%s\nbefore:\n%s", after, before)
			}
			if err := c.job(w, ctx); err != nil {
				t.Errorf("the next attempt: %v", err)
			}
			if w.value(t, everything) == before {
				t.Error("the next attempt saved nothing")
			}
		})
	}
}

// The mail comes first in a tick, and a fault there does not keep the monitor from its work. The
// queue refuses every job here, or the connections cannot be read.
func TestAFaultWithTheMailboxesDoesNotStopTheMonitor(t *testing.T) {
	for name, f := range map[string]fault{
		"the queue":       refusing("insert on river.river_job for each statement", "river.river_job"),
		"the connections": without("integrations", "last_successful_sync_at"),
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, monday)
			ctx := w.insertOnly(t)
			w.mustTick(t, ctx)
			w.exec(t, "delete from river.river_job")
			w.exec(t, f.breaks)
			var refused *pgconn.PgError
			for range 2 {
				if err := w.tick(ctx); !errors.As(err, &refused) {
					t.Errorf("got %v, want the database's error", err)
				}
			}
			if len(w.runs) != 3 {
				t.Errorf("the monitor was asked %d times in three ticks", len(w.runs))
			}
			w.exec(t, f.restores)
			w.mustTick(t, ctx)
			if w.queued(t, "gmail_check") != "1" || w.queued(t, "clio_refresh") != "1" {
				t.Error("the next tick did not start the checks")
			}
		})
	}
}

// The day on which the monitor was at work cannot be saved. The monitor does not start without it,
// and the mail and the copy of Clio go on.
func TestAFaultWithTheMonitorsDayDoesNotStopTheChecks(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.insertOnly(t)
	f := refusing("update on firms for each statement", "firms")
	w.exec(t, f.breaks)
	var refused *pgconn.PgError
	if err := w.tick(ctx); !errors.As(err, &refused) || len(w.runs) != 0 {
		t.Errorf("got %v and the monitor was asked %d times, want the database's error and none", err, len(w.runs))
	}
	if w.queued(t, "gmail_check") != "1" || w.queued(t, "clio_refresh") != "1" {
		t.Error("the checks were not started")
	}
	w.exec(t, f.restores)
	w.mustTick(t, ctx)
	w.want(t, "the monitor's day", "2026-12-21", "select last_daily_run_on from firms where id = $1", w.FirmID)
}

// The labels are looked for after the mail, so a fault there leaves the mail saved.
func TestALabelThatCannotBeNotedIsLookedForAgain(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	f := refusing("insert on gmail_labels for each statement", "gmail_labels")
	w.exec(t, f.breaks)
	w.checkMail(t, ctx)
	w.want(t, "position", w.Mailbox.Position(), "select sync_position from integrations where id = $1", w.MailboxID)
	if w.Jobs(t, "gmail_check", "retryable") != 1 {
		t.Error("the failure was hidden")
	}
	w.exec(t, f.restores)
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "labels known", "2", "select count(*) from gmail_labels")
}

func TestAProgramWithoutAMonitorSaysSo(t *testing.T) {
	w := newWorld(t, monday)
	w.deps.CheckFollowUps = nil
	err := w.tick(w.insertOnly(t))
	if want := fmt.Sprintf("sync: firm %s: the program has no CheckFollowUps", w.FirmID); err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	if w.queued(t, "gmail_check") != "1" {
		t.Error("the mailbox is not checked")
	}
	w.want(t, "the monitor counts as run", "", "select last_daily_run_on from firms where id = $1", w.FirmID)
}

func TestAClioThatIsNotConnectedIsNotAsked(t *testing.T) {
	w := newWorld(t, monday)
	w.addTask("a", "2026-12-21", "")
	w.exec(t, "update integrations set status = 'not_connected' where id = $1", w.ClioID)
	ctx := w.start(t)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.run(t, ctx, ContactsArgs{FirmID: w.FirmID})
	if n := w.Clio.Requests(); n != 0 {
		t.Errorf("%d requests to Clio", n)
	}
	w.want(t, "jobs", "completed 2", "select string_agg(state || ' ' || n, ',') from (select state, count(*) n from river.river_job group by 1) s")
	w.want(t, "tasks", "0", "select count(*) from clio_tasks")
}

// Clio's allowance runs out while the missing tasks are read one by one. The rest is not asked
// for, the copy stays as it was, and the job waits as long as Clio says.
func TestClioRefusesInTheMiddleOfARefresh(t *testing.T) {
	w := newWorld(t, monday)
	broken := w.breaks(t)
	ctx := w.start(t)
	task := w.addTask("a", "2026-12-21", "")
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	task.Complete = true // no longer in the list
	w.Clio.AddTask(task)
	w.addTask("new", "2026-12-21", "")
	broken[task.ProviderID] = &clio.RateLimitError{RetryAfter: 10 * time.Minute}
	w.Clock.Advance(15 * time.Minute)
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	const state = "select string_agg(name || '=' || due_status, ' ' order by name) from clio_tasks"
	w.want(t, "the copy", "a=due_today", state)
	w.want(t, "the job", "scheduled true", `select state || ' ' || (scheduled_at > now() + interval '9 minutes') from river.river_job where kind = 'clio_refresh' order by id desc limit 1`)
	delete(broken, task.ProviderID)
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "the copy after the wait", "a=completed new=due_today", state)
}

// noMatters is a Clio that lists the tasks and cannot give their matters.
type noMatters struct{ clio.Client }

func (noMatters) Matters(context.Context, []string) ([]core.Matter, error) {
	return nil, &clio.StatusError{Code: 500}
}

// A task without its matter would look like a task that belongs to none.
func TestTasksAreNotSavedWithoutTheirMatters(t *testing.T) {
	w := newWorld(t, monday)
	real := w.clio(t)
	w.deps.Connectors.Clio = func(context.Context, string) (clio.Client, error) { return noMatters{real}, nil }
	w.addTask("a", "2026-12-21", w.Clio.AddMatter(core.Matter{DisplayNumber: "00012-Rivera"}))
	w.run(t, w.start(t), ClioArgs{FirmID: w.FirmID})
	w.want(t, "tasks", "0", "select count(*) from clio_tasks")
	w.want(t, "last successful refresh", "", "select last_successful_sync_at from integrations where id = $1", w.ClioID)
	if w.Jobs(t, "clio_refresh", "retryable") != 1 {
		t.Error("the failure was hidden")
	}
}

// reading is a mailbox in which something happens each time a conversation was read.
type reading struct {
	gmail.Client
	happens func(core.Thread)
}

func (r reading) Thread(ctx context.Context, id string) (core.Thread, error) {
	thread, err := r.Client.Thread(ctx, id)
	r.happens(thread)
	return thread, err
}

// Another check recorded the message after this one had looked which messages it has. It is not
// recorded, or answered, a second time.
func TestAMessageThatAnotherCheckRecordedMeanwhile(t *testing.T) {
	w := newWorld(t, monday)
	mailbox := reading{w.gmail(t), func(thread core.Thread) {
		for _, m := range thread.Messages {
			w.exec(t, `insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, subject, received_at)
				values ($1, $2, $3, $4, 'recorded by the other check', now())`, w.FirmID, w.MailboxID, m.ID, m.ThreadID)
		}
	}}
	w.deps.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) { return mailbox, nil }
	ctx := w.start(t)
	w.checkMail(t, ctx)
	w.Mailbox.AddThread(mail("One"))
	w.checkMail(t, ctx)
	w.want(t, "messages", "recorded by the other check", "select string_agg(subject, ',') from email_messages")
	w.want(t, "position", w.Mailbox.Position(), "select sync_position from integrations where id = $1", w.MailboxID)
	if len(w.mail) != 0 {
		t.Errorf("OnNewMessage was called %d times", len(w.mail))
	}
}

// A conversation that could not be noted under its matter is read again, and its email is
// recorded and answered once.
func TestAConversationThatCouldNotBeNotedIsReadAgain(t *testing.T) {
	w := newWorld(t, monday)
	notes, calls := w.deps.OnThread, 0
	w.deps.OnThread = func(ctx context.Context, firmID, mailboxID string, thread core.Thread) error {
		if calls++; calls == 1 {
			return errors.New("not noted")
		}
		return notes(ctx, firmID, mailboxID, thread)
	}
	ctx := w.start(t)
	w.checkMail(t, ctx)
	before := w.Mailbox.Position()
	thread := w.Mailbox.AddThread(mail("One"))
	w.checkMail(t, ctx)
	w.want(t, "position", before, "select sync_position from integrations where id = $1", w.MailboxID)
	w.want(t, "messages", "1", "select count(*) from email_messages")
	// The message is known by now. Its conversation is read again when the next one arrives in it.
	w.Mailbox.AddMessage(thread, mail("Re: One"))
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "position after the next try", w.Mailbox.Position(), "select sync_position from integrations where id = $1", w.MailboxID)
	if len(w.mail) != 2 || len(w.read) != 1 {
		t.Errorf("OnNewMessage was called %d times and the conversation was noted %d times; want 2 and 1", len(w.mail), len(w.read))
	}
}

// With much mail, what was found is saved in batches. A batch that cannot be saved ends the check
// there: the position does not pass over it.
func TestABatchThatCannotBeSavedEndsTheCheck(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.checkMail(t, ctx)
	before := w.Mailbox.Position()
	for i := range saveEvery + 5 {
		w.Mailbox.AddThread(mail(fmt.Sprint("Email ", i)))
	}
	f := refusing("insert on email_messages for each statement", "email_messages")
	w.exec(t, f.breaks)
	w.checkMail(t, ctx)
	if len(w.read) != saveEvery {
		t.Errorf("%d conversations were read, want %d", len(w.read), saveEvery)
	}
	w.want(t, "position", before, "select sync_position from integrations where id = $1", w.MailboxID)
	w.exec(t, f.restores)
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "messages in the end", fmt.Sprint(saveEvery+5), "select count(*) from email_messages")
}
