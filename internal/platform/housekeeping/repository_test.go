package housekeeping

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

func TestPurgesKeepWhatIsStillNeeded(t *testing.T) {
	d := testdb.Open(t, true)
	store, err := db.Open(context.Background(), d.AppURL, db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	admin := d.Connect(t, d.AdminURL)
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	user := uuid.New()
	exec(`INSERT INTO users (id, email, full_name, password_hash, role, status) VALUES ($1,'a@example.test','a','x','PLAYER','ACTIVE')`, user)
	day := 24 * time.Hour
	session := func(expires time.Time, revoked *time.Time) {
		exec(`INSERT INTO sessions (id, user_id, access_token_hmac, access_expires_at, absolute_expires_at, revoked_at)
			VALUES ($1,$2,'x',$3,$3,$4)`, uuid.New(), user, expires, revoked)
	}
	longAgo, recently := now.Add(-31*day), now.Add(-29*day)
	session(now.Add(-8*day), nil)    // goes: expired over 7 days ago
	session(now.Add(-6*day), nil)    // stays
	session(now.Add(day), &longAgo)  // goes: revoked over 30 days ago
	session(now.Add(day), &recently) // stays
	for _, age := range []time.Duration{25 * time.Hour, 23 * time.Hour} {
		exec(`INSERT INTO idempotency_keys (user_id, key, request_hash, status, created_at) VALUES ($1,$2,'x','DONE',$3)`,
			user, uuid.New(), now.Add(-age))
	}

	r := New(store, clock.NewFake(now))
	if err := r.Sessions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.IdempotencyKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	var sessions, keys int
	if err := admin.QueryRow(`SELECT (SELECT count(*) FROM sessions), (SELECT count(*) FROM idempotency_keys)`).Scan(&sessions, &keys); err != nil {
		t.Fatal(err)
	}
	if sessions != 2 || keys != 1 {
		t.Errorf("left %d sessions and %d keys, want 2 and 1", sessions, keys)
	}
}
