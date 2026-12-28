package problem

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, rec.Body.String())
	}
	return m
}

func TestCatalogueMatchesDocumentedStatuses(t *testing.T) {
	want := map[Code]int{
		BadRequest: 400, Unauthenticated: 401, InvalidCredentials: 401, Forbidden: 403,
		EmailNotVerified: 403, AccountSuspended: 403, NotFound: 404, SlotUnavailable: 409,
		RequestInProgress: 409, RefreshInProgress: 409, BookingNotCancellable: 409,
		BookingStarted: 409, BookingNotPayable: 409, HoldLimitReached: 409,
		RefundAlreadyResolved: 409, PaymentAlreadyReview: 409, RefundNotResolved: 409, TokenInvalidOrExpired: 410,
		ValidationFailed: 422, IdempotencyKeyReused: 422, OutsideOpeningHours: 422,
		TooSoon: 422, TooFar: 422, InThePast: 422, RateLimited: 429,
		PaymentProviderError: 502, ServiceUnavailable: 503, Internal: 500,
	}
	if len(Codes()) != len(want) {
		t.Fatalf("catalogue has %d codes, spec has %d", len(Codes()), len(want))
	}
	for c, s := range want {
		if c.Status() != s {
			t.Errorf("%s: status %d, want %d", c, c.Status(), s)
		}
		p, _ := From(New(c, "x"), "r")
		if p.Title == "" || p.Type == "" {
			t.Errorf("%s: missing title or type", c)
		}
	}
}

func TestWriteShape(t *testing.T) {
	rec := httptest.NewRecorder()
	_ = Write(rec, New(SlotUnavailable, "Court 3 is not available for the requested time."), "req-123")
	if rec.Code != http.StatusConflict {
		t.Errorf("status %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("content-type %q", ct)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("missing no-store")
	}
	m := decode(t, rec)
	for k, v := range map[string]any{
		"type":       "https://lobbypadel.example/problems/slot-unavailable",
		"title":      "Slot unavailable",
		"status":     float64(409),
		"code":       "SLOT_UNAVAILABLE",
		"detail":     "Court 3 is not available for the requested time.",
		"request_id": "req-123",
	} {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
	if _, ok := m["errors"]; ok {
		t.Error("errors must be absent outside validation failures")
	}
}

func TestValidationListsAllFields(t *testing.T) {
	rec := httptest.NewRecorder()
	_ = Write(rec, Validation(
		FieldError{"email", "INVALID", "Enter a valid email."},
		FieldError{"password", "PASSWORD_TOO_SHORT", "Use at least 8 characters."},
	), "r")
	if rec.Code != 422 {
		t.Fatalf("status %d", rec.Code)
	}
	errs, _ := decode(t, rec)["errors"].([]any)
	if len(errs) != 2 {
		t.Fatalf("errors: %v", errs)
	}
	first := errs[0].(map[string]any)
	if first["field"] != "email" || first["code"] != "INVALID" {
		t.Errorf("first error: %v", first)
	}
}

func TestUnexpectedErrorsDoNotLeak(t *testing.T) {
	secret := `pq: password authentication failed for user "app" at 10.0.0.5:5432`
	for name, err := range map[string]error{
		"plain":   errors.New(secret),
		"wrapped": fmt.Errorf("repo: %w", errors.New(secret)),
		"unknown": &Error{Code: "NOT_IN_CATALOGUE", Detail: secret},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			ae := Write(rec, err, "req-9")
			if rec.Code != 500 {
				t.Errorf("status %d", rec.Code)
			}
			body := rec.Body.String()
			for _, leak := range []string{"password", "10.0.0.5", "pq:", "NOT_IN_CATALOGUE"} {
				if strings.Contains(body, leak) {
					t.Errorf("body leaks %q: %s", leak, body)
				}
			}
			m := decode(t, rec)
			if m["code"] != "INTERNAL" || m["request_id"] != "req-9" {
				t.Errorf("body: %v", m)
			}
			if ae.Cause == nil || !strings.Contains(ae.Error(), "password") && name != "unknown" {
				t.Errorf("the cause must be kept for logging: %v", ae)
			}
		})
	}
}

func TestCauseIsNeverSerialized(t *testing.T) {
	rec := httptest.NewRecorder()
	_ = Write(rec, Wrap(ServiceUnavailable, "Try again shortly.", errors.New("dial tcp 10.1.2.3:6379: refused")), "r")
	if strings.Contains(rec.Body.String(), "10.1.2.3") {
		t.Errorf("cause leaked: %s", rec.Body.String())
	}
	if rec.Code != 503 {
		t.Errorf("status %d", rec.Code)
	}
}

func TestRetryAfter(t *testing.T) {
	rec := httptest.NewRecorder()
	_ = Write(rec, RateLimit(90*time.Second+time.Millisecond), "r")
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "91" {
		t.Errorf("status %d retry-after %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	rec = httptest.NewRecorder()
	_ = Write(rec, New(SlotUnavailable, ""), "r")
	if rec.Header().Get("Retry-After") != "" {
		t.Error("Retry-After only belongs on 429")
	}
}

func TestErrorsIsAndAs(t *testing.T) {
	base := New(SlotUnavailable, "taken")
	wrapped := fmt.Errorf("booking: %w", base)
	if !errors.Is(wrapped, New(SlotUnavailable, "")) {
		t.Error("errors.Is must match on code")
	}
	if errors.Is(wrapped, New(NotFound, "")) {
		t.Error("different codes must not match")
	}
	p, _ := From(wrapped, "r")
	if p.Code != SlotUnavailable {
		t.Errorf("wrapped application error lost: %v", p.Code)
	}
	cause := errors.New("db")
	if !errors.Is(Wrap(Internal, "", cause), cause) {
		t.Error("Unwrap must expose the cause")
	}
}
