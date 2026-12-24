package app

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
)

// The worker must be able to address a verification link. The development
// allow-list is empty, so the mailer's refusal shows the recipient was found.
func TestWorkerAddressesVerificationEmail(t *testing.T) {
	h := newHarness(t)
	h.call("", "POST", "/v1/auth/register", `{"email":"new@example.test","full_name":"Sari","password":"correct-horse-battery-9"}`, 202)
	c, err := config.Load(config.RoleWorker, func(k string) string { return h.env[k] })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w, err := NewWorker(ctx, c, testLogger(&bytes.Buffer{}))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	const want = "recipient not in the development allow-list"
	got := ""
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && got != want; time.Sleep(100 * time.Millisecond) {
		got = h.scalar(`SELECT coalesce(max(last_error), '') FROM email_deliveries WHERE template = 'verify_email'`)
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if got != want {
		t.Errorf("verification email: %q", got)
	}
}
