// Package gmail reads and prepares mail in one Gmail mailbox.
//
// This file is the contract. The real adapter (Google's API) sits behind Client, and tests
// run that same adapter against the stand-in server in gmailfake.
//
// Nothing in this package may send mail. There is no send method and there must never be
// one: a person sends each draft from Gmail (PRD FR-01). Google's permission to manage
// drafts also allows sending, so this rule is enforced here, in code.
package gmail

import (
	"context"
	"errors"
	"fmt"
	"time"

	"luxora/backend/internal/core"
)

// Client is one connected mailbox.
type Client interface {
	// Profile returns the mailbox address and its current history position.
	Profile(ctx context.Context) (Profile, error)

	// Changes returns the messages added to the mailbox since the position, and the position
	// to save for next time. The same message can be reported more than once across calls, so
	// callers must be safe against duplicates. ErrHistoryExpired means the position is too
	// old: call Recent instead.
	Changes(ctx context.Context, position string) (ChangeSet, error)

	// Recent lists the messages received since the given time, with the current position. It
	// is the full resynchronisation used when Changes reports ErrHistoryExpired.
	Recent(ctx context.Context, since time.Time) (ChangeSet, error)

	// Thread returns a whole conversation, oldest message first, with bodies as plain text.
	// Drafts in the thread are included and marked IsDraft.
	Thread(ctx context.Context, threadID string) (core.Thread, error)

	// SearchThreads returns the ids of conversations matching a Gmail search query, newest
	// first, at most limit.
	SearchThreads(ctx context.Context, query string, limit int) ([]string, error)

	// CreateReplyDraft creates a draft that replies to the given message inside its thread.
	// The adapter sets the subject and the reply headers from replyTo. Nothing is sent.
	CreateReplyDraft(ctx context.Context, replyTo core.Message, to, cc []core.Address, body string) (Draft, error)

	// CreateDraft creates a draft that begins a new conversation: it answers no message. Nothing
	// is sent, and this package cannot send it later for anyone but internal/drafts. It is for
	// the one email a person asks for by name: one new conversation with the people of a
	// matter's earlier conversations (PRD FR-17). files are attached to it. ErrRefused means
	// Gmail does not take this email as it is.
	CreateDraft(ctx context.Context, to, cc []core.Address, subject, body string, files ...File) (Draft, error)

	// UpdateDraft replaces the text of an existing draft. The draft keeps its id; its
	// message id changes.
	UpdateDraft(ctx context.Context, draftID string, replyTo core.Message, to, cc []core.Address, body string) (Draft, error)

	// Draft returns one draft as it is in Gmail now: its text, its recipients, blind copies
	// included, and its attachments. ErrNotFound means the draft is gone: a person sent or
	// deleted it. Thread names a draft's message but not the draft, so this is how the draft
	// that is about to be sent is looked at, and no other.
	Draft(ctx context.Context, draftID string) (core.Message, error)

	// DeleteDraft removes a draft. Deleting a draft that is already gone is not an error.
	DeleteDraft(ctx context.Context, draftID string) error

	// SendDraft sends an existing draft to the recipients in its headers and returns the id of
	// the sent message. Gmail deletes the draft and files the message as sent under a new id.
	// ErrNotFound means the draft is gone: a person sent or deleted it.
	//
	// This is the only call in the product that sends email. Only internal/drafts calls it, and
	// only for a firm whose administrator switched sending on (PRD FR-09). A test fails when
	// another package calls it, or when the adapter gains another way to send.
	SendDraft(ctx context.Context, draftID string) (messageID string, err error)

	// FindLabel returns the id of the user label with this name. found is false when the
	// mailbox has no such label.
	FindLabel(ctx context.Context, name core.GmailLabel) (id string, found bool, err error)

	// CreateLabel creates the user label and returns its id.
	CreateLabel(ctx context.Context, name core.GmailLabel) (id string, err error)

	// AddLabel puts a label on one message.
	//
	// Google documents that labels cannot be applied to draft messages. So the label for a
	// draft goes on the message the draft replies to, which makes the conversation appear
	// under the label in Gmail. Do not pass a draft's message id here.
	AddLabel(ctx context.Context, messageID, labelID string) error
}

type Profile struct {
	Address  string
	Position string
}

// MessageRef names one message.
type MessageRef struct {
	ID       string
	ThreadID string
}

// ChangeSet is what a history check found.
type ChangeSet struct {
	Added    []MessageRef
	Position string
}

// Draft names a draft that was created or updated.
type Draft struct {
	ID        string
	MessageID string
	ThreadID  string
}

// File is a file to attach to a draft. Its name and type are what a person's browser said, and
// CreateDraft makes them safe. Never log one.
type File struct {
	Name, ContentType string
	Content           []byte
}

var (
	// ErrHistoryExpired means Gmail no longer accepts the saved history position.
	ErrHistoryExpired = errors.New("gmail: the saved history position is too old")
	// ErrNeedsReconnect means access was revoked or has expired. The mailbox must be
	// connected again by an administrator; retrying will not help.
	ErrNeedsReconnect = errors.New("gmail: access was revoked or has expired")
	// ErrNotFound means the thread, message, draft or label does not exist.
	ErrNotFound = errors.New("gmail: not found")
	// ErrRefused means Gmail does not take what it was given, a file of a type it blocks for
	// example. Asking again with the same will not help.
	ErrRefused = errors.New("refused")
)

// RateLimitError means Gmail asked us to slow down. Limit says which of its limits that was, in
// code words: the status and Google's reason, and "too many at once" for the limit on requests
// that run at the same time for one mailbox. It is for the log, so that nobody has to guess.
type RateLimitError struct {
	RetryAfter time.Duration
	Limit      string
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("gmail: rate limited (%s), retry after %s", e.Limit, e.RetryAfter)
}
