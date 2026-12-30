package replies

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// ponytail: a fixed line below which a person is asked to check the draft first. Make it a firm
// setting, like the matching threshold, once the pilot shows what the numbers mean.
const minConfidence = 0.7

// reply is everything the job knows about one incoming message.
type reply struct {
	Deps
	firm     core.Firm
	id       string // ours
	finished bool

	mailboxID, messageID, threadID string // messageID and threadID are Gmail's
	// sending is what the administrator lets the system send from the mailbox the email arrived in.
	sending store.Sending
	sender  string

	addresses     []string // the firm's own
	instructions  ai.Instructions
	matters       []store.KnownMatter
	threadMatters map[string]string
	// followUpMatter is the matter the firm follows up on in this conversation, if the
	// follow-up monitor knows one (store.FollowUpMatter).
	followUpMatter string
	chosen         *store.EmailMatch // set when a person chose the matter
	draftKey       string
	drafted        bool // an earlier run made the draft and died before it could finish
	// own are Gmail's ids of the messages in this conversation that the system sent itself:
	// reminders and answers.
	own []string
}

func (w *worker) load(ctx context.Context, args Args) (*reply, error) {
	r := &reply{Deps: w.Deps, id: args.EmailMessageID}
	return r, w.inFirm(ctx, args.FirmID, func(tx pgx.Tx) (err error) {
		var status string
		err = tx.QueryRow(ctx, `
			select processing_status, integration_id::text, provider_message_id, provider_thread_id, sender
			from email_messages where id = $1`, r.id).Scan(&status, &r.mailboxID, &r.messageID, &r.threadID, &r.sender)
		if errors.Is(err, pgx.ErrNoRows) {
			r.finished = true // the mailbox was removed, and its messages with it
			return nil
		}
		if r.finished = !unfinished(status); err != nil || r.finished {
			return err
		}
		if r.firm, err = db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		if r.sending, err = store.MailboxSending(ctx, tx, r.mailboxID); err != nil {
			return err
		}
		if r.addresses, err = store.FirmAddresses(ctx, tx); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, "select version, body from instruction_versions where active").
			Scan(&r.instructions.Version, &r.instructions.Text)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if r.matters, err = store.KnownMatters(ctx, tx); err != nil {
			return err
		}
		known, err := store.ThreadMatter(ctx, tx, r.mailboxID, r.threadID)
		if err != nil {
			return err
		}
		r.threadMatters = map[string]string{r.threadID: known}
		if r.followUpMatter, err = store.FollowUpMatter(ctx, tx, r.mailboxID, r.threadID); err != nil {
			return err
		}
		if m, found, err := store.ChosenMatch(ctx, tx, r.id); err != nil {
			return err
		} else if found {
			r.chosen = &m
		}
		// Our own id: Gmail's ids are unique only within one mailbox.
		if r.draftKey, err = rules.ReplyDraftKey(r.firm.ID, r.id); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `select exists (select from action_executions
			where idempotency_key = $1 and execution_status = 'succeeded')`, r.draftKey).Scan(&r.drafted); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `select provider_response_reference from action_executions
			where action_type in ($1, $2) and target_record_id = $3 and execution_status = 'succeeded'
			  and provider_response_reference is not null`, drafts.Reminder, drafts.Answer, r.threadID)
		if err != nil {
			return err
		}
		r.own, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
}

// open returns notYet when the firm is closed (PRD FR-10).
func (r *reply) open() error {
	hours, err := rules.NewBusinessHours(r.firm)
	if err != nil {
		return settingError("The firm's business hours or timezone are not valid. Correct them in Settings.")
	}
	if now := r.Clock.Now(); !hours.IsOpen(now) {
		return notYet(hours.NextOpening(now).Sub(now))
	}
	return nil
}

