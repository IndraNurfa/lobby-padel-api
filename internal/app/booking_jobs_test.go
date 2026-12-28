package app

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/booking"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
)

// Every email this build requests reaches the mailer with its data: the
// development allow-list is empty, so the mailer's refusal is the success
// signal. A missing loader or recipient fails differently.
func TestWorkerAddressesBookingAndAccountEmails(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a, _ := h.player()
	confirm := func(court int) uuid.UUID {
		id := uuid.MustParse(h.book(a, h.courts[court], wib(26, 10), 1, 201, "")["id"].(string))
		if err := h.a.Bookings.Confirm(ctx, id, booking.ActorWebhook); err != nil {
			t.Fatal(err)
		}
		return id
	}
	cancelled := confirm(0) // booking_confirmed, then booking_cancelled
	h.call("admin", "POST", "/v1/admin/bookings/"+cancelled.String()+"/cancel", `{"reason":"r"}`, 200)
	abandoned := h.pay(3) // booking.cancelled, then payment:cancel_midtrans
	h.call(abandoned.player, "POST", "/v1/bookings/"+abandoned.booking+"/cancel", "", 200)
	late := h.pay(3) // payment_late
	h.notify(midtransNote(late, "settlement", "1.00"), 200)
	h.mid.set(func() { h.mid.statuses[abandoned.id] = midtransNote(abandoned, "pending", abandoned.amount) })
	confirm(1) // booking_reminder
	h.book(a, h.courts[2], wib(26, 10), 1, 201, "")
	h.clk.Set(wib(25, 12))
	if _, err := h.a.Bookings.ExpireHolds(ctx); err != nil { // payment_expired
		t.Fatal(err)
	}
	if err := h.a.Bookings.SendReminders(ctx); err != nil {
		t.Fatal(err)
	}
	h.call("", "POST", "/v1/auth/register", `{"email":"new@example.test","full_name":"Sari","password":"correct-horse-battery-9"}`, 202)

	cfg := func(role config.Role) *config.Config {
		c, err := config.Load(role, func(k string) string { return h.env[k] })
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	run, cancel := context.WithCancel(ctx)
	w, err := NewWorker(run, cfg(config.RoleWorker), testLogger(&bytes.Buffer{}))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewScheduler(run, cfg(config.RoleScheduler), testLogger(&bytes.Buffer{}))
	if err != nil {
		t.Fatal(err)
	}
	// The outbox rows carry the fake clock; make them due for the real one.
	h.exec(`UPDATE outbox_events SET available_at = now()`)
	done := make(chan error, 2)
	go func() { done <- w.Run(run) }()
	go func() { done <- s.Run(run) }()

	const query = `SELECT coalesce(string_agg(DISTINCT template || ': ' || coalesce(last_error,'not tried'), '; '), '')
		FROM email_deliveries`
	want := "booking_cancelled: R; booking_confirmed: R; booking_reminder: R; payment_expired: R; payment_late: R; verify_email: R"
	want = strings.ReplaceAll(want, "R", "recipient not in the development allow-list")
	got := ""
	cancels := func() (n int) {
		h.mid.set(func() { n = len(h.mid.cancels) })
		return n
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && (got != want || cancels() == 0); time.Sleep(200 * time.Millisecond) {
		got = h.scalar(query)
	}
	if cancels() != 1 {
		t.Errorf("midtrans cancel calls = %d", cancels())
	}
	if got != want {
		t.Errorf("deliveries = %s", got)
	}
	cancel()
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}
