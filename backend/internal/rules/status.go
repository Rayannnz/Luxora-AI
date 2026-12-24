package rules

import (
	"strings"
	"time"

	"luxora/backend/internal/core"
)

// Classify gives a task its due status (PRD FR-03). today is the current date in the firm's
// timezone. A missing or impossible due date, or a Clio status we do not know, needs review.
func Classify(task core.Task, today core.Date) core.DueStatus {
	status := strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.ToLower(task.ProviderStatus))
	switch {
	case task.Complete || status == "complete" || status == "completed":
		return core.Completed
	case status == "cancelled" || status == "canceled" || status == "draft" || status == "inactive":
		return core.Inactive
	case task.DueDate == nil || !validDate(*task.DueDate):
		return core.NeedsReview
	}
	switch status {
	case "", "pending", "inprogress", "inreview", "open", "active":
	default:
		return core.NeedsReview
	}
	switch {
	case task.DueDate.Before(today):
		return core.Overdue
	case task.DueDate.After(today):
		return core.Upcoming
	}
	return core.DueToday
}

// validDate rejects the zero date and days such as February 30.
func validDate(d core.Date) bool {
	t := time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC)
	return d.Year > 0 && core.On(t, time.UTC) == d
}
