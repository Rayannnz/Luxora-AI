package sync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

const (
	horizonDays = 60
	// rereadLimit bounds the tasks read one by one in a refresh. The rest wait for the next.
	rereadLimit = 20
	// Contacts cost one request per matter. Ten matters every 20 seconds is 30 requests a
	// minute, which leaves room under Clio's 50 for people's own actions.
	contactsBatch = 10
	contactsPause = 20 * time.Second
	contactsEvery = 24 * time.Hour
	// monitorPause is how long Clio work stands aside before it looks again whether the
	// follow-up monitor has finished its look.
	monitorPause = time.Minute
)

// ClioArgs refreshes our copy of a firm's open tasks and their matters.
type ClioArgs struct {
	FirmID string `json:"firm_id"`
}

func (ClioArgs) Kind() string                 { return "clio_refresh" }
func (ClioArgs) InsertOpts() river.InsertOpts { return oneAtATime() }

// ContactsArgs refreshes the related contacts of the matters that have open tasks, a few
// matters each time it runs.
type ContactsArgs struct {
	FirmID string `json:"firm_id"`
}

func (ContactsArgs) Kind() string                 { return "clio_contacts" }
func (ContactsArgs) InsertOpts() river.InsertOpts { return oneAtATime() }

// ClientsArgs makes the lists of priority contacts and VIP clients follow Clio's address book
// (DECISIONS.md 16.6): every client with an email address is a priority contact, and a contact
// that staff took from Clio says what Clio says now.
type ClientsArgs struct {
	FirmID string `json:"firm_id"`
}

func (ClientsArgs) Kind() string                 { return "clio_clients" }
func (ClientsArgs) InsertOpts() river.InsertOpts { return oneAtATime() }

// openClio returns a nil client when there is nothing to do: Clio is not connected. While the
// follow-up monitor is at work it returns an error that puts the job off.
func (d Deps) openClio(ctx context.Context, firmID string) (clio.Client, connection, core.Date, error) {
	var c connection
	var today core.Date
	var running bool
	err := db.WithFirm(ctx, d.Pool, firmID, func(tx pgx.Tx) error {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		loc, err := firm.Location()
		if err != nil {
			return err
		}
		today = core.On(d.Clock.Now(), loc)
		if running, err = followUpsRunning(ctx, tx, today); err != nil {
			return err
		}
		c, err = loadConnection(ctx, tx, "clio", "")
		return err
	})
	switch {
	case err != nil:
		return nil, c, today, fmt.Errorf("sync: %w", err)
	case !c.connected:
		return nil, c, today, nil
	case running:
		return nil, c, today, river.JobSnooze(monitorPause)
	}
	client, err := d.Connectors.Clio(ctx, firmID)
	if err != nil {
		return nil, c, today, d.finish(ctx, firmID, c, err)
	}
	return client, c, today, nil
}

type clioWorker struct {
	river.WorkerDefaults[ClioArgs]
	Deps
}

// Timeout: a large firm's lists take many pages, and the client waits when Clio's allowance
// for the minute is used up.
func (w *clioWorker) Timeout(*river.Job[ClioArgs]) time.Duration { return 15 * time.Minute }

func (w *clioWorker) NextRetry(job *river.Job[ClioArgs]) time.Time {
	return retryAt(job.Attempt, 5*time.Minute)
}

func (w *clioWorker) Work(ctx context.Context, job *river.Job[ClioArgs]) error {
	client, c, today, err := w.openClio(ctx, job.Args.FirmID)
	if err != nil || client == nil {
		return err
	}
	if err = w.refresh(ctx, job.Args.FirmID, c, client, today); err != nil {
		err = fmt.Errorf("sync: refreshing Clio: %w", err)
	}
	return w.finish(ctx, job.Args.FirmID, c, err)
}

