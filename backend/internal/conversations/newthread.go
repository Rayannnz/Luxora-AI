package conversations

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/audit"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/ledger"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// One new conversation for a matter (PRD FR-17). A person picks conversations of a matter and
// the people in them. Two jobs follow from that, and the sweep watches the result:
//
//	conversation_context     asks the firm's AI what the picked conversations say. The answer
//	                         is for the firm's own staff and stays in the product.
//	conversation_new_thread  creates the draft of the one new email in Gmail, once, inside
//	                         business hours, with the files a person attached. A person reads
//	                         it there and sends it.
//
// Nothing here sends. The draft answers no message, so drafts.Send would refuse it anyway.

// ContextArgs asks for the context of conversations of a matter.
type ContextArgs struct {
	FirmID   string `json:"firm_id"`
	MatterID string `json:"matter_id"` // ours
	// Conversations are our ids of the conversations this request is about, as they were saved
	// with the matter. A job works and saves only while the matter still asks for exactly
	// these. Without that, the answer to an earlier request, written from conversations of two
	// mailboxes, could be saved under a later request for one of them, and be shown to a person
	// who may see only that one (DECISIONS 15.7).
	Conversations []string `json:"conversations"`
}

func (ContextArgs) Kind() string { return "conversation_context" }

func (ContextArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: queue.AI, MaxAttempts: 3}
}

// NewThreadArgs asks for the draft of the new conversation saved with the matter.
type NewThreadArgs struct {
	FirmID   string `json:"firm_id"`
	MatterID string `json:"matter_id"` // ours
}

func (NewThreadArgs) Kind() string { return "conversation_new_thread" }

func (NewThreadArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 5} }

// errNotWanted means the request ended, or was replaced by another, while its job was at work.
var errNotWanted = errors.New("conversations: the new conversation is no longer asked for")

var errNoSlot = errors.New("conversations: the firm's AI is busy")

// slotWait is how long a job waits for the firm's AI to be free.
const slotWait = 30 * time.Second

type contextWorker struct {
	river.WorkerDefaults[ContextArgs]
	Deps
}

// Timeout: a slow local model may need many minutes for one answer.
func (w *contextWorker) Timeout(*river.Job[ContextArgs]) time.Duration { return 40 * time.Minute }

func (w *contextWorker) Work(ctx context.Context, job *river.Job[ContextArgs]) error {
	err := w.write(ctx, job.Args)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errNoSlot):
		return river.JobSnooze(slotWait)
	}
	problem := "The context could not be written just now. Ask for it again."
	permanent := true
	switch {
	case errors.Is(err, ai.ErrNotConfigured):
		problem = "The firm's AI provider is not set up, so no context was written. An administrator can set it up in Settings."
	case errors.Is(err, ai.ErrNeedsPerson):
		problem = "The AI could not write the context: " + ai.WhyNeedsPerson(err) + "."
	case errors.Is(err, errNothingToRead):
		problem = "No email of these conversations could be read reliably, so no context was written. Read them below."
	default:
		permanent = false
	}
	if !permanent && job.Attempt < job.MaxAttempts {
		return err
	}
	w.Log.Warn("the context of a matter's conversations was not written", "firm_id", job.Args.FirmID, "matter_id", job.Args.MatterID, "error", err.Error())
	// Not left among the failed jobs: the matter's page says what happened, and a person can ask again.
	// Only this request is marked: a later one for other conversations has a job of its own.
	return db.WithFirm(ctx, w.Pool, job.Args.FirmID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `update matter_conversations set context_state = 'failed', context_problem = $2, updated_at = now()
			where matter_id = $1 and context_state = 'writing' and context_threads = $3`, job.Args.MatterID, problem, asked(job.Args))
		return err
	})
}

var errNothingToRead = errors.New("conversations: no email could be relied on")

// asked is the request's conversations as the database compares them: never null.
func asked(args ContextArgs) []string { return append([]string{}, args.Conversations...) }

