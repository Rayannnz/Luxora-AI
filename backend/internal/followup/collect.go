package followup

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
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

// CollectArgs is the job that compares the follow-up tasks of a day with Clio.
type CollectArgs struct {
	FirmID string `json:"firm_id"`
	RunID  string `json:"run_id"`
}

func (CollectArgs) Kind() string { return "followup_collect" }

// InsertOpts: one check of a day at a time.
func (CollectArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: maxAttempts, UniqueOpts: oneAtATime()}
}

type collectWorker struct {
	river.WorkerDefaults[CollectArgs]
	Deps
}

// Timeout leaves room for reading the contacts of a few hundred matters at Clio's 50 requests
// a minute.
func (w *collectWorker) Timeout(*river.Job[CollectArgs]) time.Duration { return 30 * time.Minute }

// collection is what the job found.
type collection struct {
	report   core.DailyReport // this job's part
	tasks    []core.Task      // every task due
	today    core.Date
	midnight time.Time // when today began at the firm
	problems []problem
	groups   []rules.FollowUpGroup
	matters  map[string]core.Matter
	// mailboxOf is our id of the mailbox each matter is followed up from, by Clio's id of the
	// matter. "" when the firm has no default mailbox.
	mailboxOf map[string]string
	// callAfter is the firm's number of reminder days before a call (core.Firm.ReminderDays).
	callAfter int
}

// problem is a follow-up task that gets no group.
type problem struct {
	exception core.ReportException
	taskID    string // Clio's
	review    *store.ReviewItem
}

func (w *collectWorker) Work(ctx context.Context, job *river.Job[CollectArgs]) error {
	var firm core.Firm
	var r run
	err := w.inFirm(ctx, job.Args.FirmID, func(tx pgx.Tx) (err error) {
		if firm, err = db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		if r, err = lockRun(ctx, tx, job.Args.RunID); errors.Is(err, pgx.ErrNoRows) {
			return errGone
		}
		return err
	})
	if errors.Is(err, errGone) {
		w.Log.Info("the day is gone, nothing to compare", "firm_id", job.Args.FirmID, "run_id", job.Args.RunID)
		return nil
	}
	if err != nil {
		return err
	}

	found, err := w.collect(ctx, firm, r)
	if errors.Is(err, errDayOver) {
		return nil
	}
	if err == nil {
		err = w.save(ctx, firm.ID, r.id, found)
	}
	if err == nil {
		w.Log.Info("follow-up tasks compared", "firm_id", firm.ID, "run_id", r.id, "tasks", len(found.tasks), "groups", len(found.groups))
		return nil
	}
	if stopped(ctx) {
		return river.JobSnooze(0)
	}
	if wait, ok := waitFor(err); ok {
		return river.JobSnooze(wait)
	}
	if !permanent(err) && job.Attempt < job.MaxAttempts {
		return err
	}

	// Nothing more will come of this check: say so in the report. What earlier checks found
	// about each follow-up stays, and the next check tries again.
	part := newReport()
	part.Errors = append(part.Errors, reportError(err))
	part.Counts.TasksRetrieved = len(found.tasks)
	ctx, cancel := saving(ctx)
	defer cancel()
	saveErr := w.inFirm(ctx, firm.ID, func(tx pgx.Tx) error {
		r, err := lockRun(ctx, tx, r.id)
		if err != nil {
			return err
		}
		return w.saveCollected(ctx, tx, r, part)
	})
	if saveErr == nil && reported(err) {
		w.Log.Warn("follow-up tasks could not be compared", "firm_id", firm.ID, "run_id", r.id, "source", part.Errors[0].Source)
		return nil
	}
	return errors.Join(err, saveErr)
}

