package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A login that read the account before a suspension committed must not leave a
// session behind, which would work again after reactivation.
func TestLoginRacingSuspensionLeavesNoSession(t *testing.T) {
	h := newAuthHarness(t)
	h.player("dewi@example.test")
	h.exec(`UPDATE sessions SET revoked_at = now(), revoked_reason = 'ADMIN'`)

	tx, err := h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE users SET status='SUSPENDED', suspended_reason='r' WHERE email='dewi@example.test'`); err != nil {
		t.Fatal(err)
	}
	code := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/login",
			strings.NewReader(`{"email":"dewi@example.test","password":"`+goodPassword+`"}`))
		req.Header.Set("Content-Type", "application/json")
		code <- h.serve(req)
	}()
	for i := 0; h.scalar(`SELECT count(*)::text FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'`) == "0"; i++ {
		if i > 500 {
			t.Fatal("the login never waited for the suspension")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := <-code; got != http.StatusForbidden {
		t.Errorf("login = %d, want 403", got)
	}
	if got := h.scalar(`SELECT count(*)::text FROM sessions WHERE revoked_at IS NULL`); got != "0" {
		t.Errorf("live sessions = %s", got)
	}
}

// A login or password change that verified the old password before a reset
// committed must not get through afterwards.
func TestOldPasswordRacingAResetIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		path, body string
		want       int
	}{
		"login":  {"/v1/auth/login", `{"email":"dewi@example.test","password":"` + goodPassword + `"}`, http.StatusUnauthorized},
		"change": {"/v1/me/password", `{"current_password":"` + goodPassword + `","new_password":"another-long-passphrase-9"}`, http.StatusUnprocessableEntity},
	} {
		t.Run(name, func(t *testing.T) {
			h := newAuthHarness(t)
			access := h.player("dewi@example.test").Access
			before := h.scalar(`SELECT count(*)::text FROM sessions`)

			tx, err := h.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.Exec(`UPDATE users SET password_hash='set-by-the-reset' WHERE email='dewi@example.test'`); err != nil {
				t.Fatal(err)
			}
			code := make(chan int, 1)
			go func() {
				req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+access)
				code <- h.serve(req)
			}()
			for i := 0; h.scalar(`SELECT count(*)::text FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'`) == "0"; i++ {
				if i > 500 {
					t.Fatal("the request never waited for the reset")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if got := <-code; got != tc.want {
				t.Errorf("status = %d, want %d", got, tc.want)
			}
			if got := h.scalar(`SELECT password_hash FROM users WHERE email='dewi@example.test'`); got != "set-by-the-reset" {
				t.Error("the reset password was overwritten")
			}
			if got := h.scalar(`SELECT count(*)::text FROM sessions`); got != before {
				t.Errorf("sessions = %s, want %s", got, before)
			}
		})
	}
}