func (w *contextWorker) write(ctx context.Context, args ContextArgs) error {
	type place struct{ MailboxID, ThreadID string }
	var places []place
	var matter core.Matter
	var addresses []string
	writing := false
	err := db.WithFirm(ctx, w.Pool, args.FirmID, func(tx pgx.Tx) error {
		var ids []string
		err := tx.QueryRow(ctx, `select c.context_state = 'writing', c.context_threads, m.display_reference, m.description
			from matter_conversations c join matters m on m.id = c.matter_id where c.matter_id = $1`, args.MatterID).
			Scan(&writing, &ids, &matter.DisplayNumber, &matter.Description)
		// Not asked for any more, or asked again for other conversations: that request has a
		// job of its own, and this one has nothing to do.
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (!writing || !slices.Equal(ids, args.Conversations)) {
			writing = false
			return nil
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `select integration_id::text, provider_thread_id from matter_threads
			where matter_id = $1 and state = 'linked' and id::text = any($2) order by first_message_at nulls last, id`, args.MatterID, ids)
		if err != nil {
			return err
		}
		if places, err = pgx.CollectRows(rows, pgx.RowToStructByPos[place]); err != nil {
			return err
		}
		addresses, err = store.FirmAddresses(ctx, tx)
		return err
	})
	if err != nil || !writing {
		return err
	}

	in := ai.ContextInput{Matter: matter}
	leftOut := 0
	for i, p := range places {
		mailbox, err := w.Connectors.Gmail(ctx, args.FirmID, p.MailboxID)
		if err != nil {
			return err
		}
		thread, err := mailbox.Thread(ctx, p.ThreadID)
		if errors.Is(err, gmail.ErrNotFound) {
			continue // deleted in Gmail since
		}
		if err != nil {
			return err
		}
		for _, m := range thread.Messages {
			fromFirm := rules.SentByFirm(m, addresses)
			switch {
			case m.IsDraft:
			case !fromFirm && (!m.SenderAuthenticated || m.BodyUncertain):
				// The model never reads what a person may not have seen, or what may not be
				// from whom it says (rules, "Which messages can be relied on").
				leftOut++
			default:
				// Gmail's ids are unique only within one mailbox. Without the conversation's number, an
				// outside email could share its id with one of the firm's and be shown to the model as the firm's.
				m.ID = fmt.Sprintf("%d-%s", i+1, m.ID)
				in.Messages = append(in.Messages, m)
				if fromFirm {
					in.FirmMessageIDs = append(in.FirmMessageIDs, m.ID)
				}
			}
		}
	}
	if len(in.Messages) == 0 {
		return errNothingToRead
	}
	slices.SortStableFunc(in.Messages, func(a, b core.Message) int { return a.SentAt.Compare(b.SentAt) })

	client, settings, err := w.Connectors.AI(ctx, args.FirmID)
	if err != nil {
		return err
	}
	slot, ok, err := ai.AcquireSlot(ctx, w.Pool, args.FirmID, settings)
	if err != nil {
		return err
	}
	if !ok {
		return errNoSlot
	}
	result, attempts, err := ai.SummariseConversations(ctx, client, settings.ContextTokens, in)
	if releaseErr := slot.Release(ctx); releaseErr != nil {
		w.Log.Warn("conversations: a slot was not released and will expire", "firm_id", args.FirmID, "error", releaseErr.Error())
	}
	note := ""
	if leftOut > 0 {
		note = fmt.Sprintf("%s could not be relied on and %s left out. Read %s below.", count(leftOut, "email"),
			map[bool]string{true: "was", false: "were"}[leftOut == 1], map[bool]string{true: "it", false: "them"}[leftOut == 1])
	}
	// A call that failed is recorded too.
	saveErr := db.WithFirm(ctx, w.Pool, args.FirmID, func(tx pgx.Tx) error {
		if err := ai.RecordCalls(ctx, tx, settings, attempts, ""); err != nil || result.Summary == "" {
			return err
		}
		// The model may have taken minutes. Saved only when the matter still asks for exactly the
		// conversations this text was written from: otherwise it is thrown away.
		_, err := tx.Exec(ctx, `update matter_conversations
			set context_state = 'ready', context_text = $2, context_open = $3, context_model = $4, context_problem = $5, updated_at = now()
			where matter_id = $1 and context_state = 'writing' and context_threads = $6`,
			args.MatterID, result.Summary, append([]string{}, result.OpenPoints...), settings.Model, note, asked(args))
		return err
	})
	return errors.Join(err, saveErr)
}

