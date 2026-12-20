package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func newTestLogger(buf *bytes.Buffer) *slog.Logger {
	return New(buf, Options{Level: slog.LevelDebug, Service: "api", Version: "test"})
}

func lastLine(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil {
		t.Fatalf("not json: %v\n%s", err, buf.String())
	}
	return m
}

func TestStandardFields(t *testing.T) {
	var buf bytes.Buffer
	ctx := WithTrace(WithRequestID(context.Background(), "req-1"), "trace-1", "span-1")
	newTestLogger(&buf).InfoContext(ctx, "hello", "route", "/v1/venue", "status", 200)
	m := lastLine(t, &buf)
	for k, want := range map[string]any{
		"service": "api", "version": "test", "msg": "hello", "level": "INFO",
		"request_id": "req-1", "trace_id": "trace-1", "span_id": "span-1",
		"route": "/v1/venue", "status": float64(200),
	} {
		if m[k] != want {
			t.Errorf("%s = %v, want %v", k, m[k], want)
		}
	}
	if _, ok := m["time"]; !ok {
		t.Error("missing time")
	}
}

func TestNoContextIdsWhenAbsent(t *testing.T) {
	var buf bytes.Buffer
	newTestLogger(&buf).Info("x")
	m := lastLine(t, &buf)
	for _, k := range []string{"request_id", "trace_id", "span_id"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s should be absent", k)
		}
	}
}

// The redaction test required by LLD 08 section 4: every known sensitive key
// must be masked, whatever its casing, nesting or position.
func TestSensitiveKeysAreRedacted(t *testing.T) {
	keys := []string{
		"password", "new_password", "current_password", "Password",
		"access_token", "refresh_token", "token", "verification_token",
		"secret", "client_secret", "jwt_secret",
		"Authorization", "authorization", "cookie", "Set-Cookie",
		"api_key", "apikey", "server_key", "midtrans_server_key",
		"hmac", "token_hmac", "signature", "signature_key",
		"phone", "phone_number", "customer_phone",
		"email", "user_email", "Email",
		"body", "request_body", "response_body", "payload", "webhook_payload",
		"credentials", "database_url", "redis_url", "dsn",
	}
	const secret = "sentinel-must-not-appear"
	for _, k := range keys {
		var buf bytes.Buffer
		l := newTestLogger(&buf)
		l.Info("m", k, secret)
		l.Info("m", slog.Group("req", slog.String(k, secret)))
		l.With(k, secret).Info("m")
		if strings.Contains(buf.String(), secret) {
			t.Errorf("key %q leaked its value: %s", k, buf.String())
		}
		if !strings.Contains(buf.String(), Redacted) {
			t.Errorf("key %q was not marked redacted", k)
		}
	}
}

func TestSafeKeysAreKept(t *testing.T) {
	var buf bytes.Buffer
	newTestLogger(&buf).Info("m",
		"user_id", "u1", "session_id", "s1", "booking_id", "b1", "payment_id", "p1",
		"email_hash", "ab12cd", "request_id_ext", "x", "route", "/v1/me", "duration_ms", 12)
	m := lastLine(t, &buf)
	for _, k := range []string{"user_id", "session_id", "booking_id", "payment_id", "email_hash", "route", "duration_ms"} {
		if v, _ := m[k].(string); v == Redacted {
			t.Errorf("%s must not be redacted", k)
		}
	}
	if m["email_hash"] != "ab12cd" {
		t.Errorf("email_hash = %v", m["email_hash"])
	}
}

func TestIsSensitiveKey(t *testing.T) {
	for k, want := range map[string]bool{
		"password": true, "X-Api-Key": false, "api_key": true, "email_hash": false,
		"user_id": false, "token_id": false, "Token": true, "status": false,
	} {
		if got := IsSensitiveKey(k); got != want {
			t.Errorf("IsSensitiveKey(%q) = %v, want %v", k, got, want)
		}
	}
}

func TestLevels(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, Options{Level: ParseLevel("warn"), Service: "api"})
	l.Info("hidden")
	l.Warn("shown")
	if strings.Contains(buf.String(), "hidden") || !strings.Contains(buf.String(), "shown") {
		t.Errorf("level filtering wrong: %s", buf.String())
	}
	for in, want := range map[string]slog.Level{
		"debug": slog.LevelDebug, "INFO": slog.LevelInfo, "error": slog.LevelError, "": slog.LevelInfo, "nope": slog.LevelInfo,
	} {
		if got := ParseLevel(in); got != want {
			t.Errorf("ParseLevel(%q) = %v", in, got)
		}
	}
}
