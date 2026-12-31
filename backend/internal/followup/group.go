package followup

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/audit"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/ledger"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// GroupArgs is the job that handles one group: one person on one matter.
type GroupArgs struct {
	FirmID  string `json:"firm_id"`
	GroupID string `json:"group_id"`
}

func (GroupArgs) Kind() string { return "followup_group" }

// InsertOpts: one job per group at a time, among the AI jobs. A second request for the same
// group finds the first, and the group's raised wanted number makes that one look again.
func (GroupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: queue.AI, MaxAttempts: maxAttempts, UniqueOpts: oneAtATime()}
}

type groupWorker struct {
	river.WorkerDefaults[GroupArgs]
	Deps
}

// Timeout covers two AI calls that each run into the longest timeout a firm can set (ten
// minutes), and the waiting that Clio's rate limit can ask for.
func (w *groupWorker) Timeout(*river.Job[GroupArgs]) time.Duration { return 40 * time.Minute }

// group is everything the job knows. Clio and Gmail are read again on every attempt.
type group struct {
	Deps
	firm    core.Firm
	hours   rules.BusinessHours
	loc     *time.Location
	today   core.Date
	id      string
	runID   string
	runDate core.Date
	status  string
	wanted  int
	// severalFit is true when more than one conversation fitted this follow-up and the one in
	// which the firm wrote last was taken (findThread).
	severalFit bool
	// last is what an earlier look of the day wrote, when hasLast is true.
	last     core.DailyReport
	hasLast  bool
	lookedAt *time.Time // when that look ended

	// What this look found, for the group's row: the conversation, and the reminder draft it made.
	threadID, draftID, draftHash string
	// lastMessage is the newest message of the conversation that is not a draft. An item about
	// the conversation carries it, so that a newer message gets an item of its own.
	lastMessage string

	matterID string // Clio's
	person   rules.Person
	taskIDs  []string // Clio's

	addresses []string // the firm's own
	// mailboxID is our id of the mailbox this follow-up belongs to: the one that handles its
	// matter, or the firm's default mailbox. "" when the firm has none. mailboxName is the
	// firm's own name for it.
	mailboxID, mailboxName string
	mailboxes              []rules.Mailbox // every Gmail mailbox of the firm
	// sending is what the administrator lets the system send from this follow-up's mailbox.
	sending      store.Sending
	instructions ai.Instructions
	contacts     []core.Contact
	others       []rules.MatchCandidate // every other matter we know
	// knownElsewhere is true when the person is also on another matter we know.
	knownElsewhere bool

	matter core.Matter
	tasks  []core.Task
	// custom are the custom reminders among tasks whose day is today, in the order of tasks.
	custom []store.TaskReminder
	// hasDraft is true when an earlier look of today wrote this follow-up's reminder draft.
	hasDraft bool
	// held is true when this look left a draft unsent that a later look is to send.
	held bool
}

// result is what the job writes down: its part of the report and what goes with it.
type result struct {
	report core.DailyReport
	// review is the item for a person, if any. Its id goes to the call tasks and exceptions of
	// the report. Our ids of the matter and the task are filled in when it is saved.
	review *store.ReviewItem
	events []event
	// withdrawn are the dedupe keys of proposals that no longer stand: the person has replied,
	// or (remindsOn) the firm has raised its number of reminder days and reminders go on.
	withdrawn []string
	remindsOn bool
	// tookBack is true when this look removed the unsent reminder draft from Gmail.
	tookBack bool
	// reminded is true when today's reminder is written: it uses up a custom reminder of today.
	reminded bool
	// allWait is true when every task waits for a later custom day, so this look says nothing.
	allWait bool
}

// event is one line of the reminder history (PRD FR-12).
type event struct {
	kind      string
	date      core.Date
	threadID  string
	messageID string
}

func (w *groupWorker) Work(ctx context.Context, job *river.Job[GroupArgs]) error {
	g, err := w.load(ctx, job.Args)
	if errors.Is(err, errGone) {
		w.Log.Info("follow-up is gone, nothing to look at", "firm_id", job.Args.FirmID, "group_id", job.Args.GroupID)
		return nil
	}
	if err != nil {
		return err
	}
	if g.status == "done" {
		return nil
	}
	if g.lookedAt != nil {
		if wait := g.lookedAt.Add(gap).Sub(w.Clock.Now()); wait > 0 {
			return river.JobSnooze(wait)
		}
	}
	res, err := g.process(ctx)
	switch {
	case err == nil:
		g.carry(&res)
		err = g.save(ctx, res, "done")
	case errors.Is(err, errKeep), errors.Is(err, errDayOver) && g.settled():
		err = g.keep(ctx)
	case errors.Is(err, errDayOver):
		err = g.save(ctx, g.failure(settingError("The day ended before this follow-up could be checked.")), "failed")
	}
	if err == nil {
		w.Log.Info("follow-up looked at", "firm_id", g.firm.ID, "group_id", g.id, "reminders", len(res.report.Reminders),
			"call_tasks", len(res.report.CallTasks), "responses", len(res.report.Responses),
			"staff_engaged", len(res.report.StaffEngaged), "exceptions", len(res.report.Exceptions))
		return nil
	}
	if errors.Is(err, errAgain) {
		return river.JobSnooze(0) // something arrived or changed meanwhile
	}
	if stopped(ctx) {
		return river.JobSnooze(0)
	}
	if wait, ok := waitFor(err); ok {
		var limit *gmail.RateLimitError
		if errors.As(err, &limit) {
			w.Log.Info("follow-up waits for Gmail", "firm_id", g.firm.ID, "group_id", g.id, "limit", limit.Limit, "wait", wait.String())
		}
		return river.JobSnooze(wait)
	}
	// An AI that cannot be reached is not asked again within minutes. Every attempt reads the
	// person's conversations from Gmail before it comes to the AI, and with the AI's address
	// wrong for a day that was 180 attempts an hour for nine follow-ups: Gmail then refused the
	// review screen's own reads (29 December 2026). The next check looks again.
	if !permanent(err) && !errors.Is(err, ai.ErrUnavailable) && job.Attempt < job.MaxAttempts {
		return err
	}

	// The report must not wait: it says now that this follow-up was not processed. The next
	// check of the day looks at it again.
	ctx, cancel := saving(ctx)
	defer cancel()
	failure := g.failure(err)
	g.carry(&failure)
	saveErr := g.save(ctx, failure, "failed")
	switch {
	case errors.Is(saveErr, errAgain):
		return river.JobSnooze(0)
	case saveErr != nil:
		return errors.Join(err, saveErr)
	case reported(err):
		w.Log.Warn("follow-up not processed", "firm_id", g.firm.ID, "group_id", g.id, "source", reportError(err).Source)
		return nil
	}
	return err
}

// carry keeps what an earlier look of the day reported and this look did not find again. The
// report is about the day: an answer that came this morning, a reminder that was drafted, or a
// call task that is still proposed stays in it when a later look finds only that staff have
// written since, or finds a new problem. A reminder draft that this look removed is not kept.
func (g *group) carry(res *result) {
	if !g.hasLast {
		return
	}
	r, kept := &res.report, false
	if len(r.Responses) == 0 && len(g.last.Responses) > 0 {
		r.Responses, kept = g.last.Responses, true
	}
	if len(r.Reminders) == 0 && len(g.last.Reminders) > 0 && !res.tookBack {
		r.Reminders, kept = g.last.Reminders, true
	}
	// A look that found an answer withdraws the proposal (res.withdrawn). So does one that
	// reminds on because the firm raised its number of reminder days, but a call task that was
	// created in Clio today, or was found open, stays a fact of the day.
	if len(r.CallTasks) == 0 && len(g.last.CallTasks) > 0 {
		for _, c := range g.last.CallTasks {
			if len(res.withdrawn) == 0 || res.remindsOn && c.State != "proposed" {
				r.CallTasks, kept = append(r.CallTasks, c), true
			}
		}
	}
	if kept {
		// "Held back: staff engaged" is the line of a follow-up nothing else happened to today.
		r.StaffEngaged = []core.ReportEngagement{}
	}
}

// settled reports whether an earlier look of the day reached a result for this group.
func (g *group) settled() bool { return g.hasLast && g.last.Counts.FollowUpsNotProcessed == 0 }

// keep ends the look without a new result: what an earlier look of the day wrote stands.
func (g *group) keep(ctx context.Context) error {
	return g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		r, err := lockRun(ctx, tx, g.runID)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "update follow_up_groups set status = 'done', looked_at = $3 where id = $1 and wanted = $2", g.id, g.wanted, g.Clock.Now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errAgain
		}
		return g.refresh(ctx, tx, r)
	})
}

