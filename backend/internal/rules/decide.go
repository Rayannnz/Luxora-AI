package rules

import (
	"fmt"
	"slices"
	"strings"

	"luxora/backend/internal/core"
)

// DefaultReminderDays is how many reminder days pass before a call replaces the next reminder,
// unless the firm chose another number in Settings (core.Firm.ReminderDays). MostReminderDays
// is the largest number a firm can choose; the smallest is 1.
const (
	DefaultReminderDays = 3
	MostReminderDays    = 10
)

// ResponseStatus is the judged answer to "did the person reply about the outstanding items?".
type ResponseStatus string

const (
	ResponseUnknown  ResponseStatus = "" // not judged, or the judgement failed
	ResponseNone     ResponseStatus = "none"
	ResponseReceived ResponseStatus = "received"
)

// Action is what to do about a follow-up group today.
type Action string

const (
	ActionRemind    Action = "remind"    // draft one reminder
	ActionCallTask  Action = "call_task" // propose a call task, no reminder
	ActionResponded Action = "responded" // report the response
	// ActionUnverifiedReply means a message that arrived after the firm's last one could not be
	// relied on, for its sender or for its text. Tell staff to check the conversation.
	ActionUnverifiedReply Action = "unverified_reply"
	ActionStaffEngaged    Action = "staff_engaged" // staff already dealt with it today
	ActionReview          Action = "review"        // a check could not be made
)

// ReminderDays writes a number of reminder days as a sentence needs it: "1 reminder day",
// "3 reminder days". A firm can set its number to one.
func ReminderDays(n int) string {
	if n == 1 {
		return "1 reminder day"
	}
	return fmt.Sprintf("%d reminder days", n)
}

// Decision is the outcome of the follow-up workflow for one group.
type Decision struct {
	Action      Action
	ReminderDay int    // from 1 when Action is ActionRemind, otherwise 0; above the firm's number on a custom day only
	Reason      string // one sentence for the daily report
}

// Decide applies section 6A, steps 5 to 9. found is the answer of FindResponse, and judged says
// whether its FromPerson or FromOthers messages are about the outstanding items. A response
// always means no reminder. An unverified message that is waiting stops everything else. Staff
// engagement today comes before the reminder schedule, the call task included. Then fewer
// reminder days than callAfter lead to a reminder, and callAfter or more to a call task.
// callAfter is the firm's number (core.Firm.ReminderDays); anything below 1 counts as
// DefaultReminderDays, so that a firm that was not loaded is never called after no reminder at
// all. Anything unknown goes to a person.
//
// customDay says that today is the day staff chose for the reminder of one of the tasks. It changes
// the last step only: a reminder is written also where a call task would be due. Nothing that
// stops a reminder on another day is passed over.
func Decide(found Response, judged ResponseStatus, engagement Engagement, reminderDays, callAfter int, customDay bool) Decision {
	if callAfter < 1 {
		callAfter = DefaultReminderDays
	}
	switch {
	case judged == ResponseReceived:
		return Decision{Action: ActionResponded, Reason: "The person has replied."}
	case len(found.Unverified) > 0:
		return Decision{Action: ActionUnverifiedReply,
			Reason: "A newer message in the conversation could not be relied on: its sender could not be verified, or its text could not be read as a person sees it. Check the conversation."}
	case engagement.Status == EngagementFound:
		return Decision{Action: ActionStaffEngaged, Reason: engagement.Evidence}
	case judged != ResponseNone:
		return Decision{Action: ActionReview, Reason: "It could not be checked whether the person has replied."}
	case engagement.Status != EngagementNone:
		return Decision{Action: ActionReview, Reason: "Staff engagement today could not be checked."}
	case reminderDays < 0:
		return Decision{Action: ActionReview, Reason: "The reminder days could not be counted."}
	case reminderDays >= callAfter && !customDay:
		return Decision{Action: ActionCallTask, Reason: "No reply after " + ReminderDays(reminderDays) + "."}
	}
	return Decision{
		Action: ActionRemind, ReminderDay: reminderDays + 1,
		Reason: fmt.Sprintf("No reply yet. This is reminder day %d.", reminderDays+1),
	}
}

// CallTask holds the details of the Clio task that replaces a fourth reminder.
type CallTask struct {
	MatterID     string
	Name         string
	Description  string
	Priority     string
	DueDate      core.Date
	AssigneeID   string
	AssigneeName string
}

// NewCallTask fills in the call task of section 6A, step 9: "Call {person} - {reason}", High
// priority, due the next business day, for the assignee of the group's first task. The caller
// must first check that no such task is pending.
func NewCallTask(group FollowUpGroup, history ReminderHistory, hours BusinessHours, today core.Date) (CallTask, error) {
	due := hours.NextBusinessDay(today)
	if len(group.Tasks) == 0 || group.Person.Name == "" || due.IsZero() {
		return CallTask{}, fmt.Errorf("rules: a call task needs a task, a person and business hours")
	}
	var reasons, dates []string
	for _, t := range group.Tasks {
		if r := TaskReason(t); !slices.Contains(reasons, r) {
			reasons = append(reasons, r)
		}
	}
	for _, d := range history.Days {
		dates = append(dates, d.At(0, 0, hours.loc).Format("Jan 2, 2006"))
	}
	phone := oneLine(group.Person.Phone)
	if phone == "" {
		phone = "not on file"
	}
	return CallTask{
		MatterID: group.MatterID,
		Name:     "Call " + oneLine(group.Person.Name) + " - " + strings.Join(reasons, "; "),
		Description: fmt.Sprintf("No reply after %s.\nReminders sent: %s\nTelephone: %s",
			ReminderDays(len(dates)), strings.Join(dates, "; "), phone),
		Priority:     "High",
		DueDate:      due,
		AssigneeID:   group.Tasks[0].AssigneeID,
		AssigneeName: group.Tasks[0].AssigneeName,
	}, nil
}
