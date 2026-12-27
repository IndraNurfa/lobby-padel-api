package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/logging"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/migrate"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

func b64(n int, fill byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, n))
}

func env(dbURL, redisURL string) map[string]string {
	keys, _ := json.Marshal(map[string]string{"k1": b64(32, 1)})
	phone, _ := json.Marshal(map[string]string{"1": b64(32, 3)})
	return map[string]string{
		"APP_ENV": "test", "HTTP_ADDR": "127.0.0.1:0", "METRICS_ADDR": "127.0.0.1:0",
		"DATABASE_URL": dbURL, "REDIS_URL": redisURL,
		"JWT_KEYS": string(keys), "JWT_ACTIVE_KID": "k1",
		"TOKEN_HMAC_KEY": b64(32, 2), "TOKEN_HMAC_KID": "h1",
		"PHONE_ENC_KEYS": string(phone), "PHONE_ENC_ACTIVE_KID": "1",
		"MIDTRANS_SERVER_KEY": "test", "MIDTRANS_SIGNATURE_KEY": "test-signature", "MIDTRANS_CLIENT_KEY": "test",
		"SMTP_HOST": "smtp.example.test", "SMTP_PORT": "587", "SMTP_USERNAME": "u",
		"SMTP_PASSWORD": "p", "SMTP_FROM": "a@example.test", "WEB_BASE_URL": "http://localhost:3000",
	}
}

func load(t *testing.T, e map[string]string) *config.Config {
	t.Helper()
	cfg, err := config.Load(config.RoleAPI, func(k string) string { return e[k] })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func testLogger(buf *bytes.Buffer) *slog.Logger {
	return logging.New(buf, logging.Options{Level: slog.LevelDebug, Service: "api", Version: "test"})
}

// dbURL returns the app-role URL of a fresh, fully migrated database.
func dbURL(t *testing.T) string {
	t.Helper()
	return testdb.Open(t, true).AppURL
}

func get(t *testing.T, url string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestAPILifecycle(t *testing.T) {
	mr := miniredis.RunT(t)
	var logs bytes.Buffer
	a, err := NewAPI(context.Background(), load(t, env(dbURL(t), "redis://"+mr.Addr()+"/0")), testLogger(&logs), "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	base := "http://" + a.Addr()

	// alive and ready
	if code, _, hdr := get(t, base+"/healthz"); code != 200 || hdr.Get("X-Request-Id") == "" {
		t.Errorf("healthz: %d %v", code, hdr)
	}
	if code, body, _ := get(t, base+"/readyz"); code != 200 {
		t.Errorf("readyz: %d %s", code, body)
	}
	if code, _, _ := get(t, base+"/nope"); code != 404 {
		t.Errorf("unknown route: %d", code)
	}

	// metrics are on the other port only
	if code, body, _ := get(t, "http://"+a.MetricsAddr()+"/metrics"); code != 200 ||
		!strings.Contains(body, `http_requests_total{method="GET",route="/healthz",status_class="2xx"}`) ||
		!strings.Contains(body, "db_pool_in_use") || !strings.Contains(body, "\nledger_invariant_ok 1\n") ||
		!strings.Contains(body, "\npayments_needs_review 0\n") || !strings.Contains(body, "\npayments_late_total 0\n") ||
		!strings.Contains(body, "\nrefunds_pending 0\n") || !strings.Contains(body, "\nrefunds_pending_oldest_age_seconds 0\n") {
		t.Errorf("metrics: %d\n%s", code, body)
	}
	if code, _, _ := get(t, base+"/metrics"); code != 404 {
		t.Errorf("/metrics must not be served on the public port: %d", code)
	}

	// Redis goes away: not ready, but still alive; the failing name only.
	mr.Close()
	code, body, _ := get(t, base+"/readyz")
	if code != 503 || !strings.Contains(body, `"redis"`) || strings.Contains(body, "postgres") {
		t.Errorf("readyz with redis down: %d %s", code, body)
	}
	if code, _, _ := get(t, base+"/healthz"); code != 200 {
		t.Errorf("healthz must stay 200 with redis down: %d", code)
	}

	// SIGTERM equivalent
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("clean shutdown must return nil: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, base+"/healthz", nil)
	if resp, err := (&http.Client{Timeout: time.Second}).Do(req); err == nil {
		_ = resp.Body.Close()
		t.Error("server must stop listening after shutdown")
	}
	if strings.Contains(logs.String(), "postgres://") || strings.Contains(logs.String(), "redis://") {
		t.Errorf("connection URLs must never be logged: %s", logs.String())
	}
}

func TestStartupFailsWithoutDependencies(t *testing.T) {
	mr := miniredis.RunT(t)
	var logs bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	t.Run("postgres unreachable", func(t *testing.T) {
		e := env("postgres://app:hunter2-pass@127.0.0.1:1/x?connect_timeout=1", "redis://"+mr.Addr()+"/0")
		_, err := NewAPI(ctx, load(t, e), testLogger(&logs), "test")
		if err == nil || strings.Contains(err.Error(), "hunter2-pass") {
			t.Errorf("want a credential-free error, got %v", err)
		}
	})
	t.Run("redis unreachable", func(t *testing.T) {
		e := env(dbURL(t), "redis://:hunter2-pass@127.0.0.1:1/0")
		_, err := NewAPI(ctx, load(t, e), testLogger(&logs), "test")
		if err == nil || strings.Contains(err.Error(), "hunter2-pass") {
			t.Errorf("want a credential-free error, got %v", err)
		}
	})
	t.Run("schema behind the build", func(t *testing.T) {
		// A database that was never migrated: the check must stop startup
		// before any port is bound.
		e := env(testdb.Open(t, false).AppURL, "redis://"+mr.Addr()+"/0")
		a, err := NewAPI(ctx, load(t, e), testLogger(&logs), "test")
		if err == nil {
			a.closeOne()
			t.Fatal("startup must fail when the schema is behind")
		}
		if !errors.Is(err, migrate.ErrSchemaBehind) {
			t.Errorf("err = %v, want ErrSchemaBehind", err)
		}
	})
	t.Run("port already in use", func(t *testing.T) {
		held, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = held.Close() }()
		for _, field := range []string{"HTTP_ADDR", "METRICS_ADDR"} {
			e := env(dbURL(t), "redis://"+mr.Addr()+"/0")
			e[field] = held.Addr().String()
			if a, err := NewAPI(ctx, load(t, e), testLogger(&logs), "test"); err == nil {
				a.closeOne()
				t.Errorf("%s on an occupied port must fail startup", field)
			}
		}
	})
}