func (w *clioWorker) refresh(ctx context.Context, firmID string, c connection, client clio.Client, today core.Date) error {
	started := w.Clock.Now()
	horizon := today.AddDays(horizonDays)
	tasks, err := client.TasksDueBy(ctx, horizon)
	if err != nil {
		return err
	}
	listed := make([]string, len(tasks))
	for i, t := range tasks {
		listed[i] = t.ProviderID
	}

	missing, err := w.unlisted(ctx, firmID, listed, horizon)
	if err != nil {
		return err
	}
	var gone []string
	var problems []error
	for _, id := range missing {
		task, err := client.Task(ctx, id)
		switch {
		case err == nil:
			tasks = append(tasks, task)
		case errors.Is(err, clio.ErrNotFound):
			gone = append(gone, id)
		case mustStop(ctx, err):
			return err
		default:
			problems = append(problems, fmt.Errorf("task %s: %w", id, err))
		}
	}

	var matterIDs []string
	for _, t := range tasks {
		if t.MatterProviderID != "" {
			matterIDs = append(matterIDs, t.MatterProviderID)
		}
	}
	var matters []core.Matter
	if len(matterIDs) > 0 {
		if matters, err = client.Matters(ctx, matterIDs); err != nil {
			return err
		}
	}

	err = db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		for _, m := range matters { // before the tasks, which point at them
			if _, err := store.SaveMatter(ctx, tx, m); err != nil {
				return err
			}
		}
		for _, t := range tasks {
			if _, err := store.SaveTask(ctx, tx, t, rules.Classify(t, today)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `update clio_tasks set due_status = 'inactive', last_synced_at = now()
			where provider_task_id = any($1)`, gone); err != nil {
			return err
		}
		if len(problems) == 0 {
			if _, err := tx.Exec(ctx, "update integrations set last_successful_sync_at = $2 where id = $1", c.id, started); err != nil {
				return err
			}
		}
		if _, err := queue.Insert(ctx, tx, ClientsArgs{FirmID: firmID}, nil); err != nil {
			return err
		}
		_, err := queue.Insert(ctx, tx, ContactsArgs{FirmID: firmID}, nil)
		return err
	})
	if err != nil {
		return err
	}
	w.Log.Info("sync: Clio copy refreshed", "firm_id", firmID, "tasks", len(tasks), "matters", len(matters),
		"reread", len(missing), "gone", len(gone), "failed", len(problems))
	return errors.Join(problems...)
}