// process is Workflow A. An error means the message could not be handled now; everything that
// has a result, a person's work included, is an outcome.
func (r *reply) process(ctx context.Context) (outcome, error) {
	if err := r.open(); err != nil {
		return outcome{}, err
	}
	if len(r.addresses) == 0 {
		return outcome{}, settingError("The firm's own email addresses are not set up.")
	}
	mailbox, err := r.Connectors.Gmail(ctx, r.firm.ID, r.mailboxID)
	if err != nil {
		return outcome{}, &toolError{"Gmail", err}
	}
	thread, err := r.read(ctx, mailbox)
	if errors.Is(err, gmail.ErrNotFound) {
		return skipped("An incoming email was no longer in the mailbox, so nothing was done."), nil
	} else if err != nil {
		return outcome{}, err
	}
	// First of all: an answer that Gmail sent without our hearing of it is put on record.
	if done, err := r.settle(ctx, mailbox, thread); err != nil || done != nil {
		return value(done), err
	}
	incoming, stale := r.current(thread)
	if stale != "" {
		return skipped(stale), nil
	}

	f, done, err := r.match(thread, incoming)
	if err != nil || done != nil {
		return value(done), err
	}
	reason, err := r.unreliable(thread, incoming)
	if err != nil {
		return outcome{}, err
	}
	if reason != "" {
		out := r.byHand(f, "An email needs an answer by hand", reason)
		if r.chosen == nil {
			out.match = nil // nothing is learned from a message that cannot be relied on
		}
		return out, nil
	}
	if done, err := r.reread(ctx, f); err != nil || done != nil {
		return value(done), err
	}
	return r.answer(ctx, mailbox, thread, incoming, f)
}

func value(o *outcome) outcome {
	if o == nil {
		return outcome{}
	}
	return *o
}

// read returns the conversation as it is now, without what Gmail or a person put in spam or trash.
func (r *reply) read(ctx context.Context, mailbox gmail.Client) (core.Thread, error) {
	thread, err := mailbox.Thread(ctx, r.threadID)
	if err != nil {
		return thread, &toolError{"Gmail", err}
	}
	thread.Messages = slices.DeleteFunc(thread.Messages, func(m core.Message) bool {
		return !rules.SentByFirm(m, r.addresses) && (slices.Contains(m.LabelIDs, "SPAM") || slices.Contains(m.LabelIDs, "TRASH"))
	})
	return thread, nil
}

// current finds the message in its conversation. stale says why it needs no answer any more
// (Workflow B, step 5), and is empty when it does.
func (r *reply) current(thread core.Thread) (incoming core.Message, stale string) {
	at := slices.IndexFunc(thread.Messages, func(m core.Message) bool { return m.ID == r.messageID && !m.IsDraft })
	if at < 0 {
		return incoming, "An incoming email was no longer in the mailbox, so nothing was done."
	}
	incoming = thread.Messages[at]
	if rules.SentByFirm(incoming, r.addresses) {
		return incoming, "An email was sent by the firm itself, so it needs no answer."
	}
	for _, m := range thread.Messages[at+1:] {
		switch {
		case rules.SentOutsideByFirm(m, r.addresses):
			// What the system sent itself answers one email: the one it replies to. Its answer
			// to another email, or its reminder, says nothing about this one, which nobody
			// has read yet.
			if slices.Contains(r.own, m.ID) && lastReference(m) != incoming.MessageIDHeader {
				continue
			}
			return incoming, "Someone at the firm had already answered an email, so nothing was done."
		case !m.IsDraft && !rules.SentByFirm(m, r.addresses):
			stale = "A newer email arrived in the conversation and is handled instead of this one."
		}
	}
	return incoming, stale
}

// unanswered lists the outside messages since the firm last wrote to someone outside.
func (r *reply) unanswered(thread core.Thread) []core.Message {
	var out []core.Message
	for _, m := range thread.Messages {
		switch {
		case rules.SentOutsideByFirm(m, r.addresses):
			if slices.Contains(r.own, m.ID) { // the system's own message answers one email only
				out = slices.DeleteFunc(out, func(x core.Message) bool { return x.MessageIDHeader == lastReference(m) })
				continue
			}
			out = nil
		case !m.IsDraft && !rules.SentByFirm(m, r.addresses):
			out = append(out, m)
		}
	}
	return out
}

func reliable(m core.Message) bool { return m.SenderAuthenticated && !m.BodyUncertain }

func lastReference(m core.Message) string {
	if len(m.References) == 0 {
		return ""
	}
	return m.References[len(m.References)-1]
}