func count(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

type newThreadWorker struct {
	river.WorkerDefaults[NewThreadArgs]
	Deps
}

func (w *newThreadWorker) Work(ctx context.Context, job *river.Job[NewThreadArgs]) error {
	problem, err := w.draft(ctx, job.Args)
	var snooze *river.JobSnoozeError
	switch {
	case errors.As(err, &snooze):
		return err
	case errors.Is(err, ledger.ErrInProgress):
		return river.JobSnooze(15 * time.Second)
	case errors.Is(err, errNotWanted):
		return nil // a request that replaced it has a job of its own
	case err != nil && problem == "" && job.Attempt < job.MaxAttempts:
		return err
	case err == nil && problem == "":
		return nil
	}
	if problem == "" {
		problem = "The draft could not be created in Gmail just now. Ask for the new conversation again."
	}
	if err != nil {
		w.Log.Warn("the draft of a new conversation was not created", "firm_id", job.Args.FirmID, "matter_id", job.Args.MatterID, "error", err.Error())
	}
	// Written down even when the job's time ran out, as a slow upload of large files can make it:
	// the request, and its files with it, would otherwise wait for ever.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	// Not left among the failed jobs: the matter is open again and its page says why.
	return db.WithFirm(ctx, w.Pool, job.Args.FirmID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `update matter_conversations set status = 'open', new_problem = $2, new_text = '', updated_at = now()
			where matter_id = $1 and status = 'consolidation_requested' and new_draft_id is null`, job.Args.MatterID, problem)
		return err
	})
}

