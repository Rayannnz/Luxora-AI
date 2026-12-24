package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// A due date that cannot be read must be an error, so that the task goes to a person (PRD FR-03)
// and is not taken for another day.
func TestParseDateRefusesWhatIsNotADate(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		{"a leap day", "2028-02-29", "2028-02-29"},
		{"a leap day in another year", "2027-02-29", ""},
		{"the last of April", "2026-04-30", "2026-04-30"},
		{"one day more", "2026-04-31", ""},
		{"the first month", "2026-01-01", "2026-01-01"},
		{"month zero", "2026-00-10", ""},
		{"month thirteen", "2026-13-01", ""},
		{"day zero", "2026-12-00", ""},
		{"no leading zeros", "2026-1-5", ""},
		{"nothing", "", ""},
		{"spaces around", " 2026-12-24", ""},
		// The date is kept as written, whatever the offset says.
		{"late evening with an offset", "2026-12-24T23:30:00-05:00", "2026-12-24"},
		{"early morning with an offset", "2026-12-24T00:30:00+05:00", "2026-12-24"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := ParseDate(c.text)
			if c.want == "" {
				if err == nil || !got.IsZero() {
					t.Errorf("ParseDate(%q) = %s, %v; want an error and no date", c.text, got, err)
				}
			} else if err != nil || got.String() != c.want {
				t.Errorf("ParseDate(%q) = %s, %v; want %s", c.text, got, err, c.want)
			}
		})
	}
}

func TestAddDaysCrossesEveryKindOfBorder(t *testing.T) {
	for _, c := range []struct {
		from string
		days int
		want string
	}{
		{"2026-12-24", 0, "2026-12-24"},
		{"2027-01-01", -1, "2026-12-31"},
		{"2027-02-28", 1, "2027-03-01"},
		{"2028-02-28", 1, "2028-02-29"},
		{"2028-03-01", -1, "2028-02-29"},
		{"2026-04-30", 1, "2026-05-01"},
		{"2026-12-21", 60, "2027-02-19"},
		// The days on which New York's clocks change have 23 and 25 hours. A date does not care.
		{"2026-03-07", 2, "2026-03-09"},
		{"2026-10-31", 2, "2026-11-02"},
	} {
		if got := MustDate(c.from).AddDays(c.days).String(); got != c.want {
			t.Errorf("%s and %d days = %s, want %s", c.from, c.days, got, c.want)
		}
	}
}

func TestDatesAreComparedByTheCalendar(t *testing.T) {
	order := []string{"2025-12-31", "2026-01-31", "2026-02-01", "2026-02-02", "2027-01-01"}
	for i, a := range order {
		for j, b := range order {
			x, y := MustDate(a), MustDate(b)
			if x.Before(y) != (i < j) || x.After(y) != (i > j) || x.Equal(y) != (i == j) {
				t.Errorf("%s and %s: before %t, after %t, equal %t", a, b, x.Before(y), x.After(y), x.Equal(y))
			}
		}
	}
}

// The same moment is a different day for firms in different places.
func TestTheDateDependsOnTheFirmsTimezone(t *testing.T) {
	moment := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	for timezone, want := range map[string]string{
		"America/New_York": "2026-12-23", "America/Los_Angeles": "2026-12-23", "Europe/London": "2026-12-24",
		"Asia/Karachi": "2026-12-24", "Pacific/Kiritimati": "2026-12-24",
	} {
		loc, err := Firm{ID: "f", Timezone: timezone}.Location()
		if err != nil {
			t.Fatal(err)
		}
		// Which zone the moment was written down in changes nothing.
		for _, m := range []time.Time{moment, moment.In(time.FixedZone("", 5*3600)), moment.In(loc)} {
			if got := On(m, loc).String(); got != want {
				t.Errorf("%s: %s, want %s", timezone, got, want)
			}
		}
	}
	if _, err := (Firm{ID: "firm-7", Timezone: "Nowhere/Land"}).Location(); err == nil ||
		!strings.Contains(err.Error(), "firm-7") || !strings.Contains(err.Error(), "Nowhere/Land") {
		t.Errorf("an unknown timezone: %v, want an error that names the firm and the timezone", err)
	}
}

