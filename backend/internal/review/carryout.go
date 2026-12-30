package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/ledger"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// maxAttempts spreads the attempts over about six minutes. After that the job is on the
// failed-jobs screen, where an administrator can replay it.
const maxAttempts = 5

// Deps is what carrying out an approval needs.
type Deps struct {
	Pool       *pgxpool.Pool
	Connectors connect.Connectors
	Clock      core.Clock
	// OnMatchChosen is told which matter a person chose for an unclear email. It may be nil. It
	// runs in the transaction that marks the approval as carried out, so what it writes or
	// queues happens exactly once. It must not call Gmail, Clio or the AI: queue a job for that.
	OnMatchChosen func(ctx context.Context, tx pgx.Tx, m Match) error
	// OnTaskCreated is told that an approved task now exists in Clio. followUpTaskID is Clio's
	// id of the task the proposal was about. It may be nil, and the same rules apply as for
	// OnMatchChosen.
	OnTaskCreated func(ctx context.Context, tx pgx.Tx, firmID, followUpTaskID string) error
}

// Match is the matter a person chose for an email the system was unsure about.
type Match struct {
	FirmID         string
	ReviewID       string // such as R-1039
	EmailMessageID string // our id; empty when the item had none
	IntegrationID  string // the mailbox; empty when the item had none
	ThreadID       string // Gmail's id
	Candidate      core.ReviewCandidate
	ChosenBy       core.User
}

// Args is the job that carries out one approval. ReviewID is there for the failed-jobs screen.
type Args struct {
	FirmID     string `json:"firm_id"`
	ApprovalID string `json:"approval_id"`
	ReviewID   string `json:"review_id"`
}

func (Args) Kind() string { return "carry_out_approval" }

// Register adds this package's worker.
func Register(workers *river.Workers, deps Deps) { river.AddWorker(workers, &worker{Deps: deps}) }

type worker struct {
	river.WorkerDefaults[Args]
	Deps
}

// approval is a decision with everything needed to carry it out.
type approval struct {
	id, itemID, reviewID, kind, decision string
	edited, candidateID                  string
	decidedAt                            time.Time
	done                                 bool
	user                                 core.User
	taskID, mailboxID, threadID, emailID string // taskID is Clio's id, emailID is ours
	// sending is what the administrator lets the system send from the item's mailbox.
	sending store.Sending
	payload core.ReviewPayload
	label   core.GmailLabel // of the item's draft; empty when it has none
	// agreed is true when the person was told that approving sends the email. seenMessageID
	// is the newest message of the conversation they had on the screen then.
	agreed        bool
	seenMessageID string
	firm          core.Firm
}

// sends reports whether carrying this approval out sends an email: an approved draft, where
// the person was told so when they approved (PRD FR-09). What the firm's setting is today
// does not make an approval into one that sends.
func (a approval) sends() bool {
	return a.kind == KindDraftCheck && a.decision == ActionApprove && a.agreed && a.payload.GmailDraftID != ""
}

// superseded means the records changed since the approval, so it is not carried out. The text is
// the plain reason shown to people.
type superseded string

func (s superseded) Error() string { return string(s) }

// returned means a person must decide again. The text is the reason shown to them.
type returned string

func (r returned) Error() string { return string(r) }

func (w *worker) Work(ctx context.Context, job *river.Job[Args]) error {
	a, err := w.load(ctx, job.Args)
	if err != nil || a.done {
		return err
	}
	err = w.carryOut(ctx, a)

	var gone superseded
	var again returned
	var gmailLimit *gmail.RateLimitError
	var clioLimit *clio.RateLimitError
	switch {
	case errors.As(err, &gone):
		return w.close(ctx, a, string(gone))
	case errors.As(err, &again):
		return w.giveBack(ctx, a, string(again))
	case errors.Is(err, ledger.ErrInProgress):
		return river.JobSnooze(30 * time.Second)
	case errors.As(err, &gmailLimit):
		return river.JobSnooze(max(gmailLimit.RetryAfter, time.Second))
	case errors.As(err, &clioLimit):
		return river.JobSnooze(max(clioLimit.RetryAfter, time.Second))
	}
	return err
}