// draft creates the draft that a person asked for. problem is a sentence for that person when
// it cannot be created at all; err alone means: try again.
func (w *newThreadWorker) draft(ctx context.Context, args NewThreadArgs) (problem string, err error) {
	var (
		firm                  core.Firm
		wanted                bool
		mailboxID, mailboxWas string
		subject, text, number string
		to, cc                []string
		requested             time.Time
		by                    core.User
	)
	err = db.WithFirm(ctx, w.Pool, args.FirmID, func(tx pgx.Tx) error {
		if firm, err = db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
			select coalesce(c.new_mailbox_id::text, ''), coalesce(i.name, ''), c.new_subject, c.new_text, c.new_to, c.new_cc,
			       c.new_requested_at, coalesce(u.id::text, ''), coalesce(u.name, ''), m.display_reference
			from matter_conversations c
			join matters m on m.id = c.matter_id
			left join integrations i on i.id = c.new_mailbox_id
			left join users u on u.id = c.new_requested_by
			where c.matter_id = $1 and c.status = 'consolidation_requested' and c.new_draft_id is null and c.new_requested_at is not null`,
			args.MatterID).Scan(&mailboxID, &mailboxWas, &subject, &text, &to, &cc, &requested, &by.ID, &by.Name, &number)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // drafted already, or no longer asked for
		}
		wanted = err == nil
		return err
	})
	if err != nil || !wanted {
		return "", err
	}
	if mailboxID == "" {
		return "The mailbox was removed, so no new conversation was drafted.", nil
	}

	// PRD FR-10: nothing is written outside the firm's hours.
	hours, err := rules.NewBusinessHours(firm)
	if err != nil {
		return "The firm's business hours are not set, so no new conversation was drafted. An administrator can set them in Settings.", nil
	}
	if now := w.Clock.Now(); !hours.IsOpen(now) {
		return "", river.JobSnooze(hours.NextOpening(now).Sub(now))
	}
	body, err := rules.NewConversationEmail(firm, text)
	if err != nil {
		return "The firm has no sign-off line, so no new conversation was drafted. An administrator can set it in Settings.", nil
	}
	mailbox, err := w.Connectors.Gmail(ctx, args.FirmID, mailboxID)
	if errors.Is(err, gmail.ErrNeedsReconnect) || errors.Is(err, connect.ErrNotConnected) {
		return "The mailbox " + mailboxWas + " is not connected, so no new conversation was drafted. An administrator can connect it on the Connections page.", nil
	}
	if err != nil {
		return "", err
	}
	// The label goes on the email once it is sent: Gmail takes no label on a draft. A mailbox
	// without the label gets no draft, as everywhere (PRD FR-08).
	if _, found, err := mailbox.FindLabel(ctx, core.LabelEmailReplies); err != nil {
		return "", err
	} else if !found {
		return fmt.Sprintf("The label %q does not exist in the mailbox %s, so no new conversation was drafted. Create the label on the Connections page.",
			core.LabelEmailReplies, mailboxWas), nil
	}

	key, err := rules.NewConversationKey(args.FirmID, args.MatterID, requested)
	if err != nil {
		return "", err
	}
	people := func(list []string) []core.Address {
		out := make([]core.Address, len(list))
		for i, email := range list {
			out[i] = core.Address{Email: email}
		}
		return out
	}
	// ponytail: Gmail cannot be asked whether this draft exists, so there is no find. A worker
	// that dies between Gmail's answer and the ledger's record leaves a second draft at the next
	// attempt. A person sees both in Gmail and sends one; nothing is sent by the system.
	refused := false // by Gmail, with files
	reference, _, err := ledger.Do(ctx, w.Pool, args.FirmID, ledger.Action{
		Key: key, Type: "gmail.create_draft", TargetID: mailboxID, ActorID: by.ID, ActorName: by.Name,
		Summary: fmt.Sprintf("Drafted one new conversation for matter %s in the mailbox %s, to %s. Nothing was sent.",
			number, mailboxWas, count(len(to)+len(cc), "recipient")),
	}, nil, func(ctx context.Context) (string, error) {
		// The files are read only now, because they are large, and only for the request that this
		// draft is written for: without this look, a request that ended a moment ago would be
		// drafted without its files, or with those of the next one.
		var files []gmail.File
		err := db.WithFirm(ctx, w.Pool, args.FirmID, func(tx pgx.Tx) error {
			var stands bool
			err := tx.QueryRow(ctx, `select exists (select from matter_conversations where matter_id = $1
				and status = 'consolidation_requested' and new_draft_id is null and new_requested_at = $2)`, args.MatterID, requested).Scan(&stands)
			if err != nil {
				return err
			}
			if !stands {
				return errNotWanted
			}
			files, err = loadFiles(ctx, tx, w.Box, args.FirmID, args.MatterID)
			return err
		})
		if err != nil {
			return "", err
		}
		draft, err := mailbox.CreateDraft(ctx, people(to), people(cc), subject, body, files...)
		refused = len(files) > 0 && errors.Is(err, gmail.ErrRefused)
		return draft.ID + " " + draft.ThreadID, err
	})
	if refused {
		return "Gmail refused the draft with these files. It takes no programs, for example, and no archives that hold them. Ask for the new conversation again without such a file.", err
	}
	if err != nil {
		return "", err
	}
	draftID, threadID, _ := strings.Cut(reference, " ")
	return "", db.WithFirm(ctx, w.Pool, args.FirmID, func(tx pgx.Tx) error {
		// From here on the draft in Gmail is the email, and a person may change it there. The
		// files that waited for it go with this update (migration 0870).
		_, err := tx.Exec(ctx, `update matter_conversations set new_draft_id = $2, new_thread_id = $3, new_text = '', new_problem = '', updated_at = now()
			where matter_id = $1 and status = 'consolidation_requested' and new_requested_at = $4`, args.MatterID, draftID, threadID, requested)
		return err
	})
}

// watch looks at the drafts of new conversations that wait in Gmail. A draft that a person sent
// makes the new conversation the matter's, with the label on the sent email. A draft that a
// person deleted ends the request.
func (w *sweepWorker) watch(ctx context.Context, firmID string) error {
	type waiting struct{ MatterID, MailboxID, DraftID, ThreadID, Number string }
	var todo []waiting
	var firm core.Firm
	err := db.WithFirm(ctx, w.Pool, firmID, func(tx pgx.Tx) (err error) {
		if firm, err = db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			select c.matter_id::text, c.new_mailbox_id::text, c.new_draft_id, c.new_thread_id, m.display_reference
			from matter_conversations c
			join matters m on m.id = c.matter_id
			join integrations i on i.id = c.new_mailbox_id
			where c.status = 'consolidation_requested' and c.new_draft_id is not null and i.status = 'connected'
			order by c.new_requested_at limit $1`, perSweep)
		if err != nil {
			return err
		}
		todo, err = pgx.CollectRows(rows, pgx.RowToStructByPos[waiting])
		return err
	})
	if err != nil || len(todo) == 0 {
		return err
	}
	var problems []error
	for _, t := range todo {
		if err := w.settle(ctx, firm, t.MatterID, t.MailboxID, t.DraftID, t.ThreadID, t.Number); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func (w *sweepWorker) settle(ctx context.Context, firm core.Firm, matterID, mailboxID, draftID, threadID, number string) error {
	mailbox, err := w.Connectors.Gmail(ctx, firm.ID, mailboxID)
	if err != nil {
		return err
	}
	// The draft is still there: it waits for a person. Its conversation is asked for by the
	// draft's own id, in case Gmail gave it another one when a person changed the draft.
	draft, err := mailbox.Draft(ctx, draftID)
	if err == nil {
		if draft.ThreadID == "" || draft.ThreadID == threadID {
			return nil
		}
		return db.WithFirm(ctx, w.Pool, firm.ID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "update matter_conversations set new_thread_id = $2 where matter_id = $1 and new_draft_id = $3", matterID, draft.ThreadID, draftID)
			return err
		})
	}
	if !errors.Is(err, gmail.ErrNotFound) {
		return err
	}
	// The draft is gone: a person sent it or deleted it. Sent mail stays in its conversation.
	// ponytail: a draft that was changed and sent within one sweep (two minutes) may be in a
	// conversation we never heard of, and then counts as deleted. Nothing is lost: the mailbox
	// check still notes the sent email under its matter. Follow Gmail's history for the draft if
	// that happens in practice.
	thread, err := mailbox.Thread(ctx, threadID)
	if err != nil && !errors.Is(err, gmail.ErrNotFound) {
		return err
	}
	sent := slices.IndexFunc(thread.Messages, func(m core.Message) bool { return !m.IsDraft && slices.Contains(m.LabelIDs, "SENT") })
	if sent < 0 {
		// A person decided against it in Gmail. The matter stays looked at (they chose).
		return db.WithFirm(ctx, w.Pool, firm.ID, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `update matter_conversations
				set status = 'reviewed', new_draft_id = null, new_thread_id = null, updated_at = now(),
				    new_problem = 'The draft was deleted in Gmail, so no new conversation was started.'
				where matter_id = $1 and status = 'consolidation_requested'`, matterID)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			return audit.Record(ctx, tx, audit.Event{Type: "conversation.draft_deleted", ResourceType: "matter", ResourceID: matterID,
				Summary: fmt.Sprintf("The draft of the new conversation for matter %s was deleted in Gmail. No new conversation was started.", number)})
		})
	}

	// The label is a write to Gmail, so it waits for the firm's hours (PRD FR-10). The email
	// itself was sent by a person, whenever they chose.
	hours, err := rules.NewBusinessHours(firm)
	if err != nil || !hours.IsOpen(w.Clock.Now()) {
		return nil
	}
	message := thread.Messages[sent]
	if labelID, found, err := mailbox.FindLabel(ctx, core.LabelEmailReplies); err != nil {
		return err
	} else if found {
		key, err := rules.LabelKey(firm.ID, message.ID, core.LabelEmailReplies)
		if err != nil {
			return err
		}
		_, _, err = ledger.Do(ctx, w.Pool, firm.ID, ledger.Action{Key: key, Type: "gmail.add_label", TargetID: message.ID,
			Summary: fmt.Sprintf("Applied the Gmail label %s to the new conversation of matter %s.", core.LabelEmailReplies, number)},
			nil, func(ctx context.Context) (string, error) { return labelID, mailbox.AddLabel(ctx, message.ID, labelID) })
		if err != nil {
			return err
		}
	}
	return db.WithFirm(ctx, w.Pool, firm.ID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update matter_conversations set status = 'consolidation_completed', updated_at = now()
			where matter_id = $1 and status = 'consolidation_requested'`, matterID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		// A person asked for it for this matter: the new conversation is the matter's.
		if err := store.LinkThread(ctx, tx, store.ThreadLink{IntegrationID: mailboxID, ThreadID: threadID, MatterID: matterID,
			Method: rules.MatchNewConversation, Confidence: 1, ByPerson: true}); err != nil {
			return err
		}
		if err := note(ctx, tx, mailboxID, thread); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "conversation.started", ResourceType: "matter", ResourceID: matterID,
			Summary: fmt.Sprintf("The new conversation for matter %s was sent from Gmail by a person.", number)})
	})
}
