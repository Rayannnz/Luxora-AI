package rules

import (
	"errors"
	"regexp"
	"strings"

	"luxora/backend/internal/core"
)

// ErrNoFollowUpRule means the firm has not said how its follow-up tasks are named. Report it as
// a settings error, never as "no follow-up tasks" (PRD FR-12).
var ErrNoFollowUpRule = errors.New("rules: the firm has no follow-up task rule")

// foldRule makes case, spacing and hyphens equal, so "follow up" also finds "Follow-Up".
func foldRule(s string) string {
	return oneLine(strings.ReplaceAll(strings.ToLower(s), "-", " "))
}

// IsFollowUpTask reports whether a task belongs in the follow-up workflow: due today or
// overdue, with the firm's rule text in its name (section 6A, step 1).
func IsFollowUpTask(firm core.Firm, task core.Task, today core.Date) (bool, error) {
	rule := foldRule(firm.FollowUpTaskRule)
	if rule == "" {
		return false, ErrNoFollowUpRule
	}
	status := Classify(task, today)
	return (status == core.DueToday || status == core.Overdue) && strings.Contains(foldRule(task.Name), rule), nil
}

// Exclusion says why a matter gets no follow-up reminders.
type Exclusion string

const (
	NotExcluded         Exclusion = ""
	ExcludedNoMatter    Exclusion = "no_matter"    // the task has no matter, or it could not be read
	ExcludedClosed      Exclusion = "closed"       // Clio marks the matter closed
	ExcludedDead        Exclusion = "dead"         // the DEAD field is Yes
	ExcludedBankClosing Exclusion = "bank_closing" // waits for the firm's confirmation
	ExcludedUnclear     Exclusion = "unclear"      // DEAD or BANK CLOSING holds neither yes nor no
)

// MatterExclusion decides whether a matter is left out of follow-ups (section 6A, step 1).
// A field the firm has not configured, or that is empty on the matter, does not exclude it.
func MatterExclusion(firm core.Firm, matter core.Matter) Exclusion {
	if matter.ProviderID == "" {
		return ExcludedNoMatter
	}
	if matter.IsClosed() {
		return ExcludedClosed
	}
	result := NotExcluded
	for _, field := range []struct {
		key string
		why Exclusion
	}{{"dead", ExcludedDead}, {"bank_closing", ExcludedBankClosing}} {
		switch yesNo(matterField(firm, matter, field.key)) {
		case "yes":
			return field.why
		case "":
			result = ExcludedUnclear
		}
	}
	return result
}

// yesNo reads a yes/no field of Clio: "yes", "no" (an empty field too), or "" when the value is
// neither.
func yesNo(value string) string {
	switch strings.ToLower(oneLine(value)) {
	case "yes", "y", "true", "1":
		return "yes"
	case "", "no", "n", "false", "0", "n/a", "none":
		return "no"
	}
	return ""
}

// FollowUpMailbox decides whether a matter is followed up, and from which mailbox (section 6A, step 1).
// It is MatterExclusion with one difference: a bank closing gets reminders once a mailbox is set
// to handle it (PRD section 16, question 23). The collector and each look ask this one function.
//
// why says that the matter is left out, and then err is nil. Otherwise mailboxID is our id of the
// matter's mailbox, or err is a *ReviewError (a person must look) or ErrNoDefaultMailbox.
func FollowUpMailbox(firm core.Firm, matter core.Matter, mailboxes []Mailbox) (mailboxID string, why Exclusion, err error) {
	why = MatterExclusion(firm, matter)
	mailboxID, claimed, err := MatterMailbox(matter, mailboxes)
	var unclear *ReviewError
	if why == ExcludedBankClosing && (claimed || errors.As(err, &unclear)) {
		why = NotExcluded
		// MatterExclusion stopped at the bank closing: an unclear DEAD field still needs a person.
		if yesNo(matterField(firm, matter, "dead")) == "" {
			why = ExcludedUnclear
		}
	}
	if why != NotExcluded {
		return mailboxID, why, nil
	}
	return mailboxID, why, err
}

