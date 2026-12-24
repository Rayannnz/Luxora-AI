package rules

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"luxora/backend/internal/core"
)

// BusinessHours answers when a firm may start new work (PRD FR-10). Build it with
// NewBusinessHours; the zero value is never open.
//
// Holidays are not known here: the PRD leaves them open (section 16, question 17).
type BusinessHours struct {
	loc           *time.Location
	opens, closes time.Time // only the hour and minute are used
	works         [7]bool   // by time.Weekday
}

// NewBusinessHours reads the timezone, opening and closing times and working days of a firm.
// Settings that make no sense are an error, so a mistake can never open the firm by accident.
func NewBusinessHours(firm core.Firm) (BusinessHours, error) {
	var h BusinessHours
	// time.LoadLocation reads "" as UTC, which would silently shift the whole day.
	if strings.TrimSpace(firm.Timezone) == "" {
		return h, errors.New("rules: the firm has no timezone")
	}
	loc, err := firm.Location()
	if err != nil {
		return h, fmt.Errorf("rules: %w", err)
	}
	opens, err := time.Parse("15:04", firm.OpensAt)
	if err != nil {
		return h, fmt.Errorf("rules: opening time %q is not HH:MM", firm.OpensAt)
	}
	closes, err := time.Parse("15:04", firm.ClosesAt)
	if err != nil {
		return h, fmt.Errorf("rules: closing time %q is not HH:MM", firm.ClosesAt)
	}
	if !closes.After(opens) {
		return h, errors.New("rules: the closing time is not after the opening time")
	}
	if len(firm.WorkingDays) == 0 {
		return h, errors.New("rules: the firm has no working days")
	}
	var works [7]bool
	for _, name := range firm.WorkingDays {
		i := strings.Index("sunmontuewedthufrisat", strings.ToLower(name))
		if len(name) != 3 || i < 0 || i%3 != 0 {
			return h, fmt.Errorf("rules: unknown working day %q", name)
		}
		works[i/3] = true
	}
	return BusinessHours{loc: loc, opens: opens, closes: closes, works: works}, nil
}

// IsOpen reports whether new work may start at t. The opening time counts as open and the
// closing time as closed (PRD FR-10).
func (h BusinessHours) IsOpen(t time.Time) bool {
	if h.loc == nil {
		return false
	}
	day := core.On(t, h.loc)
	return h.works[day.Weekday()] && !t.Before(h.openingOn(day)) &&
		t.Before(day.At(h.closes.Hour(), h.closes.Minute(), h.loc))
}

// NextOpening returns the next moment work may start: t itself when the firm is open, otherwise
// the next opening time (PRD FR-10). It is the time to snooze an out-of-hours job to. For the
// zero BusinessHours it returns the zero time.
func (h BusinessHours) NextOpening(t time.Time) time.Time {
	if h.loc == nil {
		return time.Time{}
	}
	if h.IsOpen(t) {
		return t
	}
	day := core.On(t, h.loc)
	if opening := h.openingOn(day); h.works[day.Weekday()] && t.Before(opening) {
		return opening
	}
	return h.openingOn(h.NextBusinessDay(day))
}

// NextBusinessDay returns the first working day after d, never d itself (PRD section 6A, step
// 9: a call task is due the next business day). For the zero BusinessHours it returns the zero date.
func (h BusinessHours) NextBusinessDay(d core.Date) core.Date {
	for i := 1; i <= 7; i++ {
		if next := d.AddDays(i); h.works[next.Weekday()] {
			return next
		}
	}
	return core.Date{}
}

func (h BusinessHours) openingOn(d core.Date) time.Time {
	return d.At(h.opens.Hour(), h.opens.Minute(), h.loc)
}
