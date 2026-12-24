package outbox_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/outbox"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

type publisher struct {
	fail error
	n    int
}

func (p *publisher) Publish(context.Context, outbox.Event) error { p.n++; return p.fail }

func TestAFailedPublishBacksOffAndReportsStuckEvents(t *testing.T) {
	d := testdb.Open(t, true)
	store, err := db.Open(context.Background(), d.AppURL, db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	admin := d.Connect(t, d.AdminURL)
	clk := clock.NewFake(time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC))
	pub := &publisher{fail: errors.New("redis down")}
	relay := outbox.NewRelay(store, pub, audit.NewSystemEvents(store, clk), clk)
	if err := outbox.NewWriter(store, clk).Add(context.Background(), "x.happened", "x", uuid.New(), map[string]string{"id": "1"}); err != nil {
		t.Fatal(err)
	}
	run := func(wantPublished int) {
		t.Helper()
		if _, err := relay.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if pub.n != wantPublished {
			t.Fatalf("published %d times, want %d", pub.n, wantPublished)
		}
	}
	scalar := func(q string) (s string) {
		t.Helper()
		if err := admin.QueryRow(q).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	run(1)
	run(1) // backing off
	if got := scalar(`SELECT status||':'||attempts FROM outbox_events`); got != "PENDING:1" {
		t.Errorf("row = %s", got)
	}
	clk.Advance(6 * time.Minute)
	run(2)
	clk.Advance(time.Second)
	run(2)
	const stuck = `SELECT count(*)::text FROM system_events WHERE type='OUTBOX_STUCK'`
	if scalar(stuck) != "1" {
		t.Errorf("stuck events = %s, want one, not one per pass", scalar(stuck))
	}

	pub.fail = nil
	clk.Advance(time.Hour)
	run(3)
	if got := scalar(`SELECT status FROM outbox_events`); got != "SENT" {
		t.Errorf("status = %s", got)
	}
	clk.Advance(31 * 24 * time.Hour)
	if n, err := relay.Purge(context.Background()); err != nil || n != 1 {
		t.Errorf("purge = %d, %v", n, err)
	}
}