// Mailbox is one Gmail mailbox of the firm, as far as it decides whose a matter is.
type Mailbox struct {
	ID   string // ours
	Name string // the firm's own name for it
	// Default is true for the one mailbox that takes every matter no other mailbox claims.
	Default bool
	// Fields are the names of Clio matter fields. Yes in one of them gives the matter to this
	// mailbox: "BANK CLOSING" for the mailbox that handles bank closings.
	Fields []string
}

// ErrNoDefaultMailbox means no mailbox claims the matter and the firm has not chosen exactly one
// default mailbox. Report it as a settings error.
var ErrNoDefaultMailbox = errors.New("rules: the firm has no default mailbox")

// MatterMailbox returns our id of the mailbox that a matter's follow-ups belong to (section 6A,
// step 1): where its conversation is looked for and its reminder is written. claimed is true
// when the mailbox handles one of the matter's fields, and false for the default mailbox.
//
// A matter that two mailboxes claim, or whose field for it holds neither yes nor no, is a
// ReviewError: a reminder from the wrong mailbox would start a second conversation.
func MatterMailbox(matter core.Matter, mailboxes []Mailbox) (id string, claimed bool, err error) {
	var claims, defaults []Mailbox
	for _, m := range mailboxes {
		if m.Default {
			defaults = append(defaults, m)
		}
		for _, field := range m.Fields {
			value, _ := matter.Field(field)
			switch yesNo(value) {
			case "yes":
				if len(claims) == 0 || claims[len(claims)-1].ID != m.ID {
					claims = append(claims, m)
				}
			case "":
				return "", false, review("The matter's " + oneLine(field) + " field holds neither yes nor no, so it is unclear which mailbox handles the matter.")
			}
		}
	}
	switch {
	case len(claims) > 1:
		return "", false, review("More than one mailbox is set to handle this matter: " + claims[0].Name + " and " + claims[1].Name + ". An administrator corrects that on the Connections page, or staff correct the matter's fields in Clio.")
	case len(claims) == 1:
		return claims[0].ID, true, nil
	case len(defaults) != 1:
		return "", false, ErrNoDefaultMailbox
	}
	return defaults[0].ID, false, nil
}

// FollowUp is one follow-up task with the person it is about.
type FollowUp struct {
	Task   core.Task
	Person Person
}

// FollowUpGroup is every outstanding follow-up for one person on one matter. It gets one
// reminder, or one call task.
type FollowUpGroup struct {
	MatterID string
	Person   Person
	Tasks    []core.Task
}

// GroupFollowUps joins the tasks for the same person on the same matter (section 6A, step 2).
// Groups and their tasks keep the order they were given in.
func GroupFollowUps(items []FollowUp) []FollowUpGroup {
	var groups []FollowUpGroup
	at := map[[2]string]int{}
	for _, item := range items {
		key := [2]string{item.Task.MatterProviderID, item.Person.Key()}
		i, seen := at[key]
		if !seen {
			i = len(groups)
			at[key] = i
			groups = append(groups, FollowUpGroup{MatterID: item.Task.MatterProviderID, Person: item.Person})
		}
		groups[i].Tasks = append(groups[i].Tasks, item.Task)
	}
	return groups
}

var reasonPattern = regexp.MustCompile(`(?i)(?:\s(?:re|regarding|about|for|on)\b[:.]?|:|\s[-–—])\s*(\S.*)$`)

// TaskReason returns what a follow-up task is waiting for, taken from its name: "signed
// contract" from "Follow up with seller attorney re: signed contract". It is the whole name
// when the name has no such part. The text is staff's own words: never copy it into an email.
func TaskReason(task core.Task) string {
	name := oneLine(task.Name)
	if m := reasonPattern.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return name
}