// unreliable says why this message may not be answered automatically, or "". DecideMatch does
// not cover this for a conversation that already has a matter, or when a person chose one.
func (r *reply) unreliable(thread core.Thread, incoming core.Message) (string, error) {
	switch {
	case !incoming.SenderAuthenticated:
		return "The sender of this email could not be verified, so no answer was drafted. Check who wrote it.", nil
	case incoming.BodyUncertain:
		return "The text of this email could not be read reliably, so no answer was drafted. Read it in Gmail.", nil
	case slices.ContainsFunc(r.unanswered(thread), func(m core.Message) bool { return !reliable(m) }):
		return "Another unanswered email in the conversation could not be verified, so no answer was drafted. Check the conversation.", nil
	}
	if slices.ContainsFunc(thread.Messages, func(m core.Message) bool { return rules.SentOutsideByFirm(m, r.addresses) }) {
		// This finds a message anywhere in the conversation that only claims to be the firm's.
		_, err := rules.FindResponse(thread, rules.Person{}, r.addresses)
		var review *rules.ReviewError
		if errors.As(err, &review) {
			return review.Reason + " No answer was drafted.", nil
		}
		return "", err
	}
	return "", nil
}

// answer has the reply written and creates the draft (Workflow A, steps 9 to 11).
func (r *reply) answer(ctx context.Context, mailbox gmail.Client, thread core.Thread, incoming core.Message, f *found) (outcome, error) {
	if strings.TrimSpace(r.firm.SignOffLine) == "" {
		return outcome{}, settingError("The firm has no sign-off line, so no answer was drafted. Set it in Settings.")
	}
	salutation, known := r.greeting(f, incoming.From)
	if salutation == "" {
		return r.byHand(f, "An email needs an answer by hand", "The sender has no name to address them by, so no answer was drafted."), nil
	}

	var checks []string // why a person must look at the draft before it is used
	var written ai.ReplyResult
	sentences := "Thank you for your email."
	if !r.drafted { // otherwise drafts.Create only returns the draft that exists, and this text goes nowhere
		var notes []string
		var err error
		written, notes, err = r.askAI(ctx, thread, incoming, f)
		if errors.Is(err, ai.ErrNeedsPerson) {
			return r.byHand(f, "An email needs an answer by hand", "The AI gave no usable answer ("+ai.WhyNeedsPerson(err)+"), so nothing was drafted."), nil
		} else if err != nil {
			return outcome{}, err
		}
		if written.RequiresHumanReview || !written.EnoughContext {
			out := r.byHand(f, "An email needs an answer by hand",
				"The AI asked for a person, or could not write an answer from the conversation and the matter. Nothing was drafted.")
			r.fromAI(&out, written)
			return out, nil
		}
		sentences = written.Text
		checks = append(checks, notes...)
		if len(written.MissingOrConflicting) > 0 {
			checks = append(checks, "The AI noted missing or conflicting information.")
		}
		if written.Confidence < minConfidence {
			checks = append(checks, "The AI was not confident in the text.")
		}
		if !known {
			checks = append(checks, "The sender's address is not one that Clio holds for this matter.")
		}
		switch rules.MatterExclusion(r.firm, f.matter.Matter) {
		case rules.ExcludedClosed:
			checks = append(checks, "The matter is closed in Clio.")
		case rules.ExcludedDead:
			checks = append(checks, "The matter is marked dead in Clio.")
		}
	}
	body, err := rules.ComposeEmail(r.firm, salutation, sentences)
	if err != nil {
		return r.byHand(f, "An email needs an answer by hand", "The AI's text did not fit the firm's email format, so nothing was drafted."), nil
	}
	label, ok := rules.LabelFor(rules.DraftOrigin{IncomingEmail: true, ClioTask: f.task != nil})
	if !ok {
		return outcome{}, errors.New("replies: a reply has no label")
	}

	// The AI can take minutes. Look at the conversation and at the clock again before writing.
	fresh, err := r.read(ctx, mailbox)
	if err != nil {
		return outcome{}, err
	}
	if !slices.Equal(received(fresh), received(thread)) {
		return outcome{}, notYet(0) // something arrived, was sent or was removed: decide again
	}
	if err := r.open(); err != nil {
		return outcome{}, err
	}
	// Only to the sender: whoever else belongs on the answer is for staff to add. A copy to
	// everyone on the email could tell the other side something meant for one person.
	to := []core.Address{incoming.From}
	summary := "Drafted an answer to an incoming email in Gmail for a person to send."
	if r.sending.Answers {
		summary = "Drafted an answer to an incoming email in Gmail."
	}
	draft, already, err := drafts.Create(ctx, r.Pool, mailbox, r.firm.ID, drafts.Reply{
		Key: r.draftKey, ReplyTo: incoming, To: to, Body: body, Label: label, Summary: summary,
	})
	switch {
	case errors.Is(err, drafts.ErrCannotReply):
		return r.byHand(f, "An email needs an answer by hand",
			"Gmail cannot make a reply to this email, because of its headers or its sender's address."), nil
	case errors.Is(err, drafts.ErrLeftBehind):
		return r.byHand(f, "Delete a misplaced draft in Gmail",
			"Gmail put a reply draft outside its conversation and it could not be removed. Find it in Drafts and delete it."), nil
	case err != nil:
		return outcome{}, &toolError{"Gmail", err}
	}

	out := outcome{status: "processed", note: "Drafted an answer to an incoming email.", match: f.settled(r.id),
		detail: map[string]any{"draft": cmp.Or(draft.ID, draft.MessageID), "label": label}}
	if already {
		// An earlier run made this draft, and what the AI said about it then is lost.
		checks = []string{"The work on this draft was interrupted, so it is not known whether the AI had doubts about it."}
		if body, ok, err = r.existing(ctx, mailbox, incoming); err != nil {
			return outcome{}, err
		} else if !ok {
			return out, nil // sent or deleted by a person already
		}
	}
	if r.sending.Answers && draft.ID != "" {
		// An answer goes out by itself only when nothing speaks against it. Every doubt above
		// keeps it a draft, and so do these.
		held, err := r.held(ctx, mailbox, thread, incoming, f, sentences)
		if err != nil {
			return outcome{}, err
		}
		if checks = append(checks, held...); len(checks) == 0 {
			sent, err := r.send(ctx, mailbox, incoming, draft.ID, body, to, label)
			if err != nil {
				return outcome{}, err
			}
			if sent != "" {
				out.note, out.detail["sent"] = "Sent an answer to an incoming email.", sent
			}
		}
	}
	if len(checks) > 0 {
		kind := "draft_check"
		if draft.ID == "" || body == "" {
			kind = "manual" // without the draft's id the review screen could neither change nor remove it
		}
		out.review = r.about(f, r.item(kind, "draft", "Check an answer before it is used", strings.Join(checks, " ")))
		out.review.GmailLabel = label
		out.review.Payload.Draft, out.review.Payload.GmailDraftID = body, draft.ID
		out.review.Payload.ReplyToMessageID, out.review.Payload.DraftTo = incoming.ID, to
	}
	if !already {
		r.fromAI(&out, written)
	}
	return out, nil
}

