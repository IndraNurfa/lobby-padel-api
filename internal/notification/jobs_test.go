package notification_test

// End to end: a request inside a transaction, the outbox relay, a real Asynq
// worker and a fake mailer, on a real PostgreSQL.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/notification"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/outbox"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/queue"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

type mailer struct {
	mu   sync.Mutex
	fail error
	got  []notification.Message
}

func (m *mailer) Send(_ context.Context, msg notification.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.got = append(m.got, msg)
	return m.fail
}

func (m *mailer) count() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.got) }

type env struct {
	t     *testing.T
	store *db.Store
	sql   *sql.DB
	mail  *mailer
	svc   *notification.Service
	relay *outbox.Relay
	clk   *clock.Fake
	user  uuid.UUID
}

func redisOpt(t *testing.T) asynq.RedisConnOpt {
	t.Helper()
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		url = "redis://" + miniredis.RunT(t).Addr() + "/0"
	} else {
		ro, err := redis.ParseURL(url)
		if err != nil {
			t.Fatal(err)
		}
		c := redis.NewClient(ro)
		defer func() { _ = c.Close() }()
		if err := c.FlushDB(context.Background()).Err(); err != nil {
			t.Fatal(err)
		}
	}
	opt, err := asynq.ParseRedisURI(url)
	if err != nil {
		t.Fatal(err)
	}
	return opt
}

