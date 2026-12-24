package rules

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"luxora/backend/internal/core"
)

var (
	// The first group is the character before, so that part of a longer number is not a date.
	slashDate  = regexp.MustCompile(`(^|[^\d/])(\d{1,2})/(\d{1,2})(?:/(\d{4}|\d{2}))?`)
	dashDate   = regexp.MustCompile(`(^|[^\d.-])(\d{1,2})[.-](\d{1,2})[.-](\d{4}|\d{2})`)
	isoDate    = regexp.MustCompile(`(^|[^\d-])(\d{4})-(\d{2})-(\d{2})`)
	monthDate  = regexp.MustCompile(`(?i)(^|[^a-z])(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\.?\s*(\d{1,2})(?:st|nd|rd|th)?(?:,?\s+(20\d{2}))?`)
	moreNumber = regexp.MustCompile(`^/?\d`)
)

// DatesIn finds the dates staff wrote in free text, month first: 12/23, 12/23/26, 12/23/2026,
// 12-23-26, 2026-12-23, Dec 23, December 23rd, 2026 (section 6A, steps 6 and 7). A date without
// a year is the one nearest to today, so "12/30" read in early January is last year's. The
// result is distinct and sorted.
func DatesIn(text string, today core.Date) []core.Date {
	var out []core.Date
	add := func(year, month, day string) {
		m, _ := strconv.Atoi(month)
		d, _ := strconv.Atoi(day)
		if date, ok := resolveDate(year, m, d, today); ok && !slices.Contains(out, date) {
			out = append(out, date)
		}
	}
	for _, f := range findDates(slashDate, text) {
		add(f[4], f[2], f[3])
	}
	for _, f := range findDates(dashDate, text) {
		add(f[4], f[2], f[3])
	}
	for _, f := range findDates(isoDate, text) {
		add(f[2], f[3], f[4])
	}
	for _, f := range findDates(monthDate, text) {
		month := strings.Index("janfebmaraprmayjunjulaugsepoctnovdec", strings.ToLower(f[2][:3]))/3 + 1
		add(f[4], strconv.Itoa(month), f[3])
	}
	slices.SortFunc(out, func(a, b core.Date) int { return strings.Compare(a.String(), b.String()) })
	return out
}

// findDates returns the groups of each match that is not followed by more of the same number.
func findDates(pattern *regexp.Regexp, text string) [][]string {
	var out [][]string
	for _, at := range pattern.FindAllStringSubmatchIndex(text, -1) {
		if moreNumber.MatchString(text[at[1]:]) {
			continue
		}
		groups := make([]string, len(at)/2)
		for i := range groups {
			if at[2*i] >= 0 {
				groups[i] = text[at[2*i]:at[2*i+1]]
			}
		}
		out = append(out, groups)
	}
	return out
}

func resolveDate(year string, month, day int, today core.Date) (core.Date, bool) {
	if year != "" {
		y, _ := strconv.Atoi(year)
		if len(year) == 2 {
			y += 2000
		}
		d := core.Date{Year: y, Month: time.Month(month), Day: day}
		return d, validDate(d)
	}
	var best core.Date
	for y := today.Year - 1; y <= today.Year+1; y++ {
		d := core.Date{Year: y, Month: time.Month(month), Day: day}
		if validDate(d) && (best.IsZero() || daysApart(d, today) < daysApart(best, today)) {
			best = d
		}
	}
	return best, !best.IsZero()
}

func daysApart(a, b core.Date) time.Duration {
	return a.At(0, 0, time.UTC).Sub(b.At(0, 0, time.UTC)).Abs()
}