func (w *groupWorker) load(ctx context.Context, args GroupArgs) (*group, error) {
	g := &group{Deps: w.Deps, id: args.GroupID}
	return g, w.inFirm(ctx, args.FirmID, func(tx pgx.Tx) (err error) {
		if g.firm, err = db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		var person, last []byte
		if err := tx.QueryRow(ctx, `
			select g.daily_run_id::text, r.run_date, g.status, g.wanted, g.provider_matter_id, g.person, g.provider_task_ids,
			       g.outcome, g.looked_at, coalesce(g.integration_id::text, ''), coalesce(i.name, ''), g.draft_id is not null
			from follow_up_groups g join daily_runs r on r.id = g.daily_run_id
			left join integrations i on i.id = g.integration_id
			where g.id = $1`, g.id).
			Scan(&g.runID, &g.runDate, &g.status, &g.wanted, &g.matterID, &person, &g.taskIDs, &last, &g.lookedAt,
				&g.mailboxID, &g.mailboxName, &g.hasDraft); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errGone
			}
			return err
		}
		if last != nil {
			if err := json.Unmarshal(last, &g.last); err != nil {
				return err
			}
			g.hasLast = true
		}
		if err := json.Unmarshal(person, &g.person); err != nil {
			return err
		}
		if g.addresses, err = store.FirmAddresses(ctx, tx); err != nil {
			return err
		}
		if g.mailboxes, err = firmMailboxes(ctx, tx); err != nil {
			return err
		}
		if g.sending, err = store.MailboxSending(ctx, tx, g.mailboxID); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, "select version, body from instruction_versions where active").
			Scan(&g.instructions.Version, &g.instructions.Text)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if g.contacts, err = savedContacts(ctx, tx, g.matterID, time.Time{}); err != nil {
			return err
		}
		if g.others, err = otherMatters(ctx, tx, g.matterID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			select exists (
				select from matter_contacts c join matters m on m.id = c.matter_id
				where m.provider_matter_id <> $1
				  and (c.provider_contact_id = nullif($2, '') or lower(trim(c.email)) = any($3))
			) or exists (
				select from matter_custom_fields f join matters m on m.id = f.matter_id, unnest($3::text[]) e
				where m.provider_matter_id <> $1 and position(e in lower(f.field_value)) > 0
			)`, g.matterID, g.person.ContactID, slices.Concat([]string{}, g.person.Emails)).Scan(&g.knownElsewhere)
	})
}

// otherMatters lists the matters we hold, with their clients.
func otherMatters(ctx context.Context, tx pgx.Tx, except string) ([]rules.MatchCandidate, error) {
	rows, err := tx.Query(ctx, `
		select m.provider_matter_id, m.display_reference,
		       coalesce(array_agg(c.name) filter (where c.is_client), '{}')
		from matters m left join matter_contacts c on c.matter_id = m.id
		where m.provider_matter_id <> $1 group by m.id`, except)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (rules.MatchCandidate, error) {
		var c rules.MatchCandidate
		var clients []string
		err := row.Scan(&c.Matter.ProviderID, &c.Matter.DisplayNumber, &clients)
		for _, name := range clients {
			c.Contacts = append(c.Contacts, core.Contact{Name: name, IsClient: true})
		}
		return c, err
	})
}

// process runs section 6A, steps 4 to 9. An error means the group could not be handled now;
// everything that has an outcome, a person's work included, is a result.
func (g *group) process(ctx context.Context) (result, error) {
	var err error
	if g.hours, g.loc, g.today, err = g.openHours(g.firm); err != nil {
		return result{}, err
	}
	if g.today != g.runDate {
		return result{}, errDayOver
	}
	// With no AI slot free, reading Clio and Gmail first would only use up their limits.
	if err := g.slotFree(ctx); err != nil {
		return result{}, err
	}
	clioClient, err := g.Connectors.Clio(ctx, g.firm.ID)
	if err != nil {
		return result{}, failed("Clio", err)
	}
	if g.mailboxID == "" {
		return result{}, failed("Gmail", settingError("No mailbox handles this matter and the firm has no default mailbox, so no reminder was drafted. Choose it on the Connections page."))
	}
	mailbox, err := g.Connectors.Gmail(ctx, g.firm.ID, g.mailboxID)
	if err != nil {
		return result{}, failed("Gmail", err)
	}

	if early, err := g.reread(ctx, clioClient); err != nil {
		return result{}, err
	} else if early != nil {
		if len(g.tasks) == 0 && g.settled() {
			// Staff moved the tasks on after an earlier look of today. What that look did, a
			// reminder for example, stays the day's line for this follow-up.
			return result{}, errKeep
		}
		return *early, nil
	}

	var review *rules.ReviewError
	thread, tied, err := g.findThread(ctx, mailbox)
	if errors.As(err, &review) {
		return g.manual("no_thread", "No usable email conversation for a follow-up task", review.Reason, ""), nil
	} else if err != nil {
		return result{}, err
	}
	if thread, err = g.claim(ctx, mailbox, thread.ID, tied); err != nil {
		return result{}, err
	}
	g.threadID = thread.ID
	if ids := messageIDs(thread.Messages); len(ids) > 0 {
		g.lastMessage = ids[len(ids)-1]
	}
	own, err := g.settle(ctx, mailbox, thread)
	if err != nil {
		return result{}, err
	}
	asked, err := g.withoutOwnAnswers(ctx, thread)
	if err != nil {
		return result{}, err
	}
	found, err := rules.FindResponse(asked, g.person, g.addresses)
	if errors.As(err, &review) {
		return g.manual("no_thread", "No usable email conversation for a follow-up task", review.Reason, thread.ID), nil
	} else if err != nil {
		return result{}, err
	}

	notes, err := clioClient.MatterNotes(ctx, g.matterID, g.today)
	if err != nil {
		return result{}, failed("Clio", err)
	}
	engagement := rules.CheckEngagement(g.firm, rules.EngagementInput{
		Today: g.today, Location: g.loc, FirmAddresses: g.addresses,
		Thread: &asked, Notes: notes, NotesRead: true, Tasks: g.tasks, Matter: &g.matter,
	})

	// Later messages are counted as "not a response" here. If the AI says one is a response,
	// there is no reminder and the count does not matter.
	//
	// ponytail: a reply that came and was followed by another message from the firm before any
	// run saw it is never judged, so it restarts the count even when it was an automatic answer.
	// That delays the call task and never adds a wrong one. Judge older replies too if it shows.
	later := slices.Concat(found.FromPerson, found.FromOthers)
	offTopic, answered, drafted, err := g.threadHistory(ctx, thread, found.LastSent.ID)
	if err != nil {
		return result{}, err
	}
	// A message is judged once. One that was found to answer the firm still does at every
	// later look, whatever the AI would say now, and one that was found to be beside the
	// point is not sent to the AI again. So a person who writes many times has each message
	// judged, not the whole conversation each time.
	laterIDs := messageIDs(later)
	unjudged := slices.ContainsFunc(laterIDs, func(id string) bool {
		return !slices.Contains(offTopic, id) && !slices.Contains(answered, id)
	})
	hasAnswer := slices.ContainsFunc(laterIDs, func(id string) bool { return slices.Contains(answered, id) })
	history, err := rules.CountReminderDays(asked, g.person, g.addresses, g.loc, append(offTopic, messageIDs(later)...))
	if errors.As(err, &review) {
		return g.manual("no_thread", "The reminders of a follow-up task could not be counted", review.Reason, thread.ID), nil
	} else if err != nil {
		return result{}, err
	}

	// The backend decides whether a reminder is due. The AI is asked only when there is a reply to
	// judge or a text to write.
	reminderDue := rules.Decide(found, rules.ResponseNone, engagement, len(history.Days), g.firm.ReminderDays, len(g.custom) > 0).Action == rules.ActionRemind &&
		drafted.IsZero() && g.reaches(found.LastSent) && !hasAnswer
	judged := rules.ResponseNone
	var answer *ai.FollowUpResult
	if hasAnswer && !unjudged && len(found.Unverified) == 0 && len(g.last.Responses) > 0 {
		// The answer an earlier look of today reported still stands, and nothing new has come.
		res := result{report: newReport(), events: g.history(thread.ID, history)}
		res.report.Counts.FollowUpsKept = len(g.tasks)
		res.report.Counts.FollowUpsSkipped = len(g.taskIDs) - len(g.tasks)
		res.report.Responses = slices.Clone(g.last.Responses)
		return res, g.takeBack(ctx, mailbox, &res, thread, found.LastSent, history)
	}
	if reminderDue {
		if strings.TrimSpace(g.firm.SignOffLine) == "" {
			return result{}, failed("AI", settingError("The firm has no sign-off line, so no reminder was drafted. Set it in Settings."))
		}
		// Asked before the AI is. Without the label no draft is made, and the monitor would
		// have the same text written again at every check until the label exists.
		if _, found, err := mailbox.FindLabel(ctx, core.LabelTaskDraft); err != nil {
			return result{}, failed("Gmail", err)
		} else if !found {
			return result{}, failed("Gmail", drafts.ErrNoLabel)
		}
	}
	if reminderDue || unjudged || hasAnswer {
		a, err := g.askAI(ctx, asked, found.LastSent, laterIDs, history, reminderDue)
		if errors.Is(err, ai.ErrNeedsPerson) {
			// Which rule the answer broke tells an administrator what to change: the instructions,
			// or the model.
			res := g.manual("integration_error", "The AI could not judge a follow-up conversation",
				"The AI gave no usable answer about this conversation ("+ai.WhyNeedsPerson(err)+"), so no reminder was drafted. Check the conversation.", thread.ID)
			res.report.Errors = append(res.report.Errors, core.ReportError{Source: "AI",
				Message: "The AI gave no usable answer for one or more follow-ups. The exceptions show which ones."})
			return res, nil
		}
		if err != nil {
			return result{}, err
		}
		answer = &a
		switch {
		case a.Status == ai.Replied || hasAnswer:
			judged = rules.ResponseReceived
		case a.RequiresHumanReview:
			judged = rules.ResponseUnknown
		}
	}

	res := result{report: newReport(), events: g.history(thread.ID, history)}
	res.report.Counts.FollowUpsKept = len(g.tasks)
	res.report.Counts.FollowUpsSkipped = len(g.taskIDs) - len(g.tasks)
	decision := rules.Decide(found, judged, engagement, len(history.Days), g.firm.ReminderDays, len(g.custom) > 0)
	switch decision.Action {
	case rules.ActionResponded:
		g.responded(&res, thread, later, *answer)
		if err := g.takeBack(ctx, mailbox, &res, thread, found.LastSent, history); err != nil {
			return result{}, err
		}
	case rules.ActionUnverifiedReply:
		last := found.Unverified[len(found.Unverified)-1]
		res.report.Responses = append(res.report.Responses, core.ReportResponse{Matter: g.label(),
			Person: personLabel(g.person), Summary: decision.Reason, NeedsStaffAction: true})
		res.review = g.item("An email in a follow-up conversation needs a check", decision.Reason, "unverified:"+last.ID, thread.ID)
	case rules.ActionStaffEngaged:
		// The contact of today can be the reminder itself, which the system or a person sent.
		res.reminded = own != nil || g.hasDraft
		if own != nil && !(g.hasLast && len(g.last.Reminders) > 0) {
			// The contact of today is the reminder that this system sent itself. The look that
			// sent it could not write its result down, so this one does.
			entry, err := g.reminderEntry(max(len(history.Days), 1), history)
			if err != nil {
				return result{}, err
			}
			entry.Sent = true
			res.report.Reminders = append(res.report.Reminders, entry)
			if drafted != g.today {
				res.events = append(res.events, event{"reminder_drafted", g.today, thread.ID, own.ID})
			}
			break
		}
		// When a reminder was drafted earlier today, carry keeps that line in place of this one.
		res.report.StaffEngaged = append(res.report.StaffEngaged, core.ReportEngagement{
			Matter: g.label(), Person: personLabel(g.person), Evidence: decision.Reason})
		res.events = append(res.events, event{"staff_engagement", g.today, thread.ID, ""})
	case rules.ActionRemind, rules.ActionCallTask:
		if !g.reaches(found.LastSent) {
			return g.manual("no_thread", "A follow-up conversation needs a check",
				"The firm's last message in the conversation did not go to this person, so nothing was drafted or proposed.", thread.ID), nil
		}
		if decision.Action == rules.ActionCallTask {
			return g.callTask(ctx, clioClient, res, thread.ID, history, answer)
		}
		// A call task that was proposed in this round still waits in Review when the firm has
		// raised its number of reminder days since, or when staff set a custom reminder for
		// today. Reminders go on, so the proposal goes: a
		// person who approved it now would have staff call somebody who is still being reminded.
		if key, err := rules.CallTaskKey(g.firm.ID, g.matterID, g.person, history.RoundStarted); err == nil {
			res.withdrawn, res.remindsOn = append(res.withdrawn, callDedupe(key)), true
		}
		return g.remind(ctx, mailbox, clioClient, res, thread, found.LastSent, decision, history, drafted, answer, tied)
	default:
		kind, reason := "missing_clio_data", decision.Reason
		if judged == rules.ResponseUnknown {
			kind, reason = "integration_error", "The AI asked for a person to look at this conversation, so nothing was drafted or proposed."
		}
		manual := g.manual(kind, "A follow-up conversation needs a check", reason, thread.ID)
		g.fromAI(manual.review, answer)
		manual.events = res.events
		return manual, nil
	}
	g.fromAI(res.review, answer)
	return res, nil
}

// reread reads the matter and the tasks again: the job may run long after they were listed, and
// staff move a task on when they have dealt with it. It returns a result when nothing is left.
func (g *group) reread(ctx context.Context, client clio.Client) (*result, error) {
	matters, err := client.Matters(ctx, []string{g.matterID})
	if err != nil {
		return nil, failed("Clio", err)
	}
	if len(matters) == 1 {
		g.matter = matters[0]
	}
	var gone int
	g.tasks = nil
	for _, id := range g.taskIDs {
		t, err := client.Task(ctx, id)
		if errors.Is(err, clio.ErrNotFound) {
			gone++
			continue
		}
		if err != nil {
			return nil, failed("Clio", err)
		}
		keep, err := rules.IsFollowUpTask(g.firm, t, g.today)
		if err != nil {
			return nil, failed("Clio", err)
		}
		// Staff may have renamed the task since it was listed: "with seller attorney" is now
		// "with client". Then it belongs to another follow-up, and this person is not chased.
		if keep && t.MatterProviderID == g.matterID {
			person, err := rules.IdentifyPerson(g.firm, t.Name, g.matter, g.contacts)
			var unclear *rules.ReviewError
			if err != nil && !errors.As(err, &unclear) {
				return nil, err
			}
			keep = err == nil && person.Key() == g.person.Key()
		}
		if keep && t.MatterProviderID == g.matterID {
			g.tasks = append(g.tasks, t)
		} else {
			gone++
		}
	}
	res := result{report: newReport()}
	custom, err := g.reminders(ctx)
	if err != nil {
		return nil, err
	}
	listed := len(g.tasks)
	g.tasks = slices.DeleteFunc(g.tasks, func(t core.Task) bool { return custom[t.ProviderID].Waits(g.today) })
	g.custom = nil
	for _, t := range g.tasks {
		if r, ok := custom[t.ProviderID]; ok && r.DueToday(g.today) {
			g.custom = append(g.custom, r)
		}
	}
	if len(g.tasks) == 0 && listed > 0 {
		// Staff set a custom reminder since the tasks were listed. The next check says so in the
		// report and leaves them out.
		res.allWait = true
		return &res, nil
	}
	if len(g.tasks) == 0 {
		res.report.Counts.FollowUpsSkipped = gone
		res.report.StaffEngaged = append(res.report.StaffEngaged, core.ReportEngagement{Matter: g.label(),
			Person: personLabel(g.person), Evidence: "The task was completed, moved or changed in Clio since it was listed."})
		return &res, nil
	}
	// The same question the collector asked, with what Clio says now. This look stays in the
	// mailbox the collector gave it: the next check moves a follow-up whose matter changed hands.
	_, why, routeErr := rules.FollowUpMailbox(g.firm, g.matter, g.mailboxes)
	if skip, detail := excluded(why); skip {
		res.report.Counts.FollowUpsSkipped = len(g.taskIDs)
		res.report.Exceptions = append(res.report.Exceptions, core.ReportException{Kind: "excluded_matter",
			Matter: g.label(), Task: taskNames(g.tasks), Detail: detail})
		return &res, nil
	} else if detail != "" {
		res = g.manual("missing_clio_data", "The matter of a follow-up task could not be used", detail, "")
		return &res, nil
	}
	var unclear *rules.ReviewError
	if errors.As(routeErr, &unclear) {
		res = g.manual("missing_clio_data", unclearMailbox, unclear.Reason, "")
		return &res, nil
	}
	return nil, nil
}

// reminders reads the custom reminders of the follow-up's tasks, as they are now.
func (g *group) reminders(ctx context.Context) (custom map[string]store.TaskReminder, err error) {
	err = g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		custom, err = store.TaskReminders(ctx, tx, taskIDs(g.tasks))
		return err
	})
	return custom, err
}

// threadHistory reads what earlier runs know about the conversation: the replies judged
// off-topic, and the date of the reminder draft that already answers the firm's last message.
// That draft counts when it was made today, or while the conversation still holds a draft: staff
// have it in front of them, and a second copy could be sent as well.
func (g *group) threadHistory(ctx context.Context, thread core.Thread, lastSent string) (offTopic, answered []string, drafted core.Date, err error) {
	err = g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "select provider_message_id from off_topic_replies where provider_thread_id = $1 and integration_id = $2", thread.ID, g.mailboxID)
		if err != nil {
			return err
		}
		if offTopic, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		// Answers to this follow-up's own tasks: another follow-up may share the conversation.
		rows, err = tx.Query(ctx, `
			select distinct e.provider_message_id
			from reminder_events e join clio_tasks t on t.id = e.clio_task_id
			where e.event_type = 'response_received' and e.provider_thread_id = $1 and e.provider_message_id is not null
			  and t.provider_task_id = any($2) and e.integration_id = $3`, thread.ID, g.taskIDs, g.mailboxID)
		if err != nil {
			return err
		}
		if answered, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			select max(event_date) from reminder_events
			where event_type = 'reminder_drafted' and provider_thread_id = $1 and (provider_message_id = $2 or event_date = $3)
			  and integration_id = $4`,
			thread.ID, lastSent, g.today, g.mailboxID).Scan(&drafted)
	})
	if !slices.ContainsFunc(thread.Messages, func(m core.Message) bool { return m.IsDraft }) && drafted != g.today {
		drafted = core.Date{}
	}
	if err == nil && drafted.IsZero() {
		drafted, err = g.unfinishedDraft(ctx, thread, lastSent)
	}
	return offTopic, answered, drafted, err
}

