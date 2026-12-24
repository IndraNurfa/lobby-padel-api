package app

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

// The wired scheduler relays an event and the wired worker handles it. No
// feature provides data for this template yet, so it ends as FAILED without
// ever reaching SMTP.
func TestSchedulerAndWorkerProcessAnEmailEvent(t *testing.T) {
	d := testdb.Open(t, true)
	mr := miniredis.RunT(t)
	vars := env(d.AppURL, "redis://"+mr.Addr()+"/0")
	cfg := func(role config.Role) *config.Config {
		c, err := config.Load(role, func(k string) string { return vars[k] })
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	admin := d.Connect(t, d.AdminURL)
	id := uuid.New()
	if _, err := admin.Exec(`INSERT INTO email_deliveries (id, template, dedupe_key, status) VALUES ($1,'booking_reminder','k','QUEUED')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(`INSERT INTO outbox_events (id, event_type, aggregate_type, aggregate_id, payload)
		VALUES ($1,'email.requested','email_delivery',$2::uuid,json_build_object('delivery_id',$2::text))`, uuid.New(), id); err != nil {
		t.Fatal(err)
	}

	var workerLogs, schedulerLogs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	w, err := NewWorker(ctx, cfg(config.RoleWorker), testLogger(&workerLogs))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewScheduler(ctx, cfg(config.RoleScheduler), testLogger(&schedulerLogs))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() { done <- w.Run(ctx) }()
	go func() { done <- s.Run(ctx) }()

	// A template with a data source gets as far as the mailer, which refuses
	// the address: nobody is on the allow-list.
	user, notice := uuid.New(), uuid.New()
	if _, err := admin.Exec(`INSERT INTO users (id, email, full_name, password_hash, role, status)
		VALUES ($1,'dewi@example.test','Dewi','x','PLAYER','ACTIVE')`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(`INSERT INTO email_deliveries (id, user_id, template, dedupe_key, status) VALUES ($1,$2,'already_registered','k2','QUEUED')`, notice, user); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(`INSERT INTO outbox_events (id, event_type, aggregate_type, aggregate_id, payload)
		VALUES ($1,'email.requested','email_delivery',$2::uuid,json_build_object('delivery_id',$2::text))`, uuid.New(), notice); err != nil {
		t.Fatal(err)
	}

	var got string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && got != "FAILED"; time.Sleep(100 * time.Millisecond) {
		if err := admin.QueryRow(`SELECT status FROM email_deliveries WHERE dedupe_key='k'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
	}
	if got != "FAILED" {
		t.Errorf("delivery = %s", got)
	}
	var reason string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && reason == ""; time.Sleep(100 * time.Millisecond) {
		if err := admin.QueryRow(`SELECT coalesce(last_error,'') FROM email_deliveries WHERE dedupe_key='k2'`).Scan(&reason); err != nil {
			t.Fatal(err)
		}
	}
	if reason != "recipient not in the development allow-list" {
		t.Errorf("already_registered = %q", reason)
	}
	cancel()
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("clean shutdown: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("process did not stop")
		}
	}
}