func (w *collectWorker) collect(ctx context.Context, firm core.Firm, r run) (collection, error) {
	c := collection{report: newReport(), matters: map[string]core.Matter{}, mailboxOf: map[string]string{}, callAfter: firm.ReminderDays}
	_, loc, today, err := w.openHours(firm)
	if err != nil {
		return c, err
	}
	if today != r.date {
		return c, errDayOver
	}
	c.today, c.midnight = today, today.At(0, 0, loc)
	client, err := w.Connectors.Clio(ctx, firm.ID)
	if err != nil {
		return c, failed("Clio", err)
	}
	if c.tasks, err = client.TasksDueBy(ctx, today); err != nil {
		return c, failed("Clio", err)
	}
	c.report.Counts.TasksRetrieved = len(c.tasks)

	// Checked even when no task is due: a missing rule must never look like a quiet day.
	if _, err := rules.IsFollowUpTask(firm, core.Task{}, today); err != nil {
		return c, failed("Clio", err)
	}
	var followUps []core.Task
	var matterIDs []string
	for _, t := range c.tasks {
		if keep, err := rules.IsFollowUpTask(firm, t, today); err != nil {
			return c, failed("Clio", err)
		} else if keep {
			followUps = append(followUps, t)
			if t.MatterProviderID != "" {
				matterIDs = append(matterIDs, t.MatterProviderID)
			}
		}
	}
	var list []core.Matter
	if len(matterIDs) > 0 {
		if list, err = client.Matters(ctx, matterIDs); err != nil {
			return c, failed("Clio", err)
		}
		for _, m := range list {
			c.matters[m.ProviderID] = m
		}
	}

	// A follow-up for which no conversation was found waits for staff to correct the person's
	// address in Clio, so the contacts of its matter are asked for again at every check and not
	// taken from what an earlier check of the day read. That is one request for each such matter.
	noConversation := map[string]bool{}
	var mailboxes []rules.Mailbox
	var custom map[string]store.TaskReminder
	err = w.inFirm(ctx, firm.ID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "select provider_matter_id from follow_up_groups where daily_run_id = $1 and provider_thread_id is null", r.id)
		if err != nil {
			return err
		}
		matters, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, id := range matters {
			noConversation[id] = true
		}
		if err != nil {
			return err
		}
		if mailboxes, err = firmMailboxes(ctx, tx); err != nil {
			return err
		}
		custom, err = store.TaskReminders(ctx, tx, taskIDs(followUps))
		return err
	})
	if err != nil {
		return c, err
	}

	var items []rules.FollowUp
	contacts := map[string][]core.Contact{}
	fresh := map[string]bool{} // read from Clio by this check
	for _, t := range followUps {
		matter := c.matters[t.MatterProviderID] // the zero Matter when Clio did not return it
		mailbox, why, routeErr := rules.FollowUpMailbox(firm, matter, mailboxes)
		if skip, detail := excluded(why); skip {
			c.report.Counts.FollowUpsSkipped++
			share(&c.report, mailbox).Counts.FollowUpsSkipped++
			c.problems = append(c.problems, problem{taskID: t.ProviderID, exception: core.ReportException{
				Kind: "excluded_matter", Matter: matterLabel(matter), Task: oneLine(t.Name), Detail: detail, MailboxID: mailbox}})
			continue
		} else if detail != "" {
			c.manual(t, matter, mailbox, "missing_clio_data", "The matter of a follow-up task could not be used", detail)
			continue
		}
		var unclear *rules.ReviewError
		if errors.As(routeErr, &unclear) {
			c.manual(t, matter, mailbox, "missing_clio_data", unclearMailbox, unclear.Reason)
			continue
		}
		// Left out until its day, as a task that is not due yet is.
		if r := custom[t.ProviderID]; r.Waits(today) {
			c.report.Counts.FollowUpsSkipped++
			share(&c.report, mailbox).Counts.FollowUpsSkipped++
			c.problems = append(c.problems, problem{taskID: t.ProviderID, exception: core.ReportException{
				Kind: customReminder, Matter: matterLabel(matter), Task: oneLine(t.Name), MailboxID: mailbox,
				Detail: "Waits for the custom reminder of " + shortDate(r.On) + ", set by " + oneLine(r.SetBy) + "."}})
			continue
		}
		// With no default mailbox (rules.ErrNoDefaultMailbox) the follow-up is kept without one,
		// and says so when it is looked at.
		c.mailboxOf[matter.ProviderID] = mailbox
		id := matter.ProviderID
		if _, read := contacts[id]; !read {
			since := r.queuedAt
			if noConversation[id] {
				since = time.Time{}
			}
			if contacts[id], fresh[id], err = w.contacts(ctx, client, firm.ID, matter, since); err != nil {
				return c, err
			}
		}
		person, err := rules.IdentifyPerson(firm, t.Name, matter, contacts[id])
		var review *rules.ReviewError
		if errors.As(err, &review) && !fresh[id] {
			// The contacts were read earlier today. Staff may have corrected them in Clio since,
			// because this very task was waiting for that.
			if contacts[id], fresh[id], err = w.contacts(ctx, client, firm.ID, matter, time.Time{}); err != nil {
				return c, err
			}
			person, err = rules.IdentifyPerson(firm, t.Name, matter, contacts[id])
		}
		if errors.As(err, &review) {
			c.manual(t, matter, mailbox, "person_unclear", "It is unclear who a follow-up task is about", review.Reason)
			continue
		}
		if err != nil {
			return c, err
		}
		items = append(items, rules.FollowUp{Task: t, Person: person})
	}
	// Matters that are left out are saved too: the review screen names them.
	err = w.inFirm(ctx, firm.ID, func(tx pgx.Tx) error {
		for _, m := range list {
			if _, err := store.SaveMatter(ctx, tx, m); err != nil {
				return err
			}
		}
		return nil
	})
	c.groups = rules.GroupFollowUps(items)
	return c, err
}

