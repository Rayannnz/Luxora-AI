package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Sending is what the firm's administrator lets the system send from one mailbox, where it
// otherwise stops at a labelled draft for staff to send (PRD FR-09). Both are false until an
// administrator switches them on for that mailbox. Only internal/drafts sends, and only a draft
// the system made itself.
type Sending struct {
	Reminders bool // the follow-up reminders written in this mailbox
	Answers   bool // the answers to email that arrived in this mailbox, when they passed every check
}

// MailboxSending reads the two switches of a mailbox, by our id of it. A mailbox that is not
// there, or no mailbox at all, sends nothing.
func MailboxSending(ctx context.Context, tx pgx.Tx, mailboxID string) (Sending, error) {
	var s Sending
	if mailboxID == "" {
		return s, nil
	}
	err := tx.QueryRow(ctx, "select send_reminders, send_answers from integrations where id = $1 and provider = 'gmail'", mailboxID).
		Scan(&s.Reminders, &s.Answers)
	if errors.Is(err, pgx.ErrNoRows) {
		return Sending{}, nil
	}
	if err != nil {
		return Sending{}, fmt.Errorf("store: reading what a mailbox may send: %w", err)
	}
	return s, nil
}
