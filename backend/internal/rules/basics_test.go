package rules

import (
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
)

var newYork = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return loc
}()

func testFirm() core.Firm {
	return core.Firm{
		ID: "firm-1", Timezone: "America/New_York", OpensAt: "09:00", ClosesAt: "19:00",
		WorkingDays: []string{"mon", "tue", "wed", "thu", "fri"},
		SignOffLine: "Example Law Closing", Footer: "Example Law\n  Confidential. \n", FollowUpTaskRule: "follow up",
		AttorneyRoles: []string{"Seller Attorney", "Buyer Attorney"},
		CustomFieldNames: map[string]string{
			"law_firm_name": "LAW FIRM NAME", "law_firm_email": "LAW FIRM EMAIL", "law_firm_telephone": "LAW FIRM TELEPHONE",
			"title_company": "TITLE COMPANY", "lender_attorney": "LENDER ATTORNEY",
			"special_instructions": "SPECIAL INSTRUCTIONS", "dead": "DEAD", "bank_closing": "BANK CLOSING",
		},
	}
}

func date(s string) core.Date { return core.MustDate(s) }

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, newYork)
	if err != nil {
		panic(err)
	}
	return t
}

func isReview(err error) bool { _, ok := err.(*ReviewError); return ok }

func TestClassify(t *testing.T) {
	today := date("2026-12-23")
	due := func(s string) *core.Date { d := date(s); return &d }
	for _, c := range []struct {
		name string
		task core.Task
		want core.DueStatus
	}{
		{"today", core.Task{DueDate: due("2026-12-23")}, core.DueToday},
		{"yesterday", core.Task{DueDate: due("2026-12-22"), ProviderStatus: "in_progress"}, core.Overdue},
		{"over a year end", core.Task{DueDate: due("2027-01-01"), ProviderStatus: "Pending"}, core.Upcoming},
		{"complete wins over a missing date", core.Task{Complete: true}, core.Completed},
		{"complete by status", core.Task{ProviderStatus: "complete", DueDate: due("2026-12-22")}, core.Completed},
		{"cancelled", core.Task{ProviderStatus: "Cancelled", DueDate: due("2026-12-22")}, core.Inactive},
		{"draft without a date", core.Task{ProviderStatus: "draft"}, core.Inactive},
		{"no date", core.Task{}, core.NeedsReview},
		{"zero date", core.Task{DueDate: &core.Date{}}, core.NeedsReview},
		{"impossible date", core.Task{DueDate: &core.Date{Year: 2026, Month: 2, Day: 30}}, core.NeedsReview},
		{"unknown status", core.Task{ProviderStatus: "paused", DueDate: due("2026-12-23")}, core.NeedsReview},
	} {
		if got := Classify(c.task, today); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestBusinessHours(t *testing.T) {
	weekdays := testFirm()
	everyDay := testFirm()
	everyDay.WorkingDays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	early := everyDay
	early.OpensAt = "02:30" // skipped on 2026-03-08
	utc := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		name string
		firm core.Firm
		now  string
		open bool
		next string // "" means now
	}{
		{"exactly opening", weekdays, "2026-12-23T14:00:00Z", true, ""},
		{"a second before opening", weekdays, "2026-12-23T13:59:59Z", false, "2026-12-23T14:00:00Z"},
		{"a second before closing", weekdays, "2026-12-23T23:59:59Z", true, ""},
		{"exactly closing", weekdays, "2026-12-24T00:00:00Z", false, "2026-12-24T14:00:00Z"},
		{"Friday evening", weekdays, "2026-12-19T01:00:00Z", false, "2026-12-21T14:00:00Z"},
		{"Saturday noon", weekdays, "2026-12-19T17:00:00Z", false, "2026-12-21T14:00:00Z"},
		{"Friday evening before clocks go forward", weekdays, "2026-03-07T01:00:00Z", false, "2026-03-09T13:00:00Z"},
		{"Friday evening before clocks go back", weekdays, "2026-10-31T00:00:00Z", false, "2026-11-02T14:00:00Z"},
		{"day clocks go forward, before opening", everyDay, "2026-03-08T12:59:00Z", false, "2026-03-08T13:00:00Z"},
		{"day clocks go forward, opening", everyDay, "2026-03-08T13:00:00Z", true, ""},
		{"day clocks go forward, closing", everyDay, "2026-03-08T23:00:00Z", false, "2026-03-09T13:00:00Z"},
		{"day clocks go back, 9:00 in the old offset", everyDay, "2026-11-01T13:00:00Z", false, "2026-11-01T14:00:00Z"},
		{"day clocks go back, last minute", everyDay, "2026-11-01T23:59:00Z", true, ""},
		{"day clocks go back, closing", everyDay, "2026-11-02T00:00:00Z", false, "2026-11-02T14:00:00Z"},
	} {
		h, err := NewBusinessHours(c.firm)
		if err != nil {
			t.Fatal(err)
		}
		now := utc(c.now)
		want := now
		if c.next != "" {
			want = utc(c.next)
		}
		if got := h.IsOpen(now); got != c.open {
			t.Errorf("%s: open = %v", c.name, got)
		}
		if got := h.NextOpening(now); !got.Equal(want) {
			t.Errorf("%s: next opening %s, want %s", c.name, got.UTC(), want)
		}
	}

	// An opening time the clock skips must still give a moment the firm is open.
	h, _ := NewBusinessHours(early)
	if next := h.NextOpening(at("2026-03-08 00:10")); !h.IsOpen(next) {
		t.Errorf("the firm is not open at its next opening %s", next)
	}

	h, _ = NewBusinessHours(weekdays)
	for from, want := range map[string]string{
		"2026-12-23": "2026-12-24", "2026-12-18": "2026-12-21", "2026-12-19": "2026-12-21", "2026-12-31": "2027-01-01",
	} {
		if got := h.NextBusinessDay(date(from)); got != date(want) {
			t.Errorf("next business day after %s = %s, want %s", from, got, want)
		}
	}

	var zero BusinessHours
	if now := at("2026-12-23 12:00"); zero.IsOpen(now) || !zero.NextOpening(now).IsZero() || !zero.NextBusinessDay(date("2026-12-23")).IsZero() {
		t.Error("the zero BusinessHours must never be open")
	}

	for name, change := range map[string]func(*core.Firm){
		"no timezone":       func(f *core.Firm) { f.Timezone = "" },
		"unknown timezone":  func(f *core.Firm) { f.Timezone = "Mars/Base" },
		"bad opening":       func(f *core.Firm) { f.OpensAt = "9am" },
		"bad closing":       func(f *core.Firm) { f.ClosesAt = "" },
		"closes before":     func(f *core.Firm) { f.ClosesAt = "08:00" },
		"no days":           func(f *core.Firm) { f.WorkingDays = nil },
		"unknown day":       func(f *core.Firm) { f.WorkingDays = []string{"unm"} },
		"empty day":         func(f *core.Firm) { f.WorkingDays = []string{""} },
		"two days in a day": func(f *core.Firm) { f.WorkingDays = []string{"montue"} },
	} {
		f := testFirm()
		change(&f)
		if _, err := NewBusinessHours(f); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLabelFor(t *testing.T) {
	for _, c := range []struct {
		origin DraftOrigin
		want   core.GmailLabel
	}{
		{DraftOrigin{ClioTask: true}, core.LabelTaskDraft},
		{DraftOrigin{IncomingEmail: true}, core.LabelEmailReplies},
		{DraftOrigin{IncomingEmail: true, ClioTask: true}, core.LabelEmailReplies},
		{DraftOrigin{}, ""},
	} {
		if got, ok := LabelFor(c.origin); got != c.want || ok != (c.want != "") {
			t.Errorf("%+v: %q, %v", c.origin, got, ok)
		}
	}
}

func TestDatesIn(t *testing.T) {
	for _, c := range []struct{ text, today, want string }{
		{"Emailed 12/23", "2026-12-23", "2026-12-23"},
		{"12/23/26", "2026-12-23", "2026-12-23"},
		{"12/23/2026, left vm", "2026-12-23", "2026-12-23"},
		{"sent Dec 23.", "2026-12-23", "2026-12-23"},
		{"DECEMBER 23rd, 2026", "2026-12-23", "2026-12-23"},
		{"Sept. 5", "2026-10-01", "2026-09-05"},
		{"2026-12-23 and 12-22-26", "2026-12-23", "2026-12-22 2026-12-23"},
		{"f/u 12/18,12/21 12/22-12/23", "2026-12-23", "2026-12-18 2026-12-21 2026-12-22 2026-12-23"},
		{"12/23/ called; Dec 22/called", "2026-12-23", "2026-12-22 2026-12-23"},
		{"12/23 and 12/23/26", "2026-12-23", "2026-12-23"},
		{"12/30", "2027-01-04", "2026-12-30"},
		{"1/4", "2026-12-23", "2027-01-04"},
		{"2/30 13/1 24/7 0/5", "2026-12-23", ""},
		{"112/23 12/233 1/2/3/4", "2026-12-23", ""},
		{"file 2026-0412, call 212-555-0100, marked 5, Dec 2026", "2026-12-23", ""},
		{"12/23/25", "2026-12-23", "2025-12-23"},
	} {
		var got []string
		for _, d := range DatesIn(c.text, date(c.today)) {
			got = append(got, d.String())
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%q: %v, want %q", c.text, got, c.want)
		}
	}
}

func TestSalutationAndComposeEmail(t *testing.T) {
	for _, c := range []struct {
		name   string
		office bool
		want   string
	}{
		{"Dana Reyes", true, "Dear Counsel,"},
		{"", true, "Dear Counsel,"},
		{" Marcus\r\n Harlow ", false, "Dear Marcus Harlow,"},
		{" ", false, ""},
	} {
		if got := Salutation(c.name, c.office); got != c.want {
			t.Errorf("Salutation(%q) = %q", c.name, got)
		}
	}

	firm := testFirm()
	got, err := ComposeEmail(firm, "Dear Counsel,", " We are following up on the signed contract. Could you please send an update?\n")
	want := "Dear Counsel,\n\nWe are following up on the signed contract. Could you please send an update?\n\n" +
		"Regards,\nExample Law Closing\n\nExample Law\n  Confidential. \n"
	if err != nil || got != want {
		t.Errorf("ComposeEmail = %q, %v", got, err)
	}
	firm.Footer = ""
	if got, _ = ComposeEmail(firm, "Dear Counsel,", "Any update?"); !strings.HasSuffix(got, "Regards,\nExample Law Closing") {
		t.Errorf("without a footer: %q", got)
	}
	if _, err := ComposeEmail(firm, "", "Any update?"); err == nil {
		t.Error("an empty greeting was accepted")
	}
	if _, err := ComposeEmail(firm, "Dear A,\nBcc: b,", "Any update?"); err == nil {
		t.Error("a greeting of two lines was accepted")
	}
	if _, err := ComposeEmail(firm, "Dear Counsel,", ""); err == nil {
		t.Error("empty text was accepted")
	}
	firm.SignOffLine = " "
	if _, err := ComposeEmail(firm, "Dear Counsel,", "Any update?"); err == nil {
		t.Error("a missing sign-off line was accepted")
	}
}

func TestValidateSentences(t *testing.T) {
	for _, text := range []string{
		"Could you please send the signed contract?",
		"We are following up on the title report. Thank you.",
		"We wrote to Mr. J. Smith of Acme Inc. about this. Please advise.",
		"Please send it by 5 p.m. today. The fee schedule at example.com lists item 10.5.",
		"With regards to the survey, could you\nplease send an update? Thank you for your help.",
		"No closing mark here",
		"Is there any news?! Please let us know...",
	} {
		if err := ValidateSentences(text); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
	for _, text := range []string{
		"", " \n ",
		"One is here. Two is here. Three is here.",
		"One is here.Two is here.Three is here.",
		"One is here! Two is here? and three",
		"First part\n\nSecond part\n\nThird part",
		"a\nb\nc\nd\ne\nf",
		strings.Repeat("word ", 120),
		"Dear Counsel, please send it.",
		"Hi Dana, any news?",
		"Counsel, please send it.",
		"Any news?\nRegards,\nPat",
		"Any news? Best regards, Pat",
		"Any news?\nThank you,\nPat",
		"Any news? Best, Pat",
		"Any news? Sincerely",
	} {
		if ValidateSentences(text) == nil {
			t.Errorf("accepted %q", text)
		}
	}
}

func TestKeys(t *testing.T) {
	must := func(k string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	p := Person{ContactID: "7", Name: "Dana Reyes"}
	keys := []string{
		must(ReminderDraftKey("f", "m", "t", date("2026-12-23"))),
		must(ReminderDraftKey("f", "m", "t", date("2026-12-24"))),
		must(ReminderDraftKey("g", "m", "t", date("2026-12-23"))),
		must(ReminderDraftKey("f", "n", "t", date("2026-12-23"))), // the same thread id in another mailbox
		must(ReplyDraftKey("f", "t")),
		must(LabelKey("f", "t", core.LabelTaskDraft)),
		must(LabelKey("f", "t", core.LabelEmailReplies)),
		must(CallTaskKey("f", "t", p, date("2026-12-14"))),
		must(CallTaskKey("f", "t", p, date("2026-12-21"))),
		must(Key("x", map[string]string{"a": "1", "b": "2"})),
		must(Key("x", map[string]string{"a": `1","b":"2`})),
	}
	slices.Sort(keys)
	if len(slices.Compact(keys)) != 11 {
		t.Error("two different actions share a key")
	}
	// Stored keys must keep working after an upgrade, so the exact value is pinned.
	if got := must(ReplyDraftKey("f", "t")); got != "17d0369322a600512300d41e24cd4f6297efb50d2baa4b775a42793f8d7990e4" {
		t.Errorf("key is not stable: %s", got)
	}
	renamed := p
	renamed.Name = "Dana Reyes-Ito"
	if must(CallTaskKey("f", "t", p, date("2026-12-14"))) != must(CallTaskKey("f", "t", renamed, date("2026-12-14"))) {
		t.Error("renaming a contact changed the call task key")
	}
	for _, err := range []error{
		second(ReplyDraftKey("f", "")), second(ReminderDraftKey("f", "m", "t", core.Date{})),
		second(CallTaskKey("f", "m", Person{}, date("2026-12-14"))), second(CallTaskKey("f", "m", p, core.Date{})), second(Key("", nil)),
	} {
		if err == nil {
			t.Error("a key with a missing part was accepted")
		}
	}
}

func second(_ string, err error) error { return err }
