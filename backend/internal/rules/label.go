package rules

import "luxora/backend/internal/core"

// DraftOrigin says why an external draft is being written.
type DraftOrigin struct {
	// IncomingEmail is true when the draft answers an email that arrived. A follow-up reminder
	// also sits inside a thread, but it comes from a task, so this is false for it.
	IncomingEmail bool
	// ClioTask is true when the draft comes from a Clio task, or its email matched one.
	ClioTask bool
}

// LabelFor picks the one Gmail label for an external draft (PRD FR-08). An answer to an
// incoming email is always "Email Replies", even when the email matched a Clio task. ok is
// false when the origin is unknown: do not create the draft.
func LabelFor(origin DraftOrigin) (label core.GmailLabel, ok bool) {
	switch {
	case origin.IncomingEmail:
		return core.LabelEmailReplies, true
	case origin.ClioTask:
		return core.LabelTaskDraft, true
	}
	return "", false
}
