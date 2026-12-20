package config

import "log/slog"

// Secret holds a sensitive string. It never prints its value through fmt,
// slog or JSON; call Reveal at the single point of use.
type Secret struct{ v string }

// NewSecret wraps a value.
func NewSecret(v string) Secret { return Secret{v: v} }

// Reveal returns the raw value.
func (s Secret) Reveal() string { return s.v }

// IsZero reports whether the secret is empty.
func (s Secret) IsZero() bool { return s.v == "" }

// String implements fmt.Stringer.
func (Secret) String() string { return "[REDACTED]" }

// GoString implements fmt.GoStringer (the %#v verb).
func (Secret) GoString() string { return "[REDACTED]" }

// MarshalText keeps the value out of JSON and text encodings.
func (Secret) MarshalText() ([]byte, error) { return []byte("[REDACTED]"), nil }

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue("[REDACTED]") }