func (w *worker) load(ctx context.Context, args Args) (approval, error) {
	a := approval{id: args.ApprovalID}
	var raw []byte
	var number int64
	err := db.WithFirm(ctx, w.Pool, args.FirmID, func(tx pgx.Tx) (err error) {
		err = tx.QueryRow(ctx, `
			select i.id::text, i.number, i.kind, a.decision, coalesce(a.edited_response, ''), coalesce(a.candidate_id, ''),
			       a.reviewed_at, a.completed_at is not null, u.id::text, u.name, u.email, u.role,
			       coalesce(t.provider_task_id, ''), coalesce(i.integration_id::text, ''),
			       coalesce(i.provider_thread_id, ''), coalesce(i.email_message_id::text, ''), i.payload,
			       coalesce(i.gmail_label, ''), a.sends, coalesce(a.seen_message_id, '')
			from approvals a
			join review_items i on i.id = a.review_item_id
			join users u on u.id = a.reviewer_id
			left join clio_tasks t on t.id = i.clio_task_id
			where a.id = $1`, args.ApprovalID).Scan(
			&a.itemID, &number, &a.kind, &a.decision, &a.edited, &a.candidateID,
			&a.decidedAt, &a.done, &a.user.ID, &a.user.Name, &a.user.Email, &a.user.Role,
			&a.taskID, &a.mailboxID, &a.threadID, &a.emailID, &raw, &a.label, &a.agreed, &a.seenMessageID)
		if errors.Is(err, pgx.ErrNoRows) {
			// The approval went with its review item: the firm's data was reset, or the item's
			// mailbox was deleted with its data. Nothing is carried out for a decision that is
			// no longer there, and the job ends without an error.
			a.done = true
			return nil
		}
		if err != nil {
			return err
		}
		if a.firm, err = db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		a.sending, err = store.MailboxSending(ctx, tx, a.mailboxID)
		return err
	})
	if err != nil {
		return a, fmt.Errorf("review: loading the approval: %w", err)
	}
	if a.done {
		return a, nil
	}
	a.reviewID, a.user.FirmID = fmt.Sprintf("R-%d", number), args.FirmID
	if err := json.Unmarshal(raw, &a.payload); err != nil {
		return a, errors.New("review: the item has an unreadable payload")
	}
	return a, nil
}

// carryOut checks everything again and does what was approved. It returns superseded or returned
// when it must not be done.
func (w *worker) carryOut(ctx context.Context, a approval) error {
	// The action may have been done by a run that died before it could say so. Then what is true
	// of the records now, for example that the task exists, says nothing against it.
	//
	// An approval that sends has two actions when the draft was edited too: the edit, then the
	// sending. Only the sending says that it is done.
	var acted bool
	last := ""
	if a.sends() {
		last = drafts.Answer
	}
	err := db.WithFirm(ctx, w.Pool, a.firm.ID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select exists (select from action_executions
			where approval_id = $1 and execution_status = 'succeeded' and ($2 = '' or action_type = $2))`, a.id, last).Scan(&acted)
	})
	if err != nil {
		return fmt.Errorf("review: %w", err)
	}
	if acted {
		// The run that acted died before it could end the approval, so nobody has been told of
		// the task yet. complete runs this only for the run that ends the approval.
		var also func(tx pgx.Tx) error
		if a.kind == KindClioChange && a.decision == ActionApprove {
			also = w.taskCreated(ctx, a)
		}
		// The email is out and on record. Its label may still be missing: the label call comes
		// after the sending and can fail by itself.
		if a.sends() {
			if err := w.labelSent(ctx, a); err != nil {
				return err
			}
		}
		return w.complete(ctx, a, also)
	}

	// Both roles may decide review items (PRD section 5).
	if a.user.Role != core.RoleAdministrator && a.user.Role != core.RoleStaff {
		return returned("The person who approved this may no longer approve, so nothing was done. Decide again.")
	}
	if err := w.open(a); err != nil {
		return err
	}
	switch {
	case a.kind == KindClioChange && a.decision == ActionApprove:
		return w.createTask(ctx, a)
	case a.kind == KindDraftCheck && a.decision == ActionApprove && (a.edited != "" || a.sends()):
		return w.approveDraft(ctx, a)
	case a.kind == KindDraftCheck && a.decision == ActionReject && a.payload.GmailDraftID != "":
		return w.deleteDraft(ctx, a)
	case a.kind == KindUnclearMatch && a.decision == ActionMatch:
		return w.match(ctx, a)
	}
	return w.complete(ctx, a, nil)
}

// labelSent puts the label on an approved email that was sent by an earlier run of this job
// (PRD FR-08). It sends nothing: drafts.Confirm only finishes what the sending left undone.
func (w *worker) labelSent(ctx context.Context, a approval) error {
	var key string
	err := db.WithFirm(ctx, w.Pool, a.firm.ID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select idempotency_key from action_executions
			where approval_id = $1 and action_type = $2 and execution_status = 'succeeded'`, a.id, drafts.Answer).Scan(&key)
	})
	if err != nil || a.label == "" {
		return err
	}
	client, err := w.Connectors.Gmail(ctx, a.firm.ID, a.mailboxID)
	if err != nil {
		return err
	}
	_, err = drafts.Confirm(ctx, w.Pool, client, a.firm.ID, drafts.Sending{
		Type: drafts.Answer, Key: key, ReplyTo: core.Message{ThreadID: a.threadID}, Label: a.label,
		Summary: "Sent the answer approved in " + a.reviewID + " from Gmail.",
	})
	if errors.Is(err, drafts.ErrSentElsewhere) {
		return nil // it is another mailbox's message, and that mailbox labelled it
	}
	return err
}