// unfinishedDraft is the day on which an earlier look wrote the reminder draft that still waits
// in the conversation, when that look could not finish and so left no event: its job failed
// after the draft was made, or the firm closed before the sending. The draft is known by the
// mark that was saved with it at once. Without this, the next day would write a second draft
// beside the first, and with two drafts waiting neither is sent.
func (g *group) unfinishedDraft(ctx context.Context, thread core.Thread, lastSent string) (written core.Date, err error) {
	var mark *string
	err = g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			select g.draft_hash, r.run_date from follow_up_groups g join daily_runs r on r.id = g.daily_run_id
			where g.provider_thread_id = $1 and g.integration_id = $2 and g.draft_id is not null order by g.created_at desc limit 1`, thread.ID, g.mailboxID).Scan(&mark, &written)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	at := slices.IndexFunc(thread.Messages, func(m core.Message) bool { return m.ID == lastSent })
	if err != nil || mark == nil || at < 0 {
		return core.Date{}, err
	}
	for _, m := range thread.Messages {
		if m.IsDraft && len(m.References) > 0 && m.References[len(m.References)-1] == thread.Messages[at].MessageIDHeader &&
			draftMark(m.Body, m.To, m.Cc, len(m.Attachments)) == *mark {
			return written, nil
		}
	}
	return core.Date{}, nil
}

// claim writes down which conversation the group is about, and then reads it again. From that
// moment a message that arrives in it brings the group back (OnNewMessage), so no reply can fall
// between the reading and the result: the result of a look that was overtaken is not saved.
func (g *group) claim(ctx context.Context, mailbox gmail.Client, threadID string, tied bool) (core.Thread, error) {
	err := g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "update follow_up_groups set provider_thread_id = $2, thread_tied = $3 where id = $1", g.id, threadID, tied)
		if err != nil || !tied {
			return err
		}
		// The firm's own messages in it name the matter: the conversation is the matter's (FR-17).
		return store.LinkThread(ctx, tx, store.ThreadLink{IntegrationID: g.mailboxID, ThreadID: threadID,
			MatterProviderID: g.matter.ProviderID, Method: rules.MatchFollowUp, Confidence: 1})
	})
	if err != nil {
		return core.Thread{}, err
	}
	thread, err := mailbox.Thread(ctx, threadID)
	return thread, failed("Gmail", err)
}

const slotWait = notYet(15 * time.Second)

// slotFree asks for the AI's slot and gives it straight back. The number of slots is the
// connector's: whoever runs the installation may allow a firm fewer than it asks for.
func (g *group) slotFree(ctx context.Context) error {
	_, settings, err := g.Connectors.AI(ctx, g.firm.ID)
	if err != nil {
		return nil // askAI reports it
	}
	slot, ok, err := ai.AcquireSlot(ctx, g.Pool, g.firm.ID, settings)
	if err != nil {
		return err
	}
	if !ok {
		return slotWait
	}
	return slot.Release(ctx)
}

// askAI has the replies judged and, when a reminder is due, its sentences written.
func (g *group) askAI(ctx context.Context, thread core.Thread, lastSent core.Message, later []string, history rules.ReminderHistory, reminderDue bool) (ai.FollowUpResult, error) {
	var none ai.FollowUpResult
	if g.instructions.Version == 0 {
		return none, failed("AI", settingError("The firm has no active instructions, so the AI was not used. Activate a version in Settings."))
	}
	client, settings, err := g.Connectors.AI(ctx, g.firm.ID)
	if err != nil {
		return none, failed("AI", err)
	}
	conversation, firmIDs := g.forAI(thread)
	slot, ok, err := ai.AcquireSlot(ctx, g.Pool, g.firm.ID, settings)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, slotWait
	}
	answer, attempts, err := ai.AnalyzeFollowUp(ctx, client, settings.ContextTokens, ai.FollowUpInput{
		Instructions: g.instructions, Person: g.person.Name,
		// Not the task's name or description: both are staff's own words. The firm's messages say
		// what was asked for.
		OutstandingItems: []string{fmt.Sprintf("everything the firm asked for in its messages in this conversation, from %s to %s, that has not been answered",
			history.OriginalRequest, core.On(lastSent.SentAt, g.loc))},
		Thread: conversation, FirmMessageIDs: firmIDs, ReminderDue: reminderDue,
		SignOffLine: g.firm.SignOffLine, Footer: g.firm.Footer,
	})
	releaseErr := slot.Release(ctx)

	// Written down now and not with the result: a failed call counts too, and the job may still
	// have to wait before it can finish.
	saveCtx, cancel := saving(ctx)
	defer cancel()
	saveErr := g.inFirm(saveCtx, g.firm.ID, func(tx pgx.Tx) error {
		if err := ai.RecordCalls(saveCtx, tx, settings, attempts, ""); err != nil {
			return err
		}
		if err != nil || answer.RequiresHumanReview || answer.Status != ai.UnrelatedReply && answer.Status != ai.AutomaticReply {
			return nil
		}
		for _, id := range later {
			if _, err := tx.Exec(saveCtx, `
				insert into off_topic_replies (firm_id, provider_thread_id, provider_message_id, integration_id)
				values (current_firm(), $1, $2, $3) on conflict do nothing`, thread.ID, id, g.mailboxID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return none, failed("AI", err)
	}
	return answer, errors.Join(saveErr, releaseErr)
}

// label names the matter. It is empty when the matter could not be read; save then fills in
// what we hold.
func (g *group) label() string {
	if g.matter.ProviderID == "" {
		return ""
	}
	return matterLabel(g.matter)
}

// history turns the counted days into the events that are stored for each task.
func (g *group) history(threadID string, h rules.ReminderHistory) []event {
	events := []event{{"original_request", h.OriginalRequest, threadID, ""}}
	for _, d := range h.Days {
		events = append(events, event{"reminder_sent", d, threadID, ""})
	}
	return events
}

func (g *group) responded(res *result, thread core.Thread, later []core.Message, answer ai.FollowUpResult) {
	reply := later[len(later)-1]
	for _, m := range later {
		if slices.Contains(answer.Evidence, m.ID) {
			reply = m
		}
	}
	who, mustAct := personLabel(g.person), answer.StaffMustAct || answer.RequiresHumanReview
	summary := answer.ReplySummary
	if answer.Status != ai.Replied {
		// Found to be an answer at an earlier look. What the AI says today does not undo that.
		summary, mustAct = "The person replied earlier in this conversation.", true
	}
	title, reason := g.person.Name+" replied to a follow-up", "The person has replied, and the reply needs someone at the firm."
	// Who wrote is read from the message, never taken from the AI. A reply from an address
	// Clio does not hold for the person is shown as that, and a person always looks at it.
	if !rules.IsPersonAddress(g.person, reply.From.Email) {
		sender := strings.Join(strings.Fields(reply.From.Email), " ")
		if len(sender) > 120 {
			sender = sender[:120]
		}
		who, mustAct = sender+" (not a known address of "+g.person.Name+")", true
		title = "A reply to a follow-up came from an address not known for " + g.person.Name
		reason = "The reply was not sent from an address Clio holds for this person. Check who wrote it before relying on it."
	}
	res.report.Responses = append(res.report.Responses, core.ReportResponse{Matter: g.label(),
		Person: who, Summary: summary, NeedsStaffAction: mustAct})
	res.events = append(res.events, event{"response_received", core.On(reply.SentAt, g.loc), thread.ID, reply.ID})
	if mustAct {
		res.review = g.item(title, reason, "reply:"+reply.ID, thread.ID)
	}
}

// reminderEntry is the report's line for a reminder on the given reminder day.
func (g *group) reminderEntry(day int, history rules.ReminderHistory) (core.ReportReminder, error) {
	label, ok := rules.LabelFor(rules.DraftOrigin{ClioTask: true})
	if !ok {
		return core.ReportReminder{}, errors.New("followup: a reminder has no label")
	}
	entry := core.ReportReminder{Person: personLabel(g.person), Matter: g.label(), ReminderDay: day, Of: max(g.firm.ReminderDays, day),
		Reason: joined(g.tasks, rules.TaskReason), Label: label}
	if len(g.custom) > 0 {
		entry.Reason += ". Custom reminder of " + shortDate(g.custom[0].On) + ", set by " + oneLine(g.custom[0].SetBy)
	}
	if note := g.loggedDates(history); note != "" {
		entry.Reason += ". " + note
	}
	if g.severalFit {
		entry.Reason += ". Several conversations fitted: the reminder is in the one the firm wrote in last"
	}
	return entry, nil
}

// draftMark names a draft by its words, its recipients and whether it has attachments, whatever
// its line breaks and spacing: Gmail may wrap a draft differently from how it was written. A
// draft with the same mark is the draft as the system wrote it.
func draftMark(body string, to, cc []core.Address, attachments int) string {
	list := func(kind string, addresses []core.Address) string {
		var out []string
		for _, a := range addresses {
			out = append(out, strings.ToLower(strings.TrimSpace(a.Email)))
		}
		slices.Sort(out)
		return kind + strings.Join(out, ",")
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{strings.Join(strings.Fields(body), " "), list("to:", to), list("cc:", cc),
		fmt.Sprint("attachments:", attachments)}, "\n")))
	return hex.EncodeToString(sum[:])
}

// takeBack removes what the monitor put in front of staff before the person replied: a call
// task that is still only proposed, and the reminder draft that is still unsent. Sending that
// draft now would ask for what has arrived.
//
// A reminder answers the firm's last message, so only a draft that does is looked at: the
// answer that the reply workflow drafts to the person's email is not one. The draft is removed
// only when it is the one this system wrote, with the same words, recipients and no attachment,
// and when no other follow-up of today shares the conversation. In every other case it stays,
// and staff are told to look.
func (g *group) takeBack(ctx context.Context, mailbox gmail.Client, res *result, thread core.Thread, lastSent core.Message, history rules.ReminderHistory) error {
	if key, err := rules.CallTaskKey(g.firm.ID, g.matterID, g.person, history.RoundStarted); err == nil {
		res.withdrawn = append(res.withdrawn, callDedupe(key))
	}
	reminder := func(m core.Message) bool {
		return m.IsDraft && lastSent.MessageIDHeader != "" && len(m.References) > 0 &&
			m.References[len(m.References)-1] == lastSent.MessageIDHeader
	}
	waits := slices.ContainsFunc(thread.Messages, reminder)
	var id, mark *string
	var shared bool
	err := g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `select exists (select from follow_up_groups
			where daily_run_id = $1 and provider_thread_id = $2 and id <> $3 and integration_id = $4)`, g.runID, thread.ID, g.id, g.mailboxID).Scan(&shared); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
			select draft_id, draft_hash from follow_up_groups
			where provider_thread_id = $1 and integration_id = $2 and draft_id is not null order by created_at desc limit 1`, thread.ID, g.mailboxID).Scan(&id, &mark)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || waits {
			return err
		}
		// No draft waits. An earlier attempt of this look may have removed it and then failed
		// to save its result: the ledger remembers, and the day's report must not go on naming
		// a reminder that is gone (carry).
		key, err := rules.Key("withdraw_reminder", map[string]string{"firm": g.firm.ID, "draft": *id})
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, "select exists (select from action_executions where idempotency_key = $1 and execution_status = 'succeeded')",
			key).Scan(&res.tookBack)
	})
	if err != nil || !waits {
		return err
	}
	// The AI can take minutes. Look at the clock and at the conversation again before writing.
	if _, _, today, err := g.openHours(g.firm); err != nil {
		return err
	} else if today != g.today {
		return notYet(time.Second)
	}
	fresh, err := mailbox.Thread(ctx, thread.ID)
	if err != nil {
		return failed("Gmail", err)
	}
	var waiting []core.Message
	for _, m := range fresh.Messages {
		if reminder(m) {
			waiting = append(waiting, m)
		}
	}
	if len(waiting) == 0 {
		return nil // sent or deleted meanwhile
	}
	ours := !shared && id != nil && mark != nil && len(waiting) == 1 &&
		draftMark(waiting[0].Body, waiting[0].To, waiting[0].Cc, len(waiting[0].Attachments)) == *mark
	if !ours {
		const reason = "An unsent draft that follows up on the firm's last message is still in the conversation, and the person has replied. It was changed after it was written, could not be told apart, or is also the reminder for another follow-up, so it was left in place. Check it in Gmail before it is sent, or delete it."
		if n := len(res.report.Responses); n > 0 {
			res.report.Responses[n-1].NeedsStaffAction = true
		}
		if res.review == nil {
			res.review = g.item("An unsent follow-up draft waits although "+g.person.Name+" has replied", reason,
				"stale_draft:"+thread.ID+":"+lastSent.ID, thread.ID)
		} else {
			res.review.Reason += " " + reason
		}
		return nil
	}
	key, err := rules.Key("withdraw_reminder", map[string]string{"firm": g.firm.ID, "draft": *id})
	if err != nil {
		return err
	}
	_, _, err = ledger.Do(ctx, g.Pool, g.firm.ID, ledger.Action{Key: key, Type: "gmail.delete_draft", TargetID: *id,
		Summary: "Removed an unsent reminder draft from Gmail because the person has replied."}, nil,
		func(ctx context.Context) (string, error) { return *id, mailbox.DeleteDraft(ctx, *id) })
	if err != nil {
		return failed("Gmail", err)
	}
	res.tookBack = true
	return nil
}