// unlisted returns tasks we hold as open that Clio should have listed and did not, those not
// read for the longest time first. A task due after the horizon is not expected in the list.
func (w *clioWorker) unlisted(ctx context.Context, firmID string, listed []string, horizon core.Date) (ids []string, err error) {
	err = db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select provider_task_id from clio_tasks
			where due_status not in ('completed', 'inactive')
			  and (due_date is null or due_date <= $1) and provider_task_id <> all($2)
			order by last_synced_at limit $3`, horizon, listed, rereadLimit)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return ids, err
}

type contactsWorker struct {
	river.WorkerDefaults[ContactsArgs]
	Deps
}

func (w *contactsWorker) NextRetry(job *river.Job[ContactsArgs]) time.Time {
	return retryAt(job.Attempt, 5*time.Minute)
}

func (w *contactsWorker) Work(ctx context.Context, job *river.Job[ContactsArgs]) error {
	client, c, _, err := w.openClio(ctx, job.Args.FirmID)
	if err != nil || client == nil {
		return err
	}
	more, err := w.refresh(ctx, job.Args.FirmID, client)
	if err != nil {
		return w.finish(ctx, job.Args.FirmID, c, fmt.Errorf("sync: refreshing contacts: %w", err))
	}
	if more {
		// The same job goes on later, so there is still only one per firm.
		return river.JobSnooze(contactsPause)
	}
	return nil
}

// refresh reads the contacts of one batch of matters. Each matter is saved on its own, so
// nothing is read twice when the job is stopped.
func (w *contactsWorker) refresh(ctx context.Context, firmID string, client clio.Client) (more bool, err error) {
	now := w.Clock.Now()
	type matter struct{ ID, ProviderID string }
	var matters []matter
	err = db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		// random: matters that keep failing must not fill every batch.
		rows, err := tx.Query(ctx, `
			select m.id::text, m.provider_matter_id from matters m
			where (m.contacts_synced_at is null or m.contacts_synced_at <= $1)
			  and exists (select from clio_tasks t
			              where t.matter_id = m.id and t.due_status not in ('completed', 'inactive'))
			order by m.contacts_synced_at nulls first, random() limit $2`, now.Add(-contactsEvery), contactsBatch)
		if err != nil {
			return err
		}
		matters, err = pgx.CollectRows(rows, pgx.RowToStructByPos[matter])
		return err
	})
	if err != nil {
		return false, err
	}
	var problems []error
	for _, m := range matters {
		contacts, err := client.RelatedContacts(ctx, m.ProviderID)
		if err != nil && !errors.Is(err, clio.ErrNotFound) { // not found: we may no longer see its contacts
			if mustStop(ctx, err) {
				return false, err
			}
			problems = append(problems, fmt.Errorf("matter %s: %w", m.ProviderID, err))
			continue
		}
		err = db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
			if err := store.SaveContacts(ctx, tx, m.ID, contacts); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "update matters set contacts_synced_at = $2 where id = $1", m.ID, now)
			return err
		})
		if err != nil {
			return false, err
		}
	}
	return len(matters) == contactsBatch, errors.Join(problems...)
}

type clientsWorker struct {
	river.WorkerDefaults[ClientsArgs]
	Deps
}

// Timeout: every client of a large firm is many pages, and the client waits when Clio's
// allowance for the minute is used up.
func (w *clientsWorker) Timeout(*river.Job[ClientsArgs]) time.Duration { return 15 * time.Minute }

func (w *clientsWorker) NextRetry(job *river.Job[ClientsArgs]) time.Time {
	return retryAt(job.Attempt, 5*time.Minute)
}

func (w *clientsWorker) Work(ctx context.Context, job *river.Job[ClientsArgs]) error {
	client, c, _, err := w.openClio(ctx, job.Args.FirmID)
	if err != nil || client == nil {
		return err
	}
	if err := w.follow(ctx, job.Args.FirmID, client); err != nil {
		return w.finish(ctx, job.Args.FirmID, c, fmt.Errorf("sync: reading Clio's address book: %w", err))
	}
	return nil
}

// follow reads Clio first and changes the lists afterwards, all or nothing: a reading that
// failed half-way must not look like clients who left.
func (w *clientsWorker) follow(ctx context.Context, firmID string, client clio.Client) error {
	var picked []string
	err := db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) (err error) {
		picked, err = store.PickedContacts(ctx, tx)
		return err
	})
	if err != nil {
		return err
	}
	var found []core.DirectoryContact
	if len(picked) > 0 {
		if found, err = client.Contacts(ctx, clio.ContactFilter{IDs: picked}); err != nil {
			return err
		}
	}
	// ponytail: every client at every reading, 200 a request. Clio's updated_since would read
	// only the changed ones, but says nothing of a contact that stopped being a client.
	clients, err := client.Contacts(ctx, clio.ContactFilter{ClientsOnly: true})
	if err != nil {
		return err
	}
	var gone, added int64
	err = db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) error {
		left, came, err := store.FollowPicked(ctx, tx, picked, found)
		if err != nil {
			return err
		}
		gone, added = left, came
		if left, came, err = store.FollowClients(ctx, tx, clients); err != nil {
			return err
		}
		gone, added = gone+left, added+came
		return nil
	})
	if err != nil {
		return err
	}
	w.Log.Info("sync: contact lists follow Clio", "firm_id", firmID, "clients", len(clients), "picked", len(picked),
		"addresses_added", added, "addresses_removed", gone)
	return nil
}
