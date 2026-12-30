// Package review records what a person decided about a review item, and carries it out once
// (PRD Workflow E and FR-09).
//
// Decide only records the decision and queues a job. The job, in carryout.go, checks the
// approver, the business hours and the records again, and only then acts.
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
	"github.com/riverqueue/river"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/queue"
)

// The kinds of review item.
const (
	KindClioChange   = "clio_change"
	KindDraftCheck   = "draft_check"
	KindUnclearMatch = "unclear_match"
	KindManual       = "manual"
)

// The decisions a person can take.
const (
	ActionApprove  = "approve"
	ActionReject   = "reject"
	ActionMatch    = "match"
	ActionNoMatch  = "no_match"
	ActionReviewed = "reviewed"
)

// verdict is what one action means for one kind of item.
type verdict struct {
	status  string // the item's new status
	event   string // the audit event
	summary string // the audit log's sentence
}

var verdicts = map[string]map[string]verdict{
	KindClioChange: {
		ActionApprove: {"approved", "approval.approved", "Approved a proposed Clio change."},
		ActionReject:  {"rejected", "approval.rejected", "Rejected a proposed Clio change."},
	},
	KindDraftCheck: {
		ActionApprove: {"approved", "approval.approved", "Approved an email draft."},
		ActionReject:  {"rejected", "approval.rejected", "Rejected an email draft."},
	},
	KindUnclearMatch: {
		ActionMatch:   {"matched", "approval.matched", "Chose the matter an email belongs to."},
		ActionNoMatch: {"reviewed", "approval.no_match", "Decided that an email belongs to none of the suggested matters."},
	},
	KindManual: {
		ActionReviewed: {"reviewed", "approval.reviewed", "Marked an item as reviewed."},
	},
}

var (
	// ErrNotFound means the firm has no such item.
	ErrNotFound = errors.New("review: no such item")
	// ErrAlreadyDecided means the item is no longer waiting for a person.
	ErrAlreadyDecided = errors.New("review: the item is already decided")
)

// InvalidError means the decision does not fit the item. Message is for the person deciding.
type InvalidError struct {
	Field   string // the JSON name of the field at fault
	Message string
}

func (e *InvalidError) Error() string { return "review: " + e.Field + ": " + e.Message }

// Decision is what one person decided about one item.
type Decision struct {
	Number      int64 // 1042 for R-1042
	User        core.User
	Action      string
	Draft       string // the edited text of a draft, or empty when it was not edited
	CandidateID string
	// Sends is true when the screen told the person that approving sends the email (the item's
	// approvalSends). An approval sends only when the person was told so, and is refused when
	// the firm's setting has changed since the screen was drawn.
	Sends bool
	// SeenMessageID is Gmail's id of the newest message of the conversation that the person had
	// on the screen when they decided. An approval that sends an email needs it: the email
	// is sent only when no message has come since.
	SeenMessageID string
	Now           time.Time
}