// The daily report and a proposed call task keep dates as JSON, and the web app reads them.
func TestDateInJSON(t *testing.T) {
	type holder struct {
		Due  Date  `json:"due"`
		None *Date `json:"none"`
	}
	encoded, err := json.Marshal(holder{Due: MustDate("2027-01-05")})
	if err != nil || string(encoded) != `{"due":"2027-01-05","none":null}` {
		t.Fatalf("%s, %v", encoded, err)
	}
	var back holder
	if err := json.Unmarshal(encoded, &back); err != nil || back.Due != MustDate("2027-01-05") || back.None != nil {
		t.Errorf("read back as %+v, %v", back, err)
	}
	kept := holder{Due: MustDate("2026-12-24")}
	if err := json.Unmarshal([]byte(`{"due":"soon"}`), &kept); err == nil || kept.Due != MustDate("2026-12-24") {
		t.Errorf("a wrong date: %+v, %v; want an error, and the old date kept", kept, err)
	}
}

// What a database column can hold, and what it can give back.
func TestDateInTheDatabase(t *testing.T) {
	if v, err := (Date{}).Value(); v != nil || err != nil {
		t.Errorf("no date is stored as %v, %v; want null", v, err)
	}
	if v, err := MustDate("2026-12-24").Value(); v != "2026-12-24" || err != nil {
		t.Errorf("stored as %v, %v", v, err)
	}
	want := MustDate("2026-12-24")
	// A driver may give a date column as midnight in any zone. The day must not move.
	for _, src := range []any{"2026-12-24", []byte("2026-12-24"), time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 24, 0, 0, 0, 0, time.FixedZone("", 5*3600))} {
		var got Date
		if err := got.Scan(src); err != nil || got != want {
			t.Errorf("%T: %s, %v", src, got, err)
		}
	}
	got := want
	if err := got.Scan(nil); err != nil || !got.IsZero() {
		t.Errorf("null: %s, %v; want no date", got, err)
	}
	if err := got.Scan(20261224); err == nil {
		t.Error("a number was read as a date")
	}
}

// A secret inside an error, a map key, a nested struct and a log group stays hidden, and the
// answer to a question about it does not give it away either.
func TestSecretStaysHiddenInErrorsAndLogs(t *testing.T) {
	const real = "ya29.real-token"
	secret := NewSecret(real)
	var log strings.Builder
	logger := slog.New(slog.NewJSONHandler(&log, nil)).With("token", secret)
	logger.WithGroup("g").Error("failed", "error", fmt.Errorf("calling with %v: %w", secret, errors.New("refused")),
		slog.Group("inner", "key", secret, "keys", []Secret{secret}, "by", map[Secret]string{secret: "x"}))
	shown := log.String() + fmt.Errorf("%v %s %q %x %X %+v %#v %d", secret, secret, secret, secret, secret, secret, secret, secret).Error()
	encoded, err := json.Marshal(map[string]any{"a": secret, "b": []Secret{secret}, "c": map[Secret]int{secret: 1}, "d": &secret})
	if err != nil {
		t.Fatal(err)
	}
	shown += string(encoded)
	for _, form := range []string{real, "ya29", fmt.Sprintf("%x", real), fmt.Sprintf("%X", real)} {
		if strings.Contains(shown, form) {
			t.Errorf("the secret was shown as %q: %s", form, shown)
		}
	}
	if !strings.Contains(string(encoded), `"a":"[redacted]"`) {
		t.Errorf("JSON: %s", encoded)
	}
	// An empty one looks the same, so a log does not say whether there is a key.
	if fmt.Sprint(NewSecret("")) != fmt.Sprint(secret) {
		t.Error("an empty secret prints differently")
	}
}

// Clio's custom fields and roles are free text that every firm writes in its own way (PRD FR-02).
func TestReadingAMatter(t *testing.T) {
	m := Matter{CustomFields: []CustomField{{Name: " Dead ", Value: "Yes"}, {Name: "TITLE COMPANY", Value: ""}, {Name: "DEAD", Value: "second"}}}
	for _, c := range []struct {
		name, value string
		found       bool
	}{{"DEAD", "Yes", true}, {"dead  ", "Yes", true}, {"title company", "", true}, {"DEAD?", "", false}, {"BANK CLOSING", "", false}} {
		if value, found := m.Field(c.name); value != c.value || found != c.found {
			t.Errorf("Field(%q) = %q, %t", c.name, value, found)
		}
	}
	for status, closed := range map[string]bool{"Closed": true, " closed ": true, "CLOSED": true, "Open": false, "Pending": false, "": false, "Not closed": false} {
		if (Matter{Status: status}).IsClosed() != closed {
			t.Errorf("status %q: closed is %t", status, !closed)
		}
	}
	for email, domain := range map[string]string{" Dana@Pike-Law.Example ": "pike-law.example", "dana": "", "": "", "dana@": ""} {
		if got := (Address{Email: email}).Domain(); got != domain {
			t.Errorf("domain of %q = %q", email, got)
		}
	}
}