// open snoozes the job to the next opening when the firm is closed (PRD FR-10).
func (w *worker) open(a approval) error {
	hours, err := rules.NewBusinessHours(a.firm)
	if err != nil {
		return err
	}
	now := w.Clock.Now()
	if hours.IsOpen(now) {
		return nil
	}
	return river.JobSnooze(hours.NextOpening(now).Sub(now))
}

// act does one outside action through the ledger and closes the approval.
func (w *worker) act(ctx context.Context, a approval, action ledger.Action,
	find func(context.Context) (string, bool, error), do func(context.Context) (string, error),
) error {
	return w.actAnd(ctx, a, action, find, do, nil)
}

// actAnd is act, with something more to write in the transaction that ends the approval.
func (w *worker) actAnd(ctx context.Context, a approval, action ledger.Action,
	find func(context.Context) (string, bool, error), do func(context.Context) (string, error),
	also func(tx pgx.Tx) error,
) error {
	// Reading the records took time. The hours are checked right before the write.
	if err := w.open(a); err != nil {
		return err
	}
	action.ApprovalID, action.ReviewItemID = a.id, a.itemID
	action.ActorID, action.ActorName = a.user.ID, a.user.Name
	if _, _, err := ledger.Do(ctx, w.Pool, a.firm.ID, action, find, do); err != nil {
		return err
	}
	return w.complete(ctx, a, also)
}