// Decide records the decision and, when there is something to carry out, queues the job for it
// in the same transaction. Two people deciding at once take turns on the item's row, and the
// second gets ErrAlreadyDecided. The context must hold a queue client.
func Decide(ctx context.Context, tx pgx.Tx, d Decision) error {
	var itemID, kind, status string
	var raw []byte
	var hasTask, hasThread, sendsAnswers bool
	err := tx.QueryRow(ctx, `
		select id::text, kind, status, payload, clio_task_id is not null,
		       integration_id is not null and coalesce(provider_thread_id, '') <> '',
		       coalesce((select send_answers from integrations where id = review_items.integration_id), false)
		from review_items where number = $1 for update`, d.Number).
		Scan(&itemID, &kind, &status, &raw, &hasTask, &hasThread, &sendsAnswers)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("review: %w", err)
	}
	if status != "pending" {
		return ErrAlreadyDecided
	}
	v, fits := verdicts[kind][d.Action]
	if !fits {
		return &InvalidError{"action", "This action does not fit this kind of item."}
	}
	var payload core.ReviewPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("review: item %d has an unreadable payload", d.Number)
	}

	edited, candidate := "", ""
	switch {
	case d.Draft != "" && (kind != KindDraftCheck || d.Action != ActionApprove):
		return &InvalidError{"draft", "Only an approved draft can carry edited text."}
	case d.CandidateID != "" && d.Action != ActionMatch:
		return &InvalidError{"candidateId", "A matter can be chosen only when matching an email."}
	}
	carryOut, sends := false, false
	switch kind + " " + d.Action {
	case KindClioChange + " " + ActionApprove:
		change := payload.ProposedChange
		if change == nil || change.CreateTask == nil || change.CreateTask.IdempotencyKey == "" || !hasTask {
			// Without the original task its state cannot be checked again, so nothing may be done.
			return &InvalidError{"action", "This proposal is incomplete and cannot be carried out. Reject it and make the change in Clio."}
		}
		carryOut = true
	case KindDraftCheck + " " + ActionApprove:
		if payload.GmailDraftID == "" {
			return &InvalidError{"action", "There is no draft in Gmail behind this item. Reject it and write the email in Gmail."}
		}
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		if text := normalText(d.Draft); text != "" && text != normalText(payload.Draft) {
			if !hasThread || payload.ReplyToMessageID == "" || len(payload.DraftTo) == 0 {
				return &InvalidError{"draft", "The edited text cannot be written back to Gmail. Edit the draft in Gmail instead."}
			}
			if !endsAsFirm(firm, text) {
				return &InvalidError{"draft", "The text must still end with the firm's sign-off line and footer, unchanged."}
			}
			edited, carryOut = text, true
			v.summary = "Approved an email draft after editing it."
		}
		// For a mailbox whose sending of answers the administrator switched on, the approval is
		// what sends the draft (PRD FR-09). The person must have been told so: a screen that
		// was drawn before the setting changed asked them something else.
		switch {
		case d.Sends && (!hasThread || payload.ReplyToMessageID == ""):
			// Asked first: an item that names no mailbox has no switch that could be on.
			return &InvalidError{"action", "This draft cannot be sent from here. Send it from Gmail, or reject it."}
		case d.Sends && !sendsAnswers:
			return &InvalidError{"action", "Automatic sending was switched off after you opened this item, so approving it would not send the email. Open the item again and decide there."}
		case !d.Sends && sendsAnswers:
			return &InvalidError{"action", "Automatic sending was switched on after you opened this item, so approving it now sends the email. Open the item again and decide there."}
		case d.Sends:
			// The email goes out only if nothing has come since the person looked, so the
			// newest message they had on the screen is part of the decision.
			if strings.TrimSpace(d.SeenMessageID) == "" {
				return &InvalidError{"seenMessageId", "Open the item again and approve it there, so that the conversation is on the screen."}
			}
			carryOut, sends = true, true
			v.summary = strings.TrimSuffix(v.summary, ".") + ", to be sent."
		}
	case KindDraftCheck + " " + ActionReject:
		carryOut = payload.GmailDraftID != ""
	case KindUnclearMatch + " " + ActionMatch:
		if !slices.ContainsFunc(payload.Candidates, func(c core.ReviewCandidate) bool { return c.ID != "" && c.ID == d.CandidateID }) {
			return &InvalidError{"candidateId", "Choose one of the suggested matters."}
		}
		candidate, carryOut = d.CandidateID, true
	}

	var approvalID string
	err = tx.QueryRow(ctx, `
		insert into approvals (firm_id, review_item_id, reviewer_id, decision, edited_response, candidate_id, reviewed_at, completed_at,
			sends, seen_message_id)
		values (current_firm(), $1, $2, $3, nullif($4, ''), nullif($5, ''), $6::timestamptz, case when not $7::boolean then $6::timestamptz end,
			$8, nullif($9, ''))
		returning id::text`,
		itemID, d.User.ID, d.Action, edited, candidate, d.Now, carryOut, sends, strings.TrimSpace(d.SeenMessageID)).Scan(&approvalID)
	if err != nil {
		return fmt.Errorf("review: recording the decision: %w", err)
	}
	if _, err := tx.Exec(ctx, "update review_items set status = $2, decided_at = $3, decided_by = $4 where id = $1",
		itemID, v.status, d.Now, d.User.ID); err != nil {
		return fmt.Errorf("review: %w", err)
	}
	reviewID := fmt.Sprintf("R-%d", d.Number)
	err = audit.Record(ctx, tx, audit.Event{
		ActorID: d.User.ID, ActorName: d.User.Name, Type: v.event,
		ResourceType: "review_item", ResourceID: reviewID, Summary: v.summary,
		Metadata: map[string]any{"kind": kind, "approval": approvalID},
	})
	if err != nil || !carryOut {
		return err
	}
	_, err = queue.Insert(ctx, tx, Args{FirmID: d.User.FirmID, ApprovalID: approvalID, ReviewID: reviewID},
		&river.InsertOpts{MaxAttempts: maxAttempts})
	return err
}

// normalText makes two copies of a text comparable: line endings and trailing space differ
// between a browser, Gmail and our own text without anyone having edited anything.
func normalText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

// endsAsFirm reports whether an email text ends as rules.ComposeEmail ends it: the sign-off line
// on a line of its own, then the footer.
func endsAsFirm(firm core.Firm, text string) bool {
	signOff := normalText(firm.SignOffLine)
	if signOff == "" {
		return false
	}
	ending := "\n" + signOff
	if footer := normalText(firm.Footer); footer != "" {
		ending += "\n\n" + footer
	}
	return strings.HasSuffix(text, ending)
}
