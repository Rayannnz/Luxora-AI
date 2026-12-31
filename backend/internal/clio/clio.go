// Package clio reads tasks and matters from Clio Manage and makes the few changes a person
// has approved.
//
// This file is the contract. The real adapter (Clio's API v4) sits behind Client, and tests
// run that same adapter against the stand-in server in cliofake.
//
// Only the changes named here exist: create a task, add a matter note. Nothing completes or
// edits an existing task (PRD FR-02 and section 6A, step 9).
package clio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"luxora/backend/internal/core"
)

// Client is one firm's connection to Clio.
type Client interface {
	// Account returns a short description of the connected Clio account.
	Account(ctx context.Context) (string, error)

	// TasksDueBy lists the tasks that are not complete and are due on or before the date.
	// A task with no due date is not included.
	TasksDueBy(ctx context.Context, date core.Date) ([]core.Task, error)

	// Task reads one task again. Call it just before acting on a task, to see its state now.
	Task(ctx context.Context, taskID string) (core.Task, error)

	// Matters reads matters by id, each with its status and custom field values.
	Matters(ctx context.Context, matterIDs []string) ([]core.Matter, error)

	// RelatedContacts lists the contacts related to a matter with their roles, and the client
	// of the matter with IsClient set. The client has no role unless the firm related the
	// same contact to the matter too.
	RelatedContacts(ctx context.Context, matterID string) ([]core.Contact, error)

	// MatterNotes lists a matter's notes dated on or after since, newest first.
	MatterNotes(ctx context.Context, matterID string, since core.Date) ([]core.Note, error)

	// OpenTasksNamed lists the incomplete tasks on a matter whose name is exactly name,
	// compared without regard to case. It is the check that prevents a second call task.
	OpenTasksNamed(ctx context.Context, matterID, name string) ([]core.Task, error)

	// ListMatters, Matter and ListTasks read what a person looks at on a screen: see lists.go.
	ListMatters(ctx context.Context, filter MatterFilter) (rows []MatterRow, more bool, err error)
	Matter(ctx context.Context, matterID string) (MatterDetail, error)
	ListTasks(ctx context.Context, filter TaskFilter) (rows []TaskRow, more bool, err error)

	// Contacts lists contacts of Clio's address book that have an email address, by name: see
	// contacts.go.
	Contacts(ctx context.Context, filter ContactFilter) ([]core.DirectoryContact, error)

	// CreateTask creates a task.
	CreateTask(ctx context.Context, task NewTask) (core.Task, error)

	// CreateMatterNote adds a note to a matter.
	CreateMatterNote(ctx context.Context, note NewNote) (core.Note, error)
}

type NewTask struct {
	MatterID    string
	Name        string
	Description string
	Priority    string // "High", "Normal" or "Low"
	DueDate     core.Date
	AssigneeID  string
}

type NewNote struct {
	MatterID string
	Subject  string
	Detail   string
	Date     core.Date
}

var (
	// ErrNeedsReconnect means access was revoked or has expired. Clio must be connected again
	// by an administrator; retrying will not help.
	ErrNeedsReconnect = errors.New("clio: access was revoked or has expired")
	// ErrNotFound means the task or matter does not exist, or the connected user cannot see it.
	ErrNotFound = errors.New("clio: not found")
	// ErrForbidden means Clio refused the request: the Clio application was not given the
	// permission for that kind of record, or the connected user may not see it. Retrying will
	// not help until someone changes the permissions and connects Clio again.
	ErrForbidden = errors.New("clio: Clio refused the request for lack of a permission")
)

// StatusError is an answer from Clio that is none of the above: neither a success nor one of
// the refusals with a name of their own. Clio's own message is left out, because it can repeat
// what was sent.
type StatusError struct{ Code int }

func (e *StatusError) Error() string {
	return fmt.Sprintf("clio: Clio answered with HTTP status %d", e.Code)
}

// RateLimitError means Clio asked us to slow down. Clio allows about 50 requests a minute
// at peak hours.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("clio: rate limited, retry after %s", e.RetryAfter)
}