func (w *worker) createTask(ctx context.Context, a approval) error {
	if a.payload.ProposedChange == nil || a.payload.ProposedChange.CreateTask == nil || a.taskID == "" {
		return errors.New("review: the item holds no task to create")
	}
	p := *a.payload.ProposedChange.CreateTask

	// The same task may have been proposed twice and approved through the other item.
	var other bool
	err := db.WithFirm(ctx, w.Pool, a.firm.ID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select exists (select from action_executions
			where idempotency_key = $1 and execution_status = 'succeeded')`, p.IdempotencyKey).Scan(&other)
	})
	if err != nil {
		return fmt.Errorf("review: %w", err)
	}
	if other {
		return superseded("This task was already created in Clio from an earlier approval.")
	}

	client, err := w.Connectors.Clio(ctx, a.firm.ID)
	if err != nil {
		return err
	}
	location, err := a.firm.Location()
	if err != nil {
		return err
	}
	task, err := client.Task(ctx, a.taskID)
	if errors.Is(err, clio.ErrNotFound) {
		return superseded("The original task is no longer in Clio, so no new task was created.")
	}
	if err != nil {
		return err
	}
	switch status := rules.Classify(task, core.On(w.Clock.Now(), location)); {
	case status == core.Completed:
		return superseded("The original task was completed in Clio, so no new task was created.")
	case status == core.Inactive:
		return superseded("The original task is no longer active in Clio, so no new task was created.")
	case task.MatterProviderID != p.MatterProviderID:
		return superseded("The original task is now on another matter in Clio, so no new task was created.")
	}
	matters, err := client.Matters(ctx, []string{p.MatterProviderID})
	if err != nil {
		return err
	}
	if len(matters) != 1 {
		return superseded("The matter is no longer in Clio, so no new task was created.")
	}
	switch rules.MatterExclusion(a.firm, matters[0]) {
	case rules.ExcludedClosed:
		return superseded("The matter was closed in Clio, so no new task was created.")
	case rules.ExcludedDead:
		return superseded("The matter is marked dead in Clio, so no new task was created.")
	}

	return w.actAnd(ctx, a, ledger.Action{
		Key: p.IdempotencyKey, Type: "clio.create_task", TargetID: p.MatterProviderID,
		Summary: "Created a task in Clio from approved item " + a.reviewID + ".",
	}, func(ctx context.Context) (string, bool, error) {
		// Only a task with our description is the one an earlier attempt created.
		open, err := client.OpenTasksNamed(ctx, p.MatterProviderID, p.Name)
		for _, t := range open {
			if normalText(t.Description) == normalText(p.Description) {
				return t.ProviderID, true, err
			}
		}
		return "", false, err
	}, func(ctx context.Context) (string, error) {
		open, err := client.OpenTasksNamed(ctx, p.MatterProviderID, p.Name)
		if err != nil {
			return "", err
		}
		if len(open) > 0 {
			return "", superseded("An open task with the same name is already on the matter, so no new task was created.")
		}
		created, err := client.CreateTask(ctx, clio.NewTask{
			MatterID: p.MatterProviderID, Name: p.Name, Description: p.Description,
			Priority: p.Priority, DueDate: p.DueDate, AssigneeID: p.AssigneeID,
		})
		return created.ProviderID, err
	}, w.taskCreated(ctx, a))
}

// taskCreated tells whoever asked to hear of it that the approved task now exists in Clio.
func (w *worker) taskCreated(ctx context.Context, a approval) func(tx pgx.Tx) error {
	return func(tx pgx.Tx) error {
		if w.OnTaskCreated == nil {
			return nil
		}
		return w.OnTaskCreated(ctx, tx, a.firm.ID, a.taskID)
	}
}

// approveDraft writes an edited text back to the draft. When the person was told that approving
// sends the email, it then sends the draft: the approval is the look by a person that the
// draft was waiting for (PRD FR-09).
//
// Nothing is written or sent unless the draft in Gmail still is the one this item showed: the
// same words, the same recipients, no blind copy and no attachment. A person's own work in
// Gmail is never overwritten, and never sent for them.
func (w *worker) approveDraft(ctx context.Context, a approval) error {
	left := "the draft was not updated"
	if a.sends() {
		left = "nothing was sent"
		// What the person agreed to was an email that leaves at once. When sending was switched
		// off for the mailbox since, that is no longer theirs to decide alone.
		if !a.sending.Answers {
			return returned("Automatic sending was switched off after this was approved, so nothing was sent. Send the draft from Gmail, or decide again.")
		}
	}
	client, err := w.Connectors.Gmail(ctx, a.firm.ID, a.mailboxID)
	if err != nil {
		return err
	}
	thread, err := client.Thread(ctx, a.threadID)
	if errors.Is(err, gmail.ErrNotFound) {
		return superseded("The conversation is no longer in Gmail, so " + left + ".")
	}
	if err != nil {
		return err
	}
	var replyTo *core.Message
	newest, newer := "", false
	for i, m := range thread.Messages {
		if m.IsDraft {
			continue
		}
		if m.ID == a.payload.ReplyToMessageID {
			replyTo = &thread.Messages[i]
		}
		newest = m.ID
		newer = newer || m.SentAt.After(a.decidedAt)
	}
	if replyTo == nil {
		return superseded("The message this draft replies to is no longer in Gmail, so " + left + ".")
	}

	by := ledger.Action{ApprovalID: a.id, ReviewItemID: a.itemID, ActorID: a.user.ID, ActorName: a.user.Name}
	sending := drafts.Sending{
		Type: drafts.Answer, MailboxID: a.mailboxID, ReplyTo: *replyTo, To: a.payload.DraftTo, Cc: a.payload.DraftCc, Label: a.label,
		Summary: "Sent the answer approved in " + a.reviewID + " from Gmail.", Approval: by, Clock: w.Clock,
	}
	if a.sends() {
		if a.label == "" || replyTo.MessageIDHeader == "" {
			return errors.New("review: the item does not say which email its draft answers")
		}
		// The key of the answer itself, so that it goes out once whoever sends it: this
		// approval, or the job that wrote the draft.
		if sending.Key, err = rules.AnswerSendKey(a.firm.ID, replyTo.MessageIDHeader); err != nil {
			return err
		}
		// An earlier run of this job may have sent it without being able to say so.
		sent, err := drafts.Confirm(ctx, w.Pool, client, a.firm.ID, sending)
		switch {
		case errors.Is(err, drafts.ErrSentElsewhere):
			return superseded("This email was already answered from another mailbox of the firm, so nothing was sent.")
		case err != nil:
			return err
		case sent != "":
			return w.complete(ctx, a, nil)
		}
	}

	draft, err := client.Draft(ctx, a.payload.GmailDraftID)
	if errors.Is(err, gmail.ErrNotFound) {
		return superseded("The draft is no longer in Gmail: it was sent or deleted.")
	}
	if err != nil {
		return err
	}
	asShown := sameWords(draft.Body, a.payload.Draft) || a.edited != "" && sameWords(draft.Body, a.edited)
	if !asShown || draft.ThreadID != a.threadID || !sameRecipients(draft.To, a.payload.DraftTo) || !sameRecipients(draft.Cc, a.payload.DraftCc) ||
		len(draft.Bcc) > 0 || len(draft.Attachments) > 0 {
		return superseded("The draft was changed in Gmail after this item was raised, so it was left as it is.")
	}
	switch {
	case a.sends() && newest != a.seenMessageID:
		// Whatever came since the person looked, they have not read it.
		return returned("A message arrived in the conversation after you looked at it, so nothing was sent. Read it and decide again.")
	case !a.sends() && newer:
		return returned("A new message arrived in the conversation after the draft was approved, so " + left + ". Read it and decide again.")
	}

	text := a.payload.Draft
	if a.edited != "" {
		text = a.edited
		update := by
		update.Type, update.TargetID = "gmail.update_draft", a.threadID
		update.Summary = "Updated the Gmail draft with the text approved in " + a.reviewID + "."
		if update.Key, err = rules.Key("update_draft", map[string]string{"firm": a.firm.ID, "approval": a.id}); err != nil {
			return err
		}
		// Reading the records took time. The hours are checked right before the write.
		if err := w.open(a); err != nil {
			return err
		}
		// No find: writing the same text again changes nothing.
		if _, _, err := ledger.Do(ctx, w.Pool, a.firm.ID, update, nil, func(ctx context.Context) (string, error) {
			draft, err := client.UpdateDraft(ctx, a.payload.GmailDraftID, *replyTo, a.payload.DraftTo, a.payload.DraftCc, a.edited)
			if errors.Is(err, gmail.ErrNotFound) {
				return "", superseded("The draft is no longer in Gmail: it was sent or deleted.")
			}
			return draft.ID, err
		}); err != nil {
			return err
		}
	}
	if !a.sends() {
		return w.complete(ctx, a, nil)
	}

	if err := w.open(a); err != nil {
		return err
	}
	sending.DraftID, sending.Body = a.payload.GmailDraftID, text
	_, _, err = drafts.Send(ctx, w.Pool, client, a.firm.ID, sending)
	switch {
	case errors.Is(err, drafts.ErrNotOurs):
		return superseded("The draft was changed, sent or deleted in Gmail after it was approved, so nothing was sent.")
	case errors.Is(err, drafts.ErrSentElsewhere):
		return superseded("This email was already answered from another mailbox of the firm, so nothing was sent.")
	case errors.Is(err, drafts.ErrSwitchedOff):
		return returned("Automatic sending was switched off after this was approved, so nothing was sent. Send the draft from Gmail, or decide again.")
	case errors.Is(err, drafts.ErrClosed):
		if wait := w.open(a); wait != nil {
			return wait
		}
		return err
	case err != nil:
		return err
	}
	return w.complete(ctx, a, nil)
}

// sameRecipients compares two lists of recipients as sets of addresses.
func sameRecipients(a, b []core.Address) bool {
	set := func(list []core.Address) []string {
		var out []string
		for _, x := range list {
			out = append(out, strings.ToLower(strings.TrimSpace(x.Email)))
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return slices.Equal(set(a), set(b))
}

func (w *worker) deleteDraft(ctx context.Context, a approval) error {
	client, err := w.Connectors.Gmail(ctx, a.firm.ID, a.mailboxID)
	if err != nil {
		return err
	}
	// A person's own work in Gmail is never removed either. The draft must still read as
	// this item showed it.
	thread, err := client.Thread(ctx, a.threadID)
	if err != nil && !errors.Is(err, gmail.ErrNotFound) {
		return err
	}
	count, ours := 0, false
	for _, m := range thread.Messages {
		if m.IsDraft {
			count++
			ours = ours || sameWords(m.Body, a.payload.Draft)
		}
	}
	switch {
	case count == 0: // sent or deleted already, or the conversation is gone: nothing is left to remove
		return w.complete(ctx, a, nil)
	case !ours:
		return superseded("The draft was changed in Gmail after this item was raised, so it was left in place.")
	}
	key, err := rules.Key("delete_draft", map[string]string{"firm": a.firm.ID, "draft": a.payload.GmailDraftID})
	if err != nil {
		return err
	}
	return w.act(ctx, a, ledger.Action{
		Key: key, Type: "gmail.delete_draft", TargetID: a.payload.GmailDraftID,
		Summary: "Removed the Gmail draft rejected in " + a.reviewID + ".",
	}, nil, func(ctx context.Context) (string, error) {
		return a.payload.GmailDraftID, client.DeleteDraft(ctx, a.payload.GmailDraftID)
	})
}

func (w *worker) match(ctx context.Context, a approval) error {
	i := slices.IndexFunc(a.payload.Candidates, func(c core.ReviewCandidate) bool { return c.ID == a.candidateID })
	if i < 0 {
		return errors.New("review: the chosen candidate is not on the item")
	}
	return w.complete(ctx, a, func(tx pgx.Tx) error {
		if w.OnMatchChosen == nil {
			return nil
		}
		return w.OnMatchChosen(ctx, tx, Match{
			FirmID: a.firm.ID, ReviewID: a.reviewID, EmailMessageID: a.emailID, IntegrationID: a.mailboxID,
			ThreadID: a.threadID, Candidate: a.payload.Candidates[i], ChosenBy: a.user,
		})
	})
}

// complete marks the approval as finished with and runs also in the same transaction. When
// another run got there first, it does nothing.
func (w *worker) complete(ctx context.Context, a approval, also func(tx pgx.Tx) error) error {
	err := db.WithFirm(ctx, w.Pool, a.firm.ID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "update approvals set completed_at = $2 where id = $1 and completed_at is null", a.id, w.Clock.Now())
		if err != nil || tag.RowsAffected() == 0 || also == nil {
			return err
		}
		return also(tx)
	})
	if err != nil {
		return fmt.Errorf("review: closing the approval: %w", err)
	}
	return nil
}

// close marks the item superseded: what was approved no longer makes sense.
func (w *worker) close(ctx context.Context, a approval, reason string) error {
	return w.complete(ctx, a, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "update review_items set status = 'superseded', reason = $2 || ' ' || reason where id = $1",
			a.itemID, reason); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{
			Type: "approval.superseded", ResourceType: "review_item", ResourceID: a.reviewID, Summary: reason,
		})
	})
}

// giveBack puts the item back in the queue for another decision. If the same problem was queued
// again meanwhile, that newer item takes its place.
func (w *worker) giveBack(ctx context.Context, a approval, reason string) error {
	return w.complete(ctx, a, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			update review_items i set status = 'pending', decided_at = null, decided_by = null, reason = $2 || ' ' || reason
			where id = $1 and not exists (select from review_items o
				where o.dedupe_key = i.dedupe_key and o.status = 'pending' and o.id <> i.id)`, a.itemID, reason)
		if err != nil {
			return err
		}
		replaced := err == nil && tag.RowsAffected() == 0
		if replaced {
			_, err = tx.Exec(ctx, "update review_items set status = 'superseded' where id = $1", a.itemID)
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{
			Type: "approval.returned", ResourceType: "review_item", ResourceID: a.reviewID, Summary: reason,
			Metadata: map[string]any{"replaced_by_newer_item": replaced},
		})
	})
}

// sameWords compares two texts without regard to spacing, which Gmail may change.
func sameWords(a, b string) bool {
	return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
}