// What keeps the system from sending many answers by itself in a short time, whatever the mail
// it receives looks like. Both are counted over the last 24 hours.
//
// ponytail: fixed numbers. Make them a firm's settings if one firm is held back by them.
const (
	maxAnswersPerSender = 3  // to one address
	maxAnswersPerFirm   = 50 // for the whole firm
	// answerWithin is how old an email may be for its answer to be sent by the system. An
	// answer to older mail, after a mailbox was away for a while, would surprise its reader.
	answerWithin = 48 * time.Hour
)

var (
	// moneyTalk are the words of payments and bank details. An answer about them is where a
	// wrong or forged word costs most, so a person sends it.
	moneyTalk = regexp.MustCompile(`(?i)\b(wire|wired|wiring|bank|account|routing|iban|swift|payment|payments)\b`)
	amount    = regexp.MustCompile(`(?i)[$€£]\s*\d|\b\d[\d,.]*\s*(dollars|usd)\b`)
	dates     = regexp.MustCompile(`\b\d{4}-\d{1,2}-\d{1,2}\b|\b\d{1,2}/\d{1,2}/\d{2,4}\b`)
)

// longNumber reports whether the text holds a number of seven digits or more, written with or
// without spaces, dashes, dots or brackets between them: a telephone or an account number.
// Dates are not such a number.
func longNumber(text string) bool {
	digits := 0
	for _, c := range dates.ReplaceAllString(text, " | ") {
		switch {
		case c >= '0' && c <= '9':
			if digits++; digits >= 7 {
				return true
			}
		case strings.ContainsRune(" -.()", c):
		default:
			digits = 0
		}
	}
	return false
}