// contacts returns the related contacts of one matter. Those we read since the given moment
// are taken from the database: a check does not ask Clio again for what an earlier check of
// the day has read, and a restart does not begin again at the first matter. The zero time
// always asks Clio. fresh says that it did.
func (w *collectWorker) contacts(ctx context.Context, client clio.Client, firmID string, matter core.Matter, since time.Time) (contacts []core.Contact, fresh bool, err error) {
	if !since.IsZero() {
		err = w.inFirm(ctx, firmID, func(tx pgx.Tx) error {
			contacts, err = savedContacts(ctx, tx, matter.ProviderID, since)
			return err
		})
		if err != nil || len(contacts) > 0 {
			return contacts, false, err
		}
	}
	if contacts, err = client.RelatedContacts(ctx, matter.ProviderID); err != nil {
		return nil, true, failed("Clio", err)
	}
	return contacts, true, w.inFirm(ctx, firmID, func(tx pgx.Tx) error {
		id, err := store.SaveMatter(ctx, tx, matter)
		if err != nil {
			return err
		}
		return store.SaveContacts(ctx, tx, id, contacts)
	})
}

// customReminder is the report's kind of line for a task that waits for the day staff chose.
const customReminder = "custom_reminder"

func taskIDs(tasks []core.Task) []string {
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ProviderID
	}
	return ids
}

const unclearMailbox = "It is unclear which mailbox handles a follow-up task"

// firmMailboxes lists the firm's Gmail mailboxes, for deciding which one a matter belongs to. A
// mailbox that is not connected still claims its matters: the follow-up then says that the
// mailbox must be connected, where the default mailbox would start a second conversation.
func firmMailboxes(ctx context.Context, tx pgx.Tx) ([]rules.Mailbox, error) {
	rows, err := tx.Query(ctx, "select id::text, name, is_default, handles_fields from integrations where provider = 'gmail' order by name, id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[rules.Mailbox])
}

// savedContacts returns the contacts we hold for a matter, when read since the given moment.
func savedContacts(ctx context.Context, tx pgx.Tx, matterID string, since time.Time) ([]core.Contact, error) {
	rows, err := tx.Query(ctx, `
		select c.provider_contact_id, c.name, c.role, c.is_client, c.email, c.phone
		from matter_contacts c join matters m on m.id = c.matter_id
		where m.provider_matter_id = $1 and c.last_synced_at >= $2
		order by c.provider_contact_id, c.role`, matterID, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[core.Contact])
}

// excluded explains why a matter is not followed up. skip is true for the matters the firm
// leaves out on purpose. When it is false and there is a detail, a person must look.
func excluded(why rules.Exclusion) (skip bool, detail string) {
	switch why {
	case rules.NotExcluded:
		return false, ""
	case rules.ExcludedClosed:
		return true, "Skipped: the matter is closed."
	case rules.ExcludedDead:
		return true, "Skipped: the matter's DEAD field is Yes."
	case rules.ExcludedBankClosing:
		return true, "Skipped: no mailbox is set to handle bank-closing matters. An administrator can choose one on the Connections page."
	case rules.ExcludedNoMatter:
		return false, "The task has no matter, or Clio did not return its matter."
	}
	return false, "The matter's DEAD or BANK CLOSING field holds neither yes nor no."
}

// manual queues a task for a person. It counts as kept: the check did reach a result for it.
// mailboxID is our id of the mailbox the task's matter is followed up from, or "".
func (c *collection) manual(t core.Task, matter core.Matter, mailboxID, kind, title, reason string) {
	c.report.Counts.FollowUpsKept++
	share(&c.report, mailboxID).Counts.FollowUpsKept++
	label := matterLabel(matter)
	c.problems = append(c.problems, problem{
		taskID:    t.ProviderID,
		exception: core.ReportException{Kind: kind, Matter: label, Task: oneLine(t.Name), Detail: reason, MailboxID: mailboxID},
		review: &store.ReviewItem{
			Kind: "manual", Title: title, Reason: reason, DedupeKey: "followup:" + kind + ":task:" + t.ProviderID,
			IntegrationID: mailboxID, DueStatus: rules.Classify(t, c.today),
			Payload: core.ReviewPayload{MatterLabel: label, TaskName: oneLine(t.Name),
				Evidence: []core.ReviewEvidence{taskEvidence(t)}},
		},
	})
}

func taskEvidence(t core.Task) core.ReviewEvidence {
	text := "Follow-up task"
	if t.DueDate != nil {
		text += ", due " + shortDate(*t.DueDate)
	}
	if name := oneLine(t.AssigneeName); name != "" {
		text += ", assigned to " + name
	}
	return core.ReviewEvidence{Source: "Clio", Reference: t.ProviderID, Description: text + "."}
}

// fingerprint is what Clio says about a group, and after how many reminder days the firm calls.
// While it stays the same, a finished group has nothing new to be looked at for, until a message
// arrives. So a changed task in Clio, and a changed number in Settings, have every follow-up it
// concerns looked at again at the next check.
func fingerprint(g rules.FollowUpGroup, matter core.Matter, mailboxID string, callAfter int) (string, error) {
	tasks := slices.Clone(g.Tasks)
	slices.SortFunc(tasks, func(a, b core.Task) int { return cmp.Compare(a.ProviderID, b.ProviderID) })
	parts := []any{g.Person, tasks, matter, mailboxID}
	// The usual number is left out, so that the stamps written before the number could be chosen
	// still fit and an upgrade does not have every follow-up looked at again.
	if callAfter != rules.DefaultReminderDays {
		parts = append(parts, callAfter)
	}
	body, err := json.Marshal(parts)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), err
}

