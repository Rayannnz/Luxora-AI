package core

import (
	"log/slog"
	"time"
)

// Clock tells the time. Code that decides anything from the current time takes a Clock, so
// tests can pin it to a daylight-saving day or to one minute before closing.
type Clock interface {
	Now() time.Time
}

// SystemClock is the real time.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now() }

// FixedClock always returns T.
type FixedClock struct{ T time.Time }

func (c FixedClock) Now() time.Time { return c.T }

// Secret is a value that must never reach a log or an error message: an OAuth token, an AI
// key, a session token. Printing or logging it shows "[redacted]". Call Reveal to use it.
//
// It wraps a pointer on purpose. fmt cannot call String on a value held in an unexported
// struct field, so a plain string type prints in the clear there. A pointer prints as an
// address wherever it sits.
type Secret struct{ value *string }

// NewSecret wraps a value. An empty value gives the zero Secret.
func NewSecret(value string) Secret {
	if value == "" {
		return Secret{}
	}
	return Secret{&value}
}

func (Secret) String() string       { return "[redacted]" }
func (Secret) GoString() string     { return "[redacted]" }
func (Secret) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// MarshalText keeps a Secret out of JSON by accident.
func (Secret) MarshalText() ([]byte, error) { return []byte("[redacted]"), nil }

// Reveal returns the real value.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

// IsEmpty reports whether there is no value.
func (s Secret) IsEmpty() bool { return s.value == nil }