// held says why an answer that passed every other check must still not be sent by the system
// itself (PRD FR-09). Each reason is a sentence that staff read on the review item, and the
// answer then waits there as a draft: a person who approves it sends it.
//
// These rules exist only for sending. They are about what a person would have noticed when
// reading the draft before pressing send: who wrote, about which matter, whether the email is
// what it seems, and what the answer says.
func (r *reply) held(ctx context.Context, mailbox gmail.Client, thread core.Thread, incoming core.Message, f *found, sentences string) ([]string, error) {
	var reasons []string
	hold := func(reason string) { reasons = append(reasons, reason) }

	// Two programs must not answer each other for ever.
	if incoming.Automatic {
		hold("The email looks automatic, such as an out-of-office answer or a mailing list, so the answer was not sent.")
	}
	// The sender's address alone says who wrote, not what about: one person can have several
	// matters, also ones this system does not know. What says more: a conversation the firm
	// tied to the matter, the matter's number, or the client's name in an email that somebody
	// else wrote. A client's own name under their own email says nothing.
	telling := []string{string(rules.MatchThreadMapping), string(rules.MatchMatterNumber)}
	fromClient := slices.ContainsFunc(f.matter.Contacts, func(c core.Contact) bool {
		return c.IsClient && strings.EqualFold(strings.TrimSpace(c.Email), strings.TrimSpace(incoming.From.Email))
	})
	if r.chosen == nil && !slices.Contains(telling, f.method) && !(f.clientNamed && !fromClient) {
		hold("The matter was found by the sender's address alone, so the answer was not sent.")
	}
	if aside := rules.MatterExclusion(r.firm, f.matter.Matter); aside == rules.ExcludedBankClosing || aside == rules.ExcludedUnclear || aside == rules.ExcludedNoMatter {
		hold("The matter is set aside in Clio as a bank closing, or its fields are not clear, so the answer was not sent.")
	}
	if r.Clock.Now().Sub(incoming.SentAt) > answerWithin {
		hold("The email is more than two days old, so the answer was not sent.")
	}
	if len(incoming.Attachments) > 0 {
		hold("The email has attachments, which nobody has opened, so the answer was not sent.")
	}
	if !slices.ContainsFunc(incoming.To, func(a core.Address) bool {
		return slices.ContainsFunc(r.addresses, func(own string) bool { return strings.EqualFold(strings.TrimSpace(own), strings.TrimSpace(a.Email)) })
	}) {
		hold("The email was not addressed to the firm itself, so the answer was not sent.")
	}
	// The matter's own number is no account number: an answer may quote it.
	said := sentences
	if number := strings.TrimSpace(f.matter.Matter.DisplayNumber); number != "" {
		said = strings.ReplaceAll(said, number, " ")
	}
	if moneyTalk.MatchString(incoming.Subject) || moneyTalk.MatchString(incoming.Body) || moneyTalk.MatchString(sentences) ||
		amount.MatchString(said) || longNumber(said) {
		hold("The email or the answer is about payments or bank details, or the answer holds an amount or a long number, so it was not sent.")
	}

	var sent []string
	var toSender, byFirm int
	var unsettled bool
	sender := strings.ToLower(strings.TrimSpace(incoming.From.Email))
	err := r.inFirm(ctx, r.firm.ID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `select provider_response_reference from action_executions
			where action_type = $1 and target_record_id = $2 and execution_status = 'succeeded'
			  and provider_response_reference is not null`, drafts.Answer, thread.ID)
		if err != nil {
			return err
		}
		if sent, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		// A sending for which Gmail was asked and whose outcome is not on record: the answer
		// may be in the conversation already.
		return tx.QueryRow(ctx, `select
				count(*) filter (where execution_status = 'succeeded' and sent_to = $2),
				count(*) filter (where execution_status = 'succeeded'),
				coalesce(bool_or(execution_status <> 'succeeded' and send_mark is not null and target_record_id = $3), false)
			from action_executions
			where action_type = $1 and coalesce(executed_at, started_at, created_at) > now() - interval '24 hours'`,
			drafts.Answer, sender, thread.ID).Scan(&toSender, &byFirm, &unsettled)
	})
	if err != nil {
		return nil, err
	}
	switch {
	case toSender >= maxAnswersPerSender:
		hold(fmt.Sprintf("The system has sent %d answers to this address in the last 24 hours, so this one was not sent.", toSender))
	case byFirm >= maxAnswersPerFirm:
		hold(fmt.Sprintf("The system has sent %d answers in the last 24 hours, which is its limit, so this one was not sent.", byFirm))
	}
	if unsettled {
		hold("An earlier answer in this conversation may have been sent, and that is not settled yet, so this one was not sent.")
	}

	location, err := r.firm.Location()
	if err != nil {
		return nil, settingError("The firm's business hours or timezone are not valid. Correct them in Settings.")
	}
	today := core.On(r.Clock.Now(), location)
	// The draft is in the conversation now, and reading it again shows what else came.
	fresh, err := r.read(ctx, mailbox)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(fresh.Messages, func(m core.Message) bool {
		return slices.Contains(sent, m.ID) && core.On(m.SentAt, location) == today
	}) {
		hold("The system already sent an answer in this conversation today, so this one was not sent.")
	}
	if !slices.Equal(received(fresh), received(thread)) {
		hold("A message arrived in the conversation while the answer was written, so it was not sent.")
	}
	return reasons, nil
}

