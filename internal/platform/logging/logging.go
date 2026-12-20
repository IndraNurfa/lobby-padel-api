// Package logging builds the process logger: slog JSON to a writer with
// standard fields, request and trace ids taken from the context, and key-based
// redaction so secrets and personal data never reach the log stream.
package logging

import (
	"context"
	"io"
	"log/slog"
	"strings"
)

// Redacted replaces the value of a sensitive attribute.
const Redacted = "[REDACTED]"

// sensitiveFragments are matched case-insensitively as substrings of the
// attribute key (so "user_password" and "Authorization" are both caught).
var sensitiveFragments = []string{
	"password", "passwd", "secret", "token", "authorization", "cookie",
	"api_key", "apikey", "server_key", "hmac", "signature",
	"phone", "email", "body", "payload", "credential", "dsn", "database_url", "redis_url",
}

// IsSensitiveKey reports whether values logged under key must be redacted.
// Keys ending in _id or _hash are identifiers or short hashes and are allowed
// (for example email_hash, session_id).
func IsSensitiveKey(key string) bool {
	k := strings.ToLower(key)
	if strings.HasSuffix(k, "_id") || strings.HasSuffix(k, "_hash") {
		return false
	}
	for _, f := range sensitiveFragments {
		if strings.Contains(k, f) {
			return true
		}
	}
	return false
}

// Options configures New.
type Options struct {
	Level   slog.Level
	Service string // process role: api, worker, scheduler, ...
	Version string
}

// New returns a JSON logger writing to w.
func New(w io.Writer, o Options) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       o.Level,
		ReplaceAttr: redact,
	})
	base := slog.New(&contextHandler{Handler: h})
	return base.With("service", o.Service, "version", o.Version)
}

// ParseLevel maps the LOG_LEVEL setting to a slog level (default info).
func ParseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func redact(_ []string, a slog.Attr) slog.Attr {
	switch a.Key {
	case slog.TimeKey, slog.LevelKey, slog.MessageKey, slog.SourceKey:
		return a
	}
	if IsSensitiveKey(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	return a
}

type ctxKey int

const (
	requestIDKey ctxKey = iota
	traceKey
)

type trace struct{ traceID, spanID string }

// WithRequestID stores the request id so every log line in the request has it.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

// RequestID returns the request id stored by WithRequestID.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

// WithTrace stores trace and span ids for log correlation.
func WithTrace(ctx context.Context, traceID, spanID string) context.Context {
	return context.WithValue(ctx, traceKey, trace{traceID, spanID})
}

// contextHandler adds request_id, trace_id and span_id from the context.
type contextHandler struct{ slog.Handler }

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestID(ctx); id != "" {
		r.AddAttrs(slog.String("request_id", id))
	}
	if t, ok := ctx.Value(traceKey).(trace); ok {
		r.AddAttrs(slog.String("trace_id", t.traceID), slog.String("span_id", t.spanID))
	}
	return h.Handler.Handle(ctx, r)
}

func (h *contextHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return &contextHandler{Handler: h.Handler.WithAttrs(a)}
}

func (h *contextHandler) WithGroup(n string) slog.Handler {
	return &contextHandler{Handler: h.Handler.WithGroup(n)}
}