// remind creates the reminder draft (section 6A, step 8).
func (g *group) remind(ctx context.Context, mailbox gmail.Client, clioClient clio.Client, res result, thread core.Thread, lastSent core.Message,
	decision rules.Decision, history rules.ReminderHistory, drafted core.Date, answer *ai.FollowUpResult, tied bool) (result, error) {
	entry, err := g.reminderEntry(decision.ReminderDay, history)
	if err != nil {
		return result{}, err
	}
	label := entry.Label
	const covered = ". The draft made in this conversation today covers it"
	if !drafted.IsZero() {
		sent, err := g.send(ctx, mailbox, clioClient, thread, lastSent, label)
		if err != nil {
			return result{}, err
		}
		if drafted == g.today {
			// The look that wrote today's draft may not have been able to save its result. The
			// reminder history (PRD FR-12) gets its line here then: saving keeps one a day.
			res.events = append(res.events, event{"reminder_drafted", g.today, thread.ID, lastSent.ID})
		}
		switch {
		case sent:
			entry.Sent = true
		case drafted == g.today:
			entry.Reason += covered
			// An earlier look of today sent it: the line goes on saying so.
			entry.Sent = g.hasLast && slices.ContainsFunc(g.last.Reminders, func(r core.ReportReminder) bool { return r.Sent })
		default:
			entry.Reason += ". The draft of " + shortDate(drafted) + " is still waiting in Gmail, so no second one was made"
		}
		// A draft that is held for the next look keeps a custom reminder open, as below.
		res.report.Reminders, res.reminded = append(res.report.Reminders, entry), entry.Sent || !g.held
		return res, nil
	}

	body, err := rules.ComposeEmail(g.firm, g.person.Salutation(), answer.Text)
	if err != nil {
		manual := g.manual("integration_error", "A reminder could not be written", "The AI's text did not fit the firm's email format, so no reminder was drafted.", thread.ID)
		g.fromAI(manual.review, answer)
		return manual, nil
	}
	// The AI can take minutes. Look at the clock and at the conversation again before writing.
	if _, _, today, err := g.openHours(g.firm); err != nil {
		return result{}, err
	} else if today != g.today {
		return result{}, notYet(time.Second)
	}
	fresh, err := mailbox.Thread(ctx, thread.ID)
	if err != nil {
		return result{}, failed("Gmail", err)
	}
	if !slices.Equal(messageIDs(fresh.Messages), messageIDs(thread.Messages)) {
		return result{}, notYet(time.Second) // something arrived or was sent: decide again
	}
	if custom, err := g.reminders(ctx); err != nil {
		return result{}, err
	} else if slices.ContainsFunc(g.tasks, func(t core.Task) bool { return custom[t.ProviderID].Waits(g.today) }) {
		return result{}, notYet(time.Second) // staff set a custom reminder meanwhile: decide again
	}

	key, err := rules.ReminderDraftKey(g.firm.ID, g.mailboxID, thread.ID, g.today)
	if err != nil {
		return result{}, err
	}
	toSend, whyNot, doubt := g.mayBeSent(tied, answer)
	purpose := "for a person to send"
	if toSend {
		purpose = "to be sent"
	}
	draft, already, err := drafts.Create(ctx, g.Pool, mailbox, g.firm.ID, drafts.Reply{
		Key: key, ReplyTo: lastSent, To: lastSent.To, Cc: lastSent.Cc, Body: body, Label: label,
		// Which instructions and which model wrote the text is part of the record (PRD FR-06).
		Summary: fmt.Sprintf("Drafted a follow-up reminder in Gmail %s. Instructions version %d, model %s.",
			purpose, g.instructions.Version, oneLine(g.firm.AI.Model)),
	})
	switch {
	case errors.Is(err, drafts.ErrCannotReply):
		return g.manual("no_thread", "A reminder could not be drafted",
			"Gmail cannot make a reply to the firm's last message in the conversation, because of its headers or its recipients.", thread.ID), nil
	case errors.Is(err, drafts.ErrLeftBehind):
		res := g.manual("integration_error", "Delete a misplaced draft in Gmail",
			"Gmail put a reminder draft outside its conversation and it could not be removed. Find it in Drafts and delete it.", thread.ID)
		res.report.Errors = append(res.report.Errors, core.ReportError{Source: "Gmail", Message: "A misplaced reminder draft without a label could not be removed."})
		return res, nil
	case err != nil:
		return result{}, failed("Gmail", err)
	}
	if already {
		entry.Reason += covered
	} else if draft.ID != "" {
		// Written down at once, not with the result: a look that is overtaken before it can
		// save must still know its own draft when the person has replied by the next look.
		g.draftID, g.draftHash = draft.ID, draftMark(body, lastSent.To, lastSent.Cc, 0)
		if err := g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
			// Whether it was written to be sent is decided here, once, and stays with the draft.
			_, err := tx.Exec(ctx, "update follow_up_groups set draft_id = $2, draft_hash = $3, draft_to_send = $4 where id = $1",
				g.id, g.draftID, g.draftHash, toSend)
			return err
		}); err != nil {
			return result{}, err
		}
	}
	if toSend {
		if entry.Sent, err = g.send(ctx, mailbox, clioClient, thread, lastSent, label); err != nil {
			return result{}, err
		}
	} else if whyNot != "" {
		entry.Reason += ". " + whyNot
		if doubt && res.review == nil {
			res.review = g.item("Check a reminder before it is sent", "The AI was not sure about this conversation, so the reminder was left as a draft in Gmail. Read the conversation, then send the draft or delete it.",
				"reminder_doubt:"+thread.ID+":"+lastSent.ID, thread.ID)
			g.fromAI(res.review, answer)
		}
	}
	// A reminder that is to be sent and could not be yet keeps a custom reminder open: the next
	// look sends it.
	res.report.Reminders, res.reminded = append(res.report.Reminders, entry), entry.Sent || !toSend
	res.events = append(res.events, event{"reminder_drafted", g.today, thread.ID, lastSent.ID})
	return res, nil
}