// sentSummary is the audit log's sentence for an answer that the system sent. Which
// instructions and which model wrote the text is part of the record (PRD FR-06, FR-09).
func (r *reply) sentSummary() string {
	return fmt.Sprintf("Sent an answer to an incoming email from Gmail. Instructions version %d, model %s.",
		r.instructions.Version, oneLine(r.firm.AI.Model))
}

// send sends the answer that was just drafted (PRD FR-09). It returns the id of the sent
// message, or "" when it was not sent: a person got to the draft first, the firm closed or
// switched sending off meanwhile, or another mailbox of the firm had answered the same email.
// The draft then stays where it is.
func (r *reply) send(ctx context.Context, mailbox gmail.Client, incoming core.Message, draftID, body string, to []core.Address, label core.GmailLabel) (string, error) {
	if err := r.open(); err != nil {
		return "", err
	}
	key, err := rules.AnswerSendKey(r.firm.ID, incoming.MessageIDHeader)
	if err != nil {
		return "", err
	}
	sent, _, err := drafts.Send(ctx, r.Pool, mailbox, r.firm.ID, drafts.Sending{
		Type: drafts.Answer, Key: key, MailboxID: r.mailboxID, DraftID: draftID, ReplyTo: incoming, To: to, Body: body, Label: label,
		Summary: r.sentSummary(), Clock: r.Clock,
	})
	switch {
	case errors.Is(err, drafts.ErrNotOurs), errors.Is(err, drafts.ErrSwitchedOff), errors.Is(err, drafts.ErrClosed), errors.Is(err, drafts.ErrSentElsewhere):
		return "", nil
	case err != nil:
		return "", &toolError{"Gmail", err}
	}
	return sent, nil
}

// settle finishes the record of an answer to this email that Gmail sent without this system
// hearing of it, or that another mailbox of the firm sent (drafts.Confirm; nothing is sent
// here). It returns the outcome when the email has its answer.
func (r *reply) settle(ctx context.Context, mailbox gmail.Client, thread core.Thread) (*outcome, error) {
	at := slices.IndexFunc(thread.Messages, func(m core.Message) bool { return m.ID == r.messageID && !m.IsDraft })
	if at < 0 || thread.Messages[at].MessageIDHeader == "" {
		return nil, nil
	}
	key, err := rules.AnswerSendKey(r.firm.ID, thread.Messages[at].MessageIDHeader)
	if err != nil {
		return nil, err
	}
	sent, err := drafts.Confirm(ctx, r.Pool, mailbox, r.firm.ID, drafts.Sending{
		Type: drafts.Answer, Key: key, ReplyTo: core.Message{ThreadID: r.threadID}, Label: core.LabelEmailReplies, Summary: r.sentSummary(),
	})
	if errors.Is(err, drafts.ErrSentElsewhere) {
		return &outcome{status: "processed", note: "An answer to this email was already sent from another mailbox of the firm.", detail: map[string]any{}}, nil
	}
	if err != nil {
		return nil, &toolError{"Gmail", err}
	}
	if sent == "" {
		return nil, nil
	}
	if !slices.ContainsFunc(thread.Messages, func(m core.Message) bool { return m.ID == sent }) {
		return &outcome{status: "processed", note: "An answer to this email was already sent from another mailbox of the firm.", detail: map[string]any{"sent": sent}}, nil
	}
	r.own = append(r.own, sent)
	return &outcome{status: "processed", note: "Sent an answer to an incoming email.", detail: map[string]any{"sent": sent}}, nil
}

