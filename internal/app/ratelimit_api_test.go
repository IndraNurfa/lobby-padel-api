package app

// The general API limit and the limits on the two emailed-token endpoints
// (LLD 04 section 5).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// from sends one request from the address ip and returns the answer.
func (h *authHarness) from(ip, method, path, token, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), method, "http://localhost:8080"+path, strings.NewReader(body))
	req.RemoteAddr = ip + ":40000"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.a.Router.ServeHTTP(rec, req)
	return rec
}

// spend makes n requests that must not be limited, then one that must be.
func (h *authHarness) spend(n int, ip, method, path, body string) {
	h.t.Helper()
	for i := 1; i <= n; i++ {
		if rec := h.from(ip, method, path, "", body); rec.Code == http.StatusTooManyRequests {
			h.t.Fatalf("%s %s: request %d of %d was limited", method, path, i, n)
		}
	}
	rec := h.from(ip, method, path, "", body)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		h.t.Fatalf("%s %s: request %d = %d, want 429 with Retry-After", method, path, n+1, rec.Code)
	}
}

func TestGeneralAPILimit(t *testing.T) {
	h := newAuthHarness(t)
	player := h.player("dewi@example.test")

	const ip = "203.0.113.7"
	h.spend(300, ip, "GET", "/v1/courts", "")
	h.from(ip, "GET", "/v1/courts", "", "")

	if rec := h.from("203.0.113.8", "GET", "/v1/courts", "", ""); rec.Code != http.StatusOK {
		t.Errorf("another address = %d, want 200", rec.Code)
	}
	// A signed-in user is counted by account, not by the shared address.
	if rec := h.from(ip, "GET", "/v1/me", player.Access, ""); rec.Code != http.StatusOK {
		t.Errorf("signed in from a limited address = %d, want 200", rec.Code)
	}
	// Health checks and Midtrans are not counted here.
	if rec := h.from(ip, "GET", "/healthz", "", ""); rec.Code != http.StatusOK {
		t.Errorf("healthz = %d, want 200", rec.Code)
	}
	if rec := h.from(ip, "POST", "/v1/payments/midtrans/notification", "", "{}"); rec.Code == http.StatusTooManyRequests {
		t.Error("the webhook has its own limit")
	}

	var events int
	if err := h.db.QueryRowContext(context.Background(),
		`SELECT count(*) FROM system_events WHERE type = 'RATE_LIMIT_LOCKOUT' AND details->>'scope' = 'api'`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 1 {
		t.Errorf("lockout events = %d, want 1", events)
	}
}

func TestEmailedTokenEndpointLimits(t *testing.T) {
	h := newAuthHarness(t)
	h.spend(20, "203.0.113.10", "POST", "/v1/auth/verify-email", `{"token":"no-such-token"}`)
	h.spend(10, "203.0.113.11", "POST", "/v1/auth/password/reset", `{"token":"no-such-token","new_password":"kopi-susu-sore"}`)
}
