package core

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestDate(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}

	// The calendar date depends on the firm's timezone, not on UTC.
	lateEvening := time.Date(2026, 12, 24, 3, 30, 0, 0, time.UTC) // 10:30 PM on Dec 23 in New York
	if got := On(lateEvening, newYork); got != MustDate("2026-12-23") {
		t.Errorf("On = %s, want 2026-12-23", got)
	}

	// Clocks go back on Nov 1, 2026 and forward on Mar 8, 2026. The date is still the local date.
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC), "2026-11-01"}, // 1:30 AM EDT, before the change
		{time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC), "2026-11-01"}, // 1:30 AM EST, after the change
		{time.Date(2026, 3, 8, 6, 59, 0, 0, time.UTC), "2026-03-08"},  // 1:59 AM EST
		{time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC), "2026-03-08"},   // 3:00 AM EDT
		{time.Date(2026, 3, 8, 4, 59, 0, 0, time.UTC), "2026-03-07"},  // 11:59 PM EST the day before
	} {
		if got := On(c.at, newYork).String(); got != c.want {
			t.Errorf("On(%s) = %s, want %s", c.at.Format(time.RFC3339), got, c.want)
		}
	}

	// 9:00 in New York is a different UTC hour in winter and in summer.
	if got := MustDate("2026-12-23").At(9, 0, newYork).UTC().Hour(); got != 14 {
		t.Errorf("9:00 EST is %d:00 UTC, want 14", got)
	}
	if got := MustDate("2026-07-01").At(9, 0, newYork).UTC().Hour(); got != 13 {
		t.Errorf("9:00 EDT is %d:00 UTC, want 13", got)
	}

	d := MustDate("2026-12-31")
	if got := d.AddDays(1).String(); got != "2027-01-01" {
		t.Errorf("AddDays over a year end = %s", got)
	}
	if !MustDate("2026-12-22").Before(d) || !d.After(MustDate("2026-12-22")) || !d.Equal(MustDate("2026-12-31")) {
		t.Error("date comparison is wrong")
	}
	if MustDate("2026-12-23").Weekday() != time.Wednesday {
		t.Error("Dec 23, 2026 is a Wednesday")
	}

	// A timestamp keeps its date part as written; nothing shifts it into another day.
	if got, err := ParseDate("2026-12-24T00:00:00Z"); err != nil || got.String() != "2026-12-24" {
		t.Errorf("ParseDate of a timestamp = %s, %v", got, err)
	}
	if _, err := ParseDate("24/12/2026"); err == nil {
		t.Error("a malformed date was accepted")
	}
}

func TestSecretNeverPrints(t *testing.T) {
	s := NewSecret("sk-real-key")
	text, _ := s.MarshalText()
	for _, shown := range []string{s.String(), s.GoString(), s.LogValue().String(), string(text)} {
		if shown != "[redacted]" {
			t.Errorf("a secret printed as %q", shown)
		}
	}
	if s.Reveal() != "sk-real-key" || s.IsEmpty() {
		t.Error("Reveal lost the value")
	}
	if !NewSecret("").IsEmpty() || !(Secret{}).IsEmpty() || (Secret{}).Reveal() != "" {
		t.Error("an empty secret is not empty")
	}

	// fmt cannot call String on a value in an unexported field. The secret must stay hidden
	// there too, in every way a struct gets printed, logged or encoded.
	type exported struct{ Key Secret }
	type unexported struct{ key Secret }
	var logged bytes.Buffer
	for _, holder := range []any{s, &s, exported{s}, unexported{s}, &unexported{s}, []unexported{{s}}, map[string]unexported{"a": {s}}} {
		encoded, _ := json.Marshal(holder)
		slog.New(slog.NewTextHandler(&logged, nil)).Info("x", "holder", holder)
		slog.New(slog.NewJSONHandler(&logged, nil)).Info("x", "holder", holder)
		shown := string(encoded) + logged.String()
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			shown += fmt.Sprintf(verb, holder)
		}
		if strings.Contains(shown, "sk-real-key") || strings.Contains(shown, hex.EncodeToString([]byte("sk-real-key"))) {
			t.Errorf("a secret inside %T was printed: %s", holder, shown)
		}
	}
}