// minConfidence is how sure the AI must be of its reading of a conversation before the system
// sends a reminder by itself. Below it the reminder stays a draft. It is the bar that an answer
// to an incoming email must clear too.
const minConfidence = 0.7

// mayBeSent says whether the reminder of this look may go out by itself, for a firm whose
// administrator switched the sending of reminders on (PRD FR-09). why is the sentence for the
// report when it may not, and doubt is true when a person should look at the conversation.
func (g *group) mayBeSent(tied bool, answer *ai.FollowUpResult) (send bool, why string, doubt bool) {
	switch {
	case !g.sending.Reminders:
		return false, "", false
	case g.severalFit:
		// The latest of several conversations is a good guess, and a guess is not sent.
		return false, "Not sent: a person must check that it is the right conversation", false
	case !tied:
		// The only conversation with this person is not proof that it is about this matter.
		return false, "Not sent: the conversation names neither the matter nor the client, so a person must check that it is the right one", false
	case answer != nil && (answer.RequiresHumanReview || answer.Confidence < minConfidence || len(answer.MissingOrConflicting) > 0):
		return false, "Not sent: the AI was not sure about this conversation", true
	}
	return true, "", false
}

// send sends the reminder draft that waits in the conversation, for a firm whose administrator
// switched the sending of reminders on (PRD FR-09). sent is false when nothing was sent.
//
// Only a draft that this system wrote in order to send it is sent, and only as it was written:
// the one draft that answers the firm's last message, with the same words and recipients and
// no attachment. A draft that was written for staff to send, before the switch was turned on or
// because of a doubt, stays theirs, and so does one that a person changed. A draft that was to
// be sent and was not, because the firm closed or the job died, is sent at the next look under
// the key of the day it was written, so it can go out once.
func (g *group) send(ctx context.Context, mailbox gmail.Client, clioClient clio.Client, thread core.Thread, lastSent core.Message, label core.GmailLabel) (sent bool, err error) {
	if !g.sending.Reminders {
		return false, nil
	}
	var id, mark *string
	var toSend bool
	var written core.Date
	err = g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			select g.draft_id, g.draft_hash, g.draft_to_send, r.run_date
			from follow_up_groups g join daily_runs r on r.id = g.daily_run_id
			where g.provider_thread_id = $1 and g.integration_id = $2 and g.draft_id is not null order by g.created_at desc limit 1`, thread.ID, g.mailboxID).
			Scan(&id, &mark, &toSend, &written)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || id == nil || mark == nil || !toSend {
		return false, err
	}
	// Writing the draft took minutes with the AI and requests of its own. Staff may have dealt
	// with the task meanwhile: read it again, then the clock and the conversation.
	tasks := len(g.tasks)
	if early, err := g.reread(ctx, clioClient); err != nil {
		return false, err
	} else if early != nil || len(g.tasks) != tasks {
		g.held = true
		return false, nil // the next look reports what changed
	}
	if _, _, today, err := g.openHours(g.firm); err != nil {
		return false, err
	} else if today != g.today {
		return false, notYet(time.Second)
	}
	fresh, err := mailbox.Thread(ctx, thread.ID)
	if err != nil {
		return false, failed("Gmail", err)
	}
	if !slices.Equal(messageIDs(fresh.Messages), messageIDs(thread.Messages)) {
		return false, notYet(time.Second) // something arrived or was sent: decide again
	}
	var waiting []core.Message
	for _, m := range fresh.Messages {
		if m.IsDraft && len(m.References) > 0 && m.References[len(m.References)-1] == lastSent.MessageIDHeader {
			waiting = append(waiting, m)
		}
	}
	if len(waiting) != 1 || draftMark(waiting[0].Body, waiting[0].To, waiting[0].Cc, len(waiting[0].Attachments)) != *mark {
		return false, nil // none, several, or one that a person changed
	}
	key, err := g.sendKey(thread.ID, written)
	if err != nil {
		return false, err
	}
	_, _, err = drafts.Send(ctx, g.Pool, mailbox, g.firm.ID, drafts.Sending{
		Type: drafts.Reminder, Key: key, MailboxID: g.mailboxID, DraftID: *id, ReplyTo: lastSent, To: lastSent.To, Cc: lastSent.Cc,
		Body: waiting[0].Body, Label: label, Summary: g.sentSummary(), Clock: g.Clock,
	})
	switch {
	case errors.Is(err, drafts.ErrNotOurs), errors.Is(err, drafts.ErrSwitchedOff), errors.Is(err, drafts.ErrClosed):
		g.held = errors.Is(err, drafts.ErrClosed)
		return false, nil // the draft stays where it is, for a person or for the next look
	case err != nil:
		return false, failed("Gmail", err)
	}
	return true, nil
}

func (g *group) sendKey(threadID string, written core.Date) (string, error) {
	draftKey, err := rules.ReminderDraftKey(g.firm.ID, g.mailboxID, threadID, written)
	if err != nil {
		return "", err
	}
	return rules.SendKey(g.firm.ID, draftKey)
}

func (g *group) sentSummary() string {
	return fmt.Sprintf("Sent a follow-up reminder from Gmail. Instructions version %d, model %s.", g.instructions.Version, oneLine(g.firm.AI.Model))
}

// settle finishes the record of a reminder that Gmail sent without this system hearing of it:
// the answer to the send call was lost, or the job died before it could write the result down.
// It sends nothing (drafts.Confirm). own is the firm's message that the reminder answered, when
// the conversation holds the reminder that this system sent today: the look then reports it as
// its reminder, and not as contact by staff.
func (g *group) settle(ctx context.Context, mailbox gmail.Client, thread core.Thread) (own *core.Message, err error) {
	var id *string
	var written core.Date
	err = g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			select g.draft_id, r.run_date from follow_up_groups g join daily_runs r on r.id = g.daily_run_id
			where g.provider_thread_id = $1 and g.integration_id = $2 and g.draft_id is not null and g.draft_to_send
			order by g.created_at desc limit 1`, thread.ID, g.mailboxID).Scan(&id, &written)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || id == nil {
		return nil, err
	}
	label, ok := rules.LabelFor(rules.DraftOrigin{ClioTask: true})
	if !ok {
		return nil, errors.New("followup: a reminder has no label")
	}
	key, err := g.sendKey(thread.ID, written)
	if err != nil {
		return nil, err
	}
	sentID, err := drafts.Confirm(ctx, g.Pool, mailbox, g.firm.ID, drafts.Sending{
		Type: drafts.Reminder, Key: key, ReplyTo: core.Message{ThreadID: thread.ID}, Label: label, Summary: g.sentSummary(),
	})
	if err != nil {
		return nil, failed("Gmail", err)
	}
	if sentID == "" || written != g.today {
		return nil, nil
	}
	at := slices.IndexFunc(thread.Messages, func(m core.Message) bool { return m.ID == sentID })
	if at < 0 || len(thread.Messages[at].References) == 0 {
		return nil, nil
	}
	answered := thread.Messages[at].References[len(thread.Messages[at].References)-1]
	if i := slices.IndexFunc(thread.Messages, func(m core.Message) bool { return m.MessageIDHeader == answered }); i >= 0 {
		return &thread.Messages[i], nil
	}
	return nil, nil
}