func setup(t *testing.T) *env {
	t.Helper()
	d := testdb.Open(t, true)
	store, err := db.Open(context.Background(), d.AppURL, db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	e := &env{t: t, store: store, sql: d.Connect(t, d.AdminURL), mail: &mailer{},
		clk: clock.NewFake(time.Date(2026, 12, 24, 8, 0, 0, 0, clock.Jakarta)), user: uuid.New()}
	if _, err := e.sql.Exec(`INSERT INTO users (id, email, full_name, password_hash, role, status)
		VALUES ($1,'dewi@example.test','Dewi','x','PLAYER','ACTIVE')`, e.user); err != nil {
		t.Fatal(err)
	}

	opt := redisOpt(t)
	client := asynq.NewClient(opt)
	t.Cleanup(func() { _ = client.Close() })
	events := audit.NewSystemEvents(store, e.clk)
	out := outbox.NewWriter(store, e.clk)
	e.svc = notification.NewService(notification.Config{
		Store: store, Outbox: out, Events: events, Mailer: e.mail, Clock: e.clk, Queue: client,
		WebURL:    "https://web.example.test",
		Recipient: func(context.Context, uuid.UUID) (string, string, error) { return "dewi@example.test", "Dewi", nil },
	})
	e.svc.RegisterLoader("booking_reminder", func(context.Context, notification.Delivery) (string, notification.Data, error) {
		return "dewi@example.test", notification.Samples("https://web.example.test")["booking_reminder"], nil
	})

	publisher := queue.NewPublisher(client)
	publisher.Route(notification.EventEmailRequested, notification.EmailTask)
	e.relay = outbox.NewRelay(store, publisher, events.StuckOutbox, e.clk)

	srv := queue.NewServer(opt, queue.ServerOptions{
		DeadLetter: events.DeadLetter, RetryDelay: func(int) time.Duration { return 0 }, Poll: 100 * time.Millisecond,
	})
	mux := asynq.NewServeMux()
	e.svc.Register(mux)
	if err := srv.Start(mux); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	return e
}

func (e *env) request(key string) {
	e.t.Helper()
	err := e.store.WithTx(context.Background(), func(ctx context.Context) error {
		return e.svc.Request(ctx, e.user, "booking_reminder", key)
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) pump() {
	e.t.Helper()
	if _, err := e.relay.Run(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) scalar(q string) string {
	e.t.Helper()
	var s string
	if err := e.sql.QueryRow(q).Scan(&s); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func (e *env) eventually(q, want string) {
	e.t.Helper()
	var got string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if got = e.scalar(q); got == want {
			return
		}
	}
	e.t.Fatalf("%s = %q, want %q", q, got, want)
}

const status = `SELECT coalesce(string_agg(status||':'||attempts, ',' ORDER BY created_at), '') FROM email_deliveries`

func events(typ string) string {
	return fmt.Sprintf(`SELECT count(*)::text FROM system_events WHERE type='%s'`, typ)
}

func TestARequestedEmailIsDeliveredOnce(t *testing.T) {
	e := setup(t)
	e.request("reminder:1")
	e.request("reminder:1") // same dedupe key: no second email
	if e.scalar(`SELECT count(*)::text FROM outbox_events`) != "1" {
		t.Fatal("a duplicate request must not add an event")
	}
	e.pump()
	e.eventually(status, "SENT:1")
	// A crash between enqueue and marking SENT re-enqueues the event.
	if _, err := e.sql.Exec(`UPDATE outbox_events SET status='PENDING'`); err != nil {
		t.Fatal(err)
	}
	e.pump()
	time.Sleep(time.Second)
	if e.mail.count() != 1 {
		t.Errorf("sent %d times", e.mail.count())
	}
	if m := e.mail.got[0]; m.To != "dewi@example.test" || m.Subject == "" || m.Text == "" {
		t.Errorf("message: %+v", m)
	}
}

func TestARolledBackRequestSendsNothing(t *testing.T) {
	e := setup(t)
	_ = e.store.WithTx(context.Background(), func(ctx context.Context) error {
		if err := e.svc.Request(ctx, e.user, "booking_reminder", "reminder:2"); err != nil {
			t.Fatal(err)
		}
		return errors.New("roll back")
	})
	if e.scalar(`SELECT ((SELECT count(*) FROM outbox_events)+(SELECT count(*) FROM email_deliveries))::text`) != "0" {
		t.Error("rows survived the rollback")
	}
}

func TestAFailingMailerEndsAsFailedAndDeadLettered(t *testing.T) {
	e := setup(t)
	e.mail.fail = errors.New("smtp down")
	e.request("reminder:3")
	e.pump()
	e.eventually(status, "FAILED:9") // the first try and 8 retries
	e.eventually(events("EMAIL_FAILED"), "1")
	e.eventually(events("JOB_DEAD_LETTER"), "1")
}

func TestAPermanentRejectionIsNotRetried(t *testing.T) {
	e := setup(t)
	e.mail.fail = fmt.Errorf("%w: recipient rejected", notification.ErrPermanent)
	e.request("reminder:4")
	e.pump()
	e.eventually(status, "FAILED:1")
	e.eventually(events("EMAIL_FAILED"), "1")
	time.Sleep(500 * time.Millisecond)
	if e.mail.count() != 1 {
		t.Errorf("tried %d times", e.mail.count())
	}
}

func TestSecretEmailsNeverStoreTheToken(t *testing.T) {
	e := setup(t)
	if err := e.svc.RequestSecret(context.Background(), e.user, "verify_email", "s3cret-token"); err != nil {
		t.Fatal(err)
	}
	e.eventually(status, "SENT:1")
	if m := e.mail.got[0]; !contains(m.Text, "https://web.example.test/verify-email?token=s3cret-token") {
		t.Errorf("link missing: %s", m.Text)
	}
	if e.scalar(`SELECT count(*)::text FROM outbox_events`) != "0" ||
		e.scalar(`SELECT count(*)::text FROM email_deliveries d WHERE d::text LIKE '%s3cret%'`) != "0" {
		t.Error("the token must not reach the database")
	}
	if err := e.svc.RequestSecret(context.Background(), e.user, "booking_reminder", "x"); err == nil {
		t.Error("only verify and reset are secret templates")
	}
}

func TestTheQuotaCheckWarnsAbove400(t *testing.T) {
	e := setup(t)
	insert := func(n int) {
		if _, err := e.sql.Exec(`INSERT INTO email_deliveries (id, template, dedupe_key, status, sent_at)
			SELECT gen_random_uuid(), 't', gen_random_uuid()::text, 'SENT', $2 FROM generate_series(1,$1)`,
			n, e.clk.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	insert(400)
	if err := e.svc.CheckQuota(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.scalar(events("EMAIL_QUOTA_HIGH")) != "0" {
		t.Error("400 is not above 400")
	}
	insert(1)
	if err := e.svc.CheckQuota(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.scalar(events("EMAIL_QUOTA_HIGH")) != "1" {
		t.Error("401 must warn")
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
