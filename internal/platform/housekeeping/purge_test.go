package housekeeping

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/outbox"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

type fixture struct {
	t     *testing.T
	store *db.Store
	clock *clock.Fake
	exec  func(q string, args ...any)
	left  func(q string) string
}

func setup(t *testing.T) fixture {
	t.Helper()
	d := testdb.Open(t, true)
	store, err := db.Open(context.Background(), d.AppURL, db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	admin := d.Connect(t, d.AdminURL)
	return fixture{t: t, store: store, clock: clock.NewFake(time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)),
		exec: func(q string, args ...any) {
			t.Helper()
			if _, err := admin.Exec(q, args...); err != nil {
				t.Fatal(err)
			}
		},
		left: func(q string) (s string) {
			t.Helper()
			if err := admin.QueryRow(q).Scan(&s); err != nil {
				t.Fatal(err)
			}
			return s
		}}
}

func (f fixture) user() uuid.UUID {
	id := uuid.New()
	f.exec(`INSERT INTO users (id, email, full_name, password_hash, role, status) VALUES ($1,$2,'a','x','PLAYER','ACTIVE')`,
		id, id.String()+"@example.test")
	return id
}

// Exactly which sessions go, and that only their refresh tokens go with them.
func TestSessionsDeletesOnlyDeadSessionsAndTheirTokens(t *testing.T) {
	f := setup(t)
	now, user := f.clock.Now(), f.user()
	session := func(name string, expires time.Time, revoked *time.Time) {
		id := uuid.New()
		f.exec(`INSERT INTO sessions (id, user_id, access_token_hmac, access_expires_at, absolute_expires_at, user_agent, revoked_at)
			VALUES ($1,$2,'x',$3,$3,$4,$5)`, id, user, expires, name, revoked)
		f.exec(`INSERT INTO refresh_tokens (id, session_id, token_hmac, expires_at) VALUES ($1,$2,$3,$4)`,
			uuid.New(), id, []byte(name), expires)
	}
	ago := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	const week, month = 7 * day, 30 * day
	session("active", now.Add(day), nil)
	session("expired-old", now.Add(-week-time.Second), nil)
	session("expired-edge", now.Add(-week), nil)
	session("revoked-old", now.Add(day), ago(month+time.Second))
	session("revoked-edge", now.Add(day), ago(month))

	if err := New(f.store, f.clock).Sessions(context.Background()); err != nil {
		t.Fatal(err)
	}
	const want = "active,expired-edge,revoked-edge"
	if got := f.left(`SELECT string_agg(user_agent, ',' ORDER BY user_agent) FROM sessions`); got != want {
		t.Errorf("sessions left = %s, want %s", got, want)
	}
	if got := f.left(`SELECT string_agg(convert_from(token_hmac,'UTF8'), ',' ORDER BY token_hmac) FROM refresh_tokens`); got != want {
		t.Errorf("tokens left = %s, want %s", got, want)
	}
	if got := f.left(`SELECT count(*)::text FROM users`); got != "1" {
		t.Errorf("users = %s", got)
	}
}

func TestIdempotencyKeysDeletesOnlyKeysOlderThanADay(t *testing.T) {
	f := setup(t)
	now, user := f.clock.Now(), f.user()
	for status, age := range map[string]time.Duration{"25h": day + time.Hour, "edge": day, "new": time.Minute} {
		f.exec(`INSERT INTO idempotency_keys (user_id, key, request_hash, status, created_at)
			VALUES ($1,$2,convert_to($3,'UTF8'),'DONE',$4)`, user, uuid.New(), status, now.Add(-age))
	}
	if err := New(f.store, f.clock).IdempotencyKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.left(`SELECT string_agg(convert_from(request_hash,'UTF8'), ',' ORDER BY request_hash) FROM idempotency_keys`); got != "edge,new" {
		t.Errorf("keys left = %s", got)
	}
}

// purge_outbox is implemented by the outbox relay: only SENT rows older than
// 30 days go; a pending event is kept however old it is.
func TestOutboxPurgeDeletesOnlyOldSentEvents(t *testing.T) {
	f := setup(t)
	now := f.clock.Now()
	event := func(name, status string, sent *time.Time) {
		f.exec(`INSERT INTO outbox_events (id, event_type, aggregate_type, aggregate_id, payload, status, created_at, sent_at)
			VALUES ($1,$2,'x',$1,'{}',$3,$4,$5)`, uuid.New(), name, status, now.Add(-365*day), sent)
	}
	ago := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	event("sent-old", "SENT", ago(30*day+time.Second))
	event("sent-edge", "SENT", ago(30*day))
	event("sent-new", "SENT", ago(time.Hour))
	event("pending-old", "PENDING", nil)

	n, err := outbox.NewRelay(f.store, nil, nil, f.clock).Purge(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("purge = %d, %v", n, err)
	}
	if got := f.left(`SELECT string_agg(event_type, ',' ORDER BY event_type) FROM outbox_events`); got != "pending-old,sent-edge,sent-new" {
		t.Errorf("events left = %s", got)
	}
}