// withoutOwnAnswers is the conversation without the answers to incoming email that this system
// sent itself (PRD FR-09). The reminder rules read every message the firm sent as the firm
// asking: it becomes the firm's last message, contact by staff today, or a reminder day. An
// automatic "thank you for your email" is none of these. Left in, it would hide the reply it
// answers, and the person who replied would be reminded.
func (g *group) withoutOwnAnswers(ctx context.Context, thread core.Thread) (core.Thread, error) {
	var answers []string
	err := g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `select provider_response_reference from action_executions
			where action_type = $1 and target_record_id = $2 and execution_status = 'succeeded'
			  and provider_response_reference is not null`, drafts.Answer, thread.ID)
		if err != nil {
			return err
		}
		answers, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil || len(answers) == 0 {
		return thread, err
	}
	out := core.Thread{ID: thread.ID}
	for _, m := range thread.Messages {
		if !slices.Contains(answers, m.ID) {
			out.Messages = append(out.Messages, m)
		}
	}
	return out, nil
}

// loggedDates reports a difference between the counted days and the dates in the tasks.
func (g *group) loggedDates(history rules.ReminderHistory) string {
	var logged []core.Date
	for _, t := range g.tasks {
		logged = append(logged, rules.DatesIn(t.Description, g.today)...)
	}
	var notes []string
	diff := rules.CompareLoggedDates(history, logged, g.today)
	if len(diff.OnlyLogged) > 0 {
		notes = append(notes, "Dates written in the task without a message sent that day: "+shortDates(slices.Compact(diff.OnlyLogged)))
	}
	if len(diff.OnlyCounted) > 0 {
		notes = append(notes, "Reminders sent but not written in the task: "+shortDates(diff.OnlyCounted))
	}
	return strings.Join(notes, ". ")
}