// save writes what was found, and queues each group that needs a look, all or nothing.
func (w *collectWorker) save(ctx context.Context, firmID, runID string, c collection) error {
	return w.inFirm(ctx, firmID, func(tx pgx.Tx) error {
		r, err := lockRun(ctx, tx, runID)
		if err != nil {
			return err
		}
		type saved struct{ task, matter string }
		ids := map[string]saved{}
		for _, t := range c.tasks {
			var s saved
			if s.task, err = store.SaveTask(ctx, tx, t, rules.Classify(t, c.today)); err != nil {
				return err
			}
			var matter *string
			if err := tx.QueryRow(ctx, "select matter_id::text from clio_tasks where id = $1", s.task).Scan(&matter); err != nil {
				return err
			}
			if matter != nil {
				s.matter = *matter
			}
			ids[t.ProviderID] = s
		}
		for _, p := range c.problems {
			if p.review != nil {
				p.review.TaskID, p.review.MatterID = ids[p.taskID].task, ids[p.taskID].matter
				if p.exception.ReviewID, err = raise(ctx, tx, *p.review, c.midnight); err != nil {
					return err
				}
			}
			c.report.Exceptions = append(c.report.Exceptions, p.exception)
			if p.exception.Kind == customReminder {
				// What asks for a person's work, such as an email nobody has looked at, still stands.
				if err := withdrawCall(ctx, tx, runID, p.taskID, w.Clock.Now()); err != nil {
					return err
				}
				continue
			}
			// This task does not reach a look of its own, so what earlier looks asked about
			// it no longer stands: for example "no conversation" for a matter now marked dead.
			keep := []string{}
			if p.review != nil && p.review.DedupeKey != "" {
				keep = append(keep, p.review.DedupeKey)
			}
			if err := withdraw(ctx, tx, []string{ids[p.taskID].task}, keep, false, w.Clock.Now()); err != nil {
				return err
			}
		}

		seen := []string{}
		for _, g := range c.groups {
			id, err := queueGroup(ctx, tx, firmID, runID, g, c.matters[g.MatterID], c.mailboxOf[g.MatterID], c.callAfter)
			if err != nil {
				return err
			}
			seen = append(seen, id)
		}
		// The other groups of the day: their tasks are no longer due. One that reached a result
		// keeps it. One that did not is looked at once more, to say what became of it.
		rows, err := tx.Query(ctx, `
			select id::text, status from follow_up_groups
			where daily_run_id = $1 and status <> 'done' and id::text <> all($2)`, runID, seen)
		if err != nil {
			return err
		}
		type open struct{ ID, Status string }
		rest, err := pgx.CollectRows(rows, pgx.RowToStructByPos[open])
		if err != nil {
			return err
		}
		for _, g := range rest {
			if err := look(ctx, tx, firmID, g.ID, g.Status); err != nil {
				return err
			}
		}
		return w.saveCollected(ctx, tx, r, c.report)
	})
}