// received lists the messages that were really sent or received.
func received(thread core.Thread) []string {
	var ids []string
	for _, m := range thread.Messages {
		if !m.IsDraft {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// existing looks for the draft an earlier run made. ok is false when no draft answers the
// message any more. body is "" when several do, because then ours cannot be told apart.
func (r *reply) existing(ctx context.Context, mailbox gmail.Client, incoming core.Message) (body string, ok bool, err error) {
	thread, err := r.read(ctx, mailbox)
	if err != nil {
		return "", false, err
	}
	var bodies []string
	for _, m := range thread.Messages {
		if m.IsDraft && len(m.References) > 0 && m.References[len(m.References)-1] == incoming.MessageIDHeader {
			bodies = append(bodies, m.Body)
		}
	}
	if len(bodies) == 1 {
		return bodies[0], true, nil
	}
	return "", len(bodies) > 0, nil
}

// party reports whether a person wrote a message or received it.
func party(m core.Message, person core.Address) bool {
	same := func(a core.Address) bool {
		return strings.EqualFold(strings.TrimSpace(a.Email), strings.TrimSpace(person.Email))
	}
	return same(m.From) || slices.ContainsFunc(slices.Concat(m.To, m.Cc), same)
}

// askAI has the reply written. notes are reasons for a person to look at the draft: each says
// what the AI was not shown.
func (r *reply) askAI(ctx context.Context, thread core.Thread, incoming core.Message, f *found) (result ai.ReplyResult, notes []string, err error) {
	if r.instructions.Version == 0 {
		return result, nil, settingError("The firm has no active instructions, so the AI was not used. Activate a version in Settings.")
	}
	client, settings, err := r.Connectors.AI(ctx, r.firm.ID)
	if err != nil {
		return result, nil, &toolError{"The AI provider", err}
	}
	conversation, firmIDs := core.Thread{ID: thread.ID}, []string{}
	apart, withheld := false, false
	for _, m := range thread.Messages {
		switch {
		case m.IsDraft:
		case rules.SentByFirm(m, r.addresses) && !rules.SentOutsideByFirm(m, r.addresses):
			// Mail between colleagues holds internal notes, so the AI does not get it.
		case !party(m, incoming.From):
			// The answer goes to this sender alone. What was written to other people in the
			// same conversation must not find its way into it through the AI.
			apart = true
		case rules.SentOutsideByFirm(m, r.addresses):
			conversation.Messages = append(conversation.Messages, m)
			firmIDs = append(firmIDs, m.ID)
		case reliable(m):
			conversation.Messages = append(conversation.Messages, m)
		default:
			withheld = true
		}
	}
	if apart {
		notes = append(notes, "The conversation has messages this sender did not receive, so the AI did not see them.")
	}
	if withheld {
		notes = append(notes, "An earlier message in the conversation could not be verified, so the AI did not see it.")
	}
	in := ai.ReplyInput{
		Instructions: r.instructions, Thread: conversation, IncomingID: incoming.ID, FirmMessageIDs: firmIDs,
		Task: f.task, DueStatus: f.due, Matter: &f.matter.Matter, SignOffLine: r.firm.SignOffLine, Footer: r.firm.Footer,
		// Where answers are sent without a person reading them first, the firm's own words
		// about its work stay out of what the AI is given.
		Unread: r.sending.Answers,
	}
	f.fields = r.relevantFields(f.matter.Matter, incoming)
	in.CustomFields = f.fields

	slot, ok, err := ai.AcquireSlot(ctx, r.Pool, r.firm.ID, settings)
	if err != nil {
		return result, notes, err
	}
	if !ok {
		return result, notes, slotWait
	}
	result, attempts, err := ai.DraftReply(ctx, client, settings.ContextTokens, in)
	if releaseErr := slot.Release(ctx); releaseErr != nil {
		r.Log.Warn("replies: a slot was not released and will expire", "firm_id", r.firm.ID, "error", releaseErr.Error())
	}
	// Written down now and not with the result: a failed call counts too, and the job may still
	// have to wait before it can finish.
	saveCtx, cancel := saving(ctx)
	defer cancel()
	saveErr := r.inFirm(saveCtx, r.firm.ID, func(tx pgx.Tx) error { return ai.RecordCalls(saveCtx, tx, settings, attempts, "") })
	if err != nil {
		return result, notes, &toolError{"The AI provider", err}
	}
	return result, notes, saveErr
}

// item starts a review item about this message. subject makes its dedupe key.
func (r *reply) item(kind, subject, title, reason string) *store.ReviewItem {
	return &store.ReviewItem{
		Kind: kind, Title: title, Reason: reason, DedupeKey: r.dedupe(subject),
		EmailMessageID: r.id, IntegrationID: r.mailboxID, ProviderThreadID: r.threadID, Person: short(r.sender),
		Payload: core.ReviewPayload{Evidence: []core.ReviewEvidence{
			{Source: "Gmail", Reference: r.threadID, Description: "The conversation of this email."}}},
	}
}

func (r *reply) dedupe(subject string) string { return "reply:" + subject + ":" + r.id }

// about adds the matter to an item.
func (r *reply) about(f *found, item *store.ReviewItem) *store.ReviewItem {
	item.MatterID, item.TaskID, item.DueStatus = f.matter.ID, f.taskID, f.due
	p, m := &item.Payload, f.matter.Matter
	p.MatterLabel = matterLabel(m)
	p.Evidence = append(p.Evidence, core.ReviewEvidence{Source: "Clio", Reference: m.ProviderID, Description: strings.Join(f.evidence, " ")})
	if f.task != nil {
		p.TaskName = oneLine(f.task.Name)
		p.Evidence = append(p.Evidence, core.ReviewEvidence{Source: "Clio", Reference: f.task.ProviderID, Description: "The email mentions what this task is waiting for."})
	}
	for _, field := range f.fields {
		p.CustomFields = append(p.CustomFields, core.ReviewField{Name: field.Name, Value: field.Value,
			Source: "Clio matter " + cmp.Or(oneLine(m.DisplayNumber), m.ProviderID) + ", custom field"})
	}
	return item
}

// byHand is the outcome for a message whose matter is known and that a person must answer.
func (r *reply) byHand(f *found, title, reason string) outcome {
	return outcome{status: "needs_review", note: "An incoming email was left for a person to answer.",
		match: f.settled(r.id), review: r.about(f, r.item("manual", "by_hand", title, reason))}
}

// fromAI records which instructions and model were used, on the item and in the audit log.
func (r *reply) fromAI(out *outcome, result ai.ReplyResult) {
	if out.detail == nil {
		out.detail = map[string]any{}
	}
	out.detail["instruction_version"], out.detail["model"] = r.instructions.Version, r.firm.AI.Model
	out.detail["confidence"] = result.Confidence
	if out.review != nil {
		out.review.Confidence, out.review.InstructionVersion, out.review.Model = &result.Confidence, r.instructions.Version, r.firm.AI.Model
	}
}

// reread reads the matter and the task again: our copy is not refreshed outside business hours,
// and either may have changed while the message waited (Workflow B, step 5).
func (r *reply) reread(ctx context.Context, f *found) (*outcome, error) {
	client, err := r.Connectors.Clio(ctx, r.firm.ID)
	if err != nil {
		return nil, &toolError{"Clio", err}
	}
	matters, err := client.Matters(ctx, []string{f.matter.Matter.ProviderID})
	if err != nil {
		return nil, &toolError{"Clio", err}
	}
	if len(matters) != 1 {
		out := r.byHand(f, "An email needs an answer by hand", "The matter of this email can no longer be read in Clio, so no answer was drafted.")
		return &out, nil
	}
	f.matter.Matter = matters[0]
	if f.task == nil {
		return nil, nil
	}
	loc, err := r.firm.Location()
	if err != nil {
		return nil, err
	}
	task, err := client.Task(ctx, f.task.ProviderID)
	if err != nil && !errors.Is(err, clio.ErrNotFound) {
		return nil, &toolError{"Clio", err}
	}
	due := rules.Classify(task, core.On(r.Clock.Now(), loc))
	if err != nil || task.MatterProviderID != f.matter.Matter.ProviderID || due == core.Completed || due == core.Inactive {
		f.task, f.taskID = nil, "" // done or moved: the email is answered without it
		return nil, nil
	}
	task.Description = "" // staff's internal notes
	f.task, f.due = &task, due
	return nil, nil
}

func matterLabel(m core.Matter) string {
	number, description := oneLine(m.DisplayNumber), oneLine(m.Description)
	if number == "" || description == "" {
		return cmp.Or(number+description, "Unknown matter")
	}
	return fmt.Sprintf("%s · %s", number, description)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// short keeps an address that a stranger wrote from filling the screen.
func short(s string) string {
	if r := []rune(oneLine(s)); len(r) > 120 {
		return string(r[:120])
	}
	return oneLine(s)
}