// callTask proposes a call instead of a fourth reminder (section 6A, step 9). Nothing is
// created in Clio: a person approves the proposal first.
func (g *group) callTask(ctx context.Context, client clio.Client, res result, threadID string, history rules.ReminderHistory, answer *ai.FollowUpResult) (result, error) {
	task, err := rules.NewCallTask(rules.FollowUpGroup{MatterID: g.matterID, Person: g.person, Tasks: g.tasks}, history, g.hours, g.today)
	if err != nil {
		return result{}, err
	}
	key, err := rules.CallTaskKey(g.firm.ID, g.matterID, g.person, history.RoundStarted)
	if err != nil {
		return result{}, err
	}
	days := fmt.Sprintf("%s with no reply: %s.", rules.ReminderDays(len(history.Days)), shortDates(history.Days))
	entry := core.ReportCallTask{Title: task.Name, Matter: g.label()}
	report := func(state, detail, reviewID string) (result, error) {
		entry.State, entry.Detail, entry.ReviewID = state, detail, reviewID
		if note := g.loggedDates(history); note != "" {
			entry.Detail += " " + note + "."
		}
		res.report.CallTasks = append(res.report.CallTasks, entry)
		return res, nil
	}

	var number int64
	var status string
	var created bool
	err = g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "select exists (select from action_executions where idempotency_key = $1 and execution_status = 'succeeded')", key).
			Scan(&created); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, "select number, status from review_items where dedupe_key = $1 and status <> 'superseded' order by number desc limit 1",
			callDedupe(key)).Scan(&number, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	reviewID := fmt.Sprintf("R-%d", number)
	switch {
	case err != nil:
		return result{}, err
	case created:
		// Our own task, made after an approval. Asked before Clio is: Clio would only say that
		// an open task of that name exists.
		return report("created", days+" The call task was approved and created in Clio.", "")
	}
	open, err := client.OpenTasksNamed(ctx, g.matterID, task.Name)
	if err != nil {
		return result{}, failed("Clio", err)
	}
	switch {
	case len(open) > 0:
		return report("already_open", "An open call task was found, so no second one was proposed.", "")
	case status == "pending":
		return report("proposed", days+" The proposal is waiting for approval.", reviewID)
	case status == "rejected":
		return report("proposed", days+" Staff rejected the call task, so it was not proposed again.", reviewID)
	case status != "":
		return report("proposed", days+" The proposal was approved.", reviewID)
	}
	if task.AssigneeID == "" {
		manual := g.manual("missing_clio_data", "A call task has nobody to do it",
			"No reply after "+rules.ReminderDays(len(history.Days))+", but the follow-up task is not assigned to a user in Clio. Create the call task by hand.", threadID)
		manual.events = res.events
		return manual, nil
	}

	due := task.DueDate.At(0, 0, time.UTC).Format("Jan 2, 2006") + " (next business day)"
	res.review = g.item("Create a call task for "+g.person.Name,
		fmt.Sprintf("%s with no reply since the original request on %s. No call task is open on this matter, so a call task is proposed instead of another reminder.",
			rules.ReminderDays(len(history.Days)), shortDate(history.OriginalRequest)), "", threadID)
	res.review.Kind, res.review.DedupeKey = "clio_change", callDedupe(key)
	res.review.Payload.CustomFields = g.relevantFields()
	res.review.Payload.Evidence = append(res.review.Payload.Evidence, core.ReviewEvidence{Source: "Clio", Reference: g.matterID,
		Description: "No open call task on this matter."})
	res.review.Payload.Evidence[0].Description = fmt.Sprintf("Original request sent %s. Reminders sent %s. No reply.",
		shortDate(history.OriginalRequest), shortDates(history.Days))
	res.review.Payload.ProposedChange = &core.ProposedChange{
		Summary: "Create a task in Clio",
		Fields: []core.NameValue{
			{Name: "Task name", Value: task.Name}, {Name: "Priority", Value: task.Priority}, {Name: "Due", Value: due},
			{Name: "Assignee", Value: oneLine(task.AssigneeName) + " (assignee of the original task)"},
			{Name: "Matter", Value: g.label()}, {Name: "Description", Value: task.Description},
		},
		Note: "The original follow-up task is not completed or edited.",
		CreateTask: &core.ProposedTask{MatterProviderID: task.MatterID, Name: task.Name, Description: task.Description,
			Priority: task.Priority, DueDate: task.DueDate, AssigneeID: task.AssigneeID, IdempotencyKey: key},
	}
	g.fromAI(res.review, answer)
	res.events = append(res.events, event{"call_task_proposed", g.today, threadID, ""})
	return report("proposed", days, "")
}

func callDedupe(key string) string { return "call_task:" + key }

// relevantFields lists the matter fields that tell a reviewer whom to call. Special
// instructions are left out: staff keep notes there.
func (g *group) relevantFields() []core.ReviewField {
	var out []core.ReviewField
	source := "Clio matter " + cmp.Or(oneLine(g.matter.DisplayNumber), g.matter.ProviderID)
	for _, key := range []string{"law_firm_name", "law_firm_email", "law_firm_telephone", "dead", "bank_closing"} {
		name := g.firm.CustomFieldNames[key]
		if value, ok := g.matter.Field(name); ok && name != "" && strings.TrimSpace(value) != "" {
			out = append(out, core.ReviewField{Name: name, Value: value, Source: source + ", custom field"})
		}
	}
	if g.person.Role != "" {
		out = append(out, core.ReviewField{Name: g.person.Role, Value: g.person.Name, Source: source + ", related contact"})
	}
	return out
}

