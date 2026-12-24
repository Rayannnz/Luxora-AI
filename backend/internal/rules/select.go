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
		switch strings.ToLower(oneLine(matterField(firm, matter, field.key))) {
		case "yes", "y", "true", "1":
			return field.why
		case "", "no", "n", "false", "0", "n/a", "none":
		default:
			result = ExcludedUnclear
		}
	}
	return result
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