// queueGroup adds the group to the day, or finds it there, and queues it when there is a reason
// to look: it is new, Clio says something else about it than last time, its mailbox changed, or
// its last look failed. It returns our id of the group. mailboxID is our id of the mailbox the
// matter is followed up from, or "".
func queueGroup(ctx context.Context, tx pgx.Tx, firmID, runID string, g rules.FollowUpGroup, matter core.Matter, mailboxID string, callAfter int) (string, error) {
	taskIDs := taskIDs(g.Tasks)
	person, err := json.Marshal(g.Person)
	if err != nil {
		return "", err
	}
	stamp, err := fingerprint(g, matter, mailboxID, callAfter)
	if err != nil {
		return "", err
	}
	var id, status string
	var last *string
	err = tx.QueryRow(ctx, `
		select id::text, status, fingerprint from follow_up_groups
		where daily_run_id = $1 and provider_matter_id = $2 and person_key = $3`, runID, g.MatterID, g.Person.Key()).
		Scan(&id, &status, &last)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		err = tx.QueryRow(ctx, `
			insert into follow_up_groups (firm_id, daily_run_id, position, provider_matter_id, person_key, person, provider_task_ids, fingerprint, integration_id)
			values (current_firm(), $1, (select coalesce(max(position), -1) + 1 from follow_up_groups where daily_run_id = $1),
				$2, $3, $4, $5, $6, nullif($7, '')::uuid)
			returning id::text`, runID, g.MatterID, g.Person.Key(), person, taskIDs, stamp, mailboxID).Scan(&id)
		if err != nil {
			return "", err
		}
		return id, again(ctx, tx, firmID, id, true)
	case err != nil:
		return "", err
	case last == nil || *last != stamp:
		// A follow-up that has its reminder draft today keeps its mailbox until tomorrow: a
		// second draft from another mailbox would be a second reminder. Without one it moves,
		// and forgets the conversation it had in the old mailbox.
		if _, err := tx.Exec(ctx, `
			update follow_up_groups set person = $2, provider_task_ids = $3, fingerprint = $4,
				integration_id = case when draft_id is null then nullif($5, '')::uuid else integration_id end,
				provider_thread_id = case when draft_id is null and integration_id is distinct from nullif($5, '')::uuid then null else provider_thread_id end,
				thread_tied = thread_tied and not (draft_id is null and integration_id is distinct from nullif($5, '')::uuid)
			where id = $1`, id, person, taskIDs, stamp, mailboxID); err != nil {
			return "", err
		}
		return id, again(ctx, tx, firmID, id, true)
	}
	return id, look(ctx, tx, firmID, id, status)
}

// look queues a group that is not done. A failed one starts over. One that is still waiting
// only gets its job back if that was lost, because the job was cancelled or its worker died.
// A worker that was killed outright leaves its job marked as running until the queue rescues
// it, which takes about an hour; until then the insert finds that job and adds none.
func look(ctx context.Context, tx pgx.Tx, firmID, groupID, status string) error {
	switch status {
	case "failed":
		return again(ctx, tx, firmID, groupID, true)
	case "waiting":
		_, err := queue.Insert(ctx, tx, GroupArgs{FirmID: firmID, GroupID: groupID}, nil)
		return err
	}
	return nil
}

// saveCollected writes this check's part of the report, notes when the check ended, and brings
// the day's report up to date. r must come from lockRun in the same transaction.
func (d Deps) saveCollected(ctx context.Context, tx pgx.Tx, r run, part core.DailyReport) error {
	part.Date = r.date // a zero date cannot be read back
	body, err := json.Marshal(part)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "update daily_runs set collected = $2, checked_at = $3 where id = $1", r.id, body, d.Clock.Now()); err != nil {
		return err
	}
	r.collected = body
	return d.refresh(ctx, tx, r)
}