// item starts a review item about this group. subject makes its dedupe key.
func (g *group) item(title, reason, subject, threadID string) *store.ReviewItem {
	item := &store.ReviewItem{
		Kind: "manual", Title: title, Reason: reason, DedupeKey: "followup:" + subject,
		ProviderThreadID: threadID, Person: personLabel(g.person),
		Payload: core.ReviewPayload{MatterLabel: g.label(), TaskName: taskNames(g.tasks)},
	}
	// The mailbox the follow-up belongs to, with or without a conversation: the review queue
	// can be narrowed to a mailbox.
	item.IntegrationID = g.mailboxID
	if threadID != "" {
		item.Payload.Evidence = append(item.Payload.Evidence, core.ReviewEvidence{Source: "Gmail", Reference: threadID,
			Description: "The conversation of this follow-up."})
	}
	for _, t := range g.tasks {
		item.Payload.Evidence = append(item.Payload.Evidence, taskEvidence(t))
	}
	return item
}

func (g *group) fromAI(item *store.ReviewItem, answer *ai.FollowUpResult) {
	if item != nil && answer != nil {
		item.Confidence, item.InstructionVersion, item.Model = &answer.Confidence, g.instructions.Version, g.firm.AI.Model
	}
}

// manual is the result for a group that a person must handle. The same problem has the same
// key every day, so it is queued once while it waits.
func (g *group) manual(kind, title, reason, threadID string) result {
	res := result{report: newReport()}
	res.report.Counts.FollowUpsKept = len(g.tasks)
	res.report.Counts.FollowUpsSkipped = len(g.taskIDs) - len(g.tasks)
	res.report.Exceptions = append(res.report.Exceptions, core.ReportException{Kind: kind,
		Matter: g.label(), Task: taskNames(g.tasks), Detail: reason})
	subject := kind + ":" + g.matterID + ":" + g.person.Key()
	if threadID != "" && g.lastMessage != "" {
		subject += ":" + g.lastMessage
	}
	res.review = g.item(title, reason, subject, threadID)
	return res
}

// failure is the result when the job gives up.
func (g *group) failure(err error) result {
	e := reportError(err)
	// A firm can have several mailboxes: the report says which one must be repaired.
	if e.Source == "Gmail" && g.mailboxName != "" {
		e.Message = oneLine(g.mailboxName) + ": " + e.Message
	}
	res := result{report: newReport()}
	res.report.Counts.FollowUpsNotProcessed = len(g.taskIDs)
	res.report.Errors = append(res.report.Errors, e)
	res.report.Exceptions = append(res.report.Exceptions, core.ReportException{Kind: "integration_error", Detail: "Not processed: " + e.Message})
	if e.Source == "AI" && !permanent(err) {
		res.review = g.item("The AI did not answer for a follow-up task", "The AI provider failed each time, so nobody has checked whether a reminder is due.",
			"ai:"+g.matterID+":"+g.person.Key(), "")
	}
	return res
}

// save writes the result of this look and brings the day's report up to date. It returns
// errAgain, and writes nothing, when another look was asked for meanwhile.
func (g *group) save(ctx context.Context, res result, status string) error {
	return g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		r, err := lockRun(ctx, tx, g.runID)
		if err != nil {
			return err
		}
		// Held until the commit: a request for another look that comes now waits, and then
		// finds the group done and sets it waiting again.
		var now string
		var wanted int
		if err := tx.QueryRow(ctx, "select status, wanted from follow_up_groups where id = $1 for update", g.id).Scan(&now, &wanted); err != nil || now == "done" {
			return err
		}
		if wanted != g.wanted {
			return errAgain
		}

		matter, names, err := savedNames(ctx, tx, g.id)
		if err != nil {
			return err
		}
		for i := range res.report.Exceptions {
			// A job that failed early has not read these.
			e := &res.report.Exceptions[i]
			e.Matter, e.Task = cmp.Or(e.Matter, matter), cmp.Or(e.Task, names)
		}
		for i := range res.report.StaffEngaged {
			res.report.StaffEngaged[i].Matter = cmp.Or(res.report.StaffEngaged[i].Matter, matter)
		}
		if g.matter.ProviderID != "" {
			if _, err := store.SaveMatter(ctx, tx, g.matter); err != nil {
				return err
			}
		}
		for _, t := range g.tasks {
			if _, err := store.SaveTask(ctx, tx, t, rules.Classify(t, g.today)); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, "select id::text, coalesce(matter_id::text, ''), due_status from clio_tasks where provider_task_id = any($1) order by array_position($1, provider_task_id)", g.taskIDs)
		if err != nil {
			return err
		}
		type saved struct{ ID, MatterID, DueStatus string }
		tasks, err := pgx.CollectRows(rows, pgx.RowToStructByPos[saved])
		if err != nil {
			return err
		}

		if res.review != nil {
			res.review.Payload.MatterLabel = cmp.Or(res.review.Payload.MatterLabel, matter)
			res.review.Payload.TaskName = cmp.Or(res.review.Payload.TaskName, names)
			if len(tasks) > 0 {
				res.review.TaskID, res.review.MatterID, res.review.DueStatus = tasks[0].ID, tasks[0].MatterID, core.DueStatus(tasks[0].DueStatus)
			}
			// Not again today once a person has dealt with it: the monitor looks many times a day.
			since := g.Clock.Now()
			if g.loc != nil && !g.today.IsZero() {
				since = g.today.At(0, 0, g.loc)
			}
			id, err := raise(ctx, tx, *res.review, since)
			if err != nil {
				return err
			}
			for i := range res.report.Exceptions {
				res.report.Exceptions[i].ReviewID = id
			}
			for i := range res.report.CallTasks {
				res.report.CallTasks[i].ReviewID = id
			}
		}
		for _, t := range tasks {
			for _, e := range res.events {
				// A thread has one draft a day, so the unique index keeps one row of that kind.
				if _, err := tx.Exec(ctx, `
					insert into reminder_events (firm_id, clio_task_id, matter_id, provider_thread_id, recipient_reference,
						event_type, event_date, provider_message_id, integration_id)
					select current_firm(), $1, nullif($2, '')::uuid, $3, $4, $5, $6, nullif($7, ''), nullif($8, '')::uuid
					where not exists (select from reminder_events where clio_task_id = $1 and provider_thread_id = $3
						and event_type = $5 and event_date = $6 and integration_id is not distinct from nullif($8, '')::uuid)
					on conflict do nothing`,
					t.ID, t.MatterID, e.threadID, g.person.Key(), e.kind, e.date, e.messageID, g.mailboxID); err != nil {
					return err
				}
			}
		}
		for _, key := range res.withdrawn {
			rows, err := tx.Query(ctx, `
				update review_items set status = 'superseded', decided_at = $2
				where dedupe_key = $1 and status = 'pending' returning number`, key, g.Clock.Now())
			if err != nil {
				return err
			}
			numbers, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				return err
			}
			why := "Withdrew a proposed call task because the person has replied."
			if res.remindsOn {
				why = "Withdrew a proposed call task because the firm now reminds for more days before a call."
				if len(g.custom) > 0 {
					why = "Withdrew a proposed call task because a custom reminder is due today."
				}
			}
			for _, n := range numbers {
				if err := audit.Record(ctx, tx, audit.Event{
					Type: "review.superseded", ResourceType: "review_item", ResourceID: fmt.Sprintf("R-%d", n),
					Summary: why,
				}); err != nil {
					return err
				}
			}
		}

		// A look that reached a result says all there is to do about this follow-up now. One
		// that failed says nothing, so it withdraws nothing.
		if status == "done" && !res.allWait {
			ids, keep := make([]string, len(tasks)), []string{}
			for i, t := range tasks {
				ids[i] = t.ID
			}
			if res.review != nil && res.review.DedupeKey != "" {
				keep = append(keep, res.review.DedupeKey)
			}
			if err := withdraw(ctx, tx, ids, keep, res.review == nil && len(res.report.Responses) > 0, g.Clock.Now()); err != nil {
				return err
			}
		}

		if res.reminded && len(g.custom) > 0 {
			if err := store.TaskReminderWritten(ctx, tx, taskIDs(g.tasks), g.today); err != nil {
				return err
			}
		}

		res.report.Date = r.date // a zero date cannot be read back
		body, err := json.Marshal(res.report)
		if err != nil {
			return err
		}
		// A look that failed early found no conversation: the one an earlier look found stays,
		// so that a message in it still brings the group back.
		if _, err := tx.Exec(ctx, `
			update follow_up_groups set status = $2, outcome = $3, looked_at = $7,
				provider_thread_id = coalesce(nullif($4, ''), provider_thread_id),
				draft_id = coalesce(nullif($5, ''), draft_id), draft_hash = coalesce(nullif($6, ''), draft_hash)
			where id = $1`, g.id, status, body, g.threadID, g.draftID, g.draftHash, g.Clock.Now()); err != nil {
			return err
		}
		return g.refresh(ctx, tx, r)
	})
}
