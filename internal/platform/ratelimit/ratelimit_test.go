package ratelimit

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

var login = Rule{Scope: "login", Limit: 5, Window: 15 * time.Minute, OnDown: FailClosed}

func setup(t *testing.T) (*Limiter, *miniredis.Miniredis, *clock.Fake) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1, DialTimeout: 200 * time.Millisecond})
	t.Cleanup(func() { _ = rdb.Close() })
	clk := clock.NewFake(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	return New(rdb, "test", clk), mr, clk
}

func TestAllowsUpToTheLimitThenBlocks(t *testing.T) {
	l, _, _ := setup(t)
	ctx := context.Background()
	for i := 1; i <= 5; i++ {
		res, err := l.Check(ctx, login, "a@example.test")
		if err != nil || !res.Allowed || res.Remaining != 5-i {
			t.Fatalf("attempt %d: %+v %v", i, res, err)
		}
	}
	res, err := l.Check(ctx, login, "a@example.test")
	if err != nil || res.Allowed {
		t.Fatalf("6th attempt must be blocked: %+v %v", res, err)
	}
	if res.RetryAfter <= 0 || res.RetryAfter > 15*time.Minute {
		t.Errorf("RetryAfter %v", res.RetryAfter)
	}
	// still blocked on further attempts
	if res, _ := l.Check(ctx, login, "a@example.test"); res.Allowed {
		t.Error("must stay blocked within the window")
	}
}

func TestSubjectsAreIndependent(t *testing.T) {
	l, _, _ := setup(t)
	ctx := context.Background()
	for i := 0; i < 6; i++ {
		_, _ = l.Check(ctx, login, "a@example.test")
	}
	if res, _ := l.Check(ctx, login, "b@example.test"); !res.Allowed {
		t.Error("another subject must not be affected")
	}
	other := Rule{Scope: "register", Limit: 5, Window: time.Hour}
	if res, _ := l.Check(ctx, other, "a@example.test"); !res.Allowed {
		t.Error("another scope must not be affected")
	}
}

func TestWindowResets(t *testing.T) {
	l, mr, clk := setup(t)
	ctx := context.Background()
	for i := 0; i < 6; i++ {
		_, _ = l.Check(ctx, login, "a")
	}
	res, _ := l.Check(ctx, login, "a")
	if res.Allowed {
		t.Fatal("expected blocked")
	}
	clk.Advance(res.RetryAfter) // the next window starts
	mr.FastForward(res.RetryAfter + 2*time.Second)
	if res, _ := l.Check(ctx, login, "a"); !res.Allowed || res.Remaining != 4 {
		t.Errorf("new window must start fresh: %+v", res)
	}
}

func TestKeysHoldNoPersonalData(t *testing.T) {
	l, mr, _ := setup(t)
	_, _ = l.Check(context.Background(), login, "dina.private@example.test")
	keys := mr.Keys()
	if len(keys) != 1 {
		t.Fatalf("keys: %v", keys)
	}
	if strings.Contains(keys[0], "dina") || strings.Contains(keys[0], "example") {
		t.Errorf("key contains the subject: %s", keys[0])
	}
	if !strings.HasPrefix(keys[0], "lp:test:rl:login:") {
		t.Errorf("key namespace: %s", keys[0])
	}
}

func TestCounterAlwaysHasATTL(t *testing.T) {
	l, mr, _ := setup(t)
	_, _ = l.Check(context.Background(), login, "a")
	k := mr.Keys()[0]
	if ttl := mr.TTL(k); ttl <= 0 || ttl > 15*time.Minute+2*time.Second {
		t.Errorf("ttl %v", ttl)
	}
	// later increments must not extend the expiry
	mr.FastForward(5 * time.Minute)
	before := mr.TTL(k)
	_, _ = l.Check(context.Background(), login, "a")
	if mr.TTL(k) > before {
		t.Error("TTL must not be refreshed by later attempts")
	}
}

func TestRedisDownBehaviour(t *testing.T) {
	l, mr, _ := setup(t)
	mr.Close()
	ctx := context.Background()

	_, err := l.Check(ctx, login, "a")
	var pe *problem.Error
	if !errors.As(err, &pe) || pe.Code != problem.ServiceUnavailable {
		t.Fatalf("fail-closed rule must refuse with 503, got %v", err)
	}

	open := Rule{Scope: "general", Limit: 300, Window: time.Minute, OnDown: FailOpen}
	res, err := l.Check(ctx, open, "a")
	if err != nil || !res.Allowed || !res.Degraded {
		t.Errorf("fail-open rule must allow and flag it: %+v %v", res, err)
	}
}

func TestInvalidRule(t *testing.T) {
	l, _, _ := setup(t)
	for _, r := range []Rule{{Scope: "x", Limit: 0, Window: time.Minute}, {Scope: "x", Limit: 1, Window: 0}, {Scope: "x", Limit: 1, Window: 500 * time.Millisecond}} {
		if _, err := l.Check(context.Background(), r, "a"); err == nil {
			t.Errorf("%+v must be rejected", r)
		}
	}
}

func TestMiddleware(t *testing.T) {
	l, mr, _ := setup(t)
	r := httpx.NewRouter(httpx.RouterOptions{Logger: slog.New(slog.NewTextHandler(discard{}, nil))})
	rule := Rule{Scope: "register", Limit: 2, Window: time.Hour, OnDown: FailClosed}
	r.POST("/register", l.Middleware(rule, ClientIP), func(c *gin.Context) { c.Status(http.StatusAccepted) })

	call := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/register", nil)
		req.RemoteAddr = "203.0.113.5:1234"
		r.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(); rec.Code != 202 || rec.Header().Get("X-RateLimit-Remaining") != "1" {
		t.Errorf("first: %d remaining=%q", rec.Code, rec.Header().Get("X-RateLimit-Remaining"))
	}
	call()
	rec := call()
	if rec.Code != 429 || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("third: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if secs, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || secs < 1 || secs > 3600 {
		t.Errorf("Retry-After %q", rec.Header().Get("Retry-After"))
	}
	if !strings.Contains(rec.Body.String(), `"RATE_LIMITED"`) {
		t.Errorf("body: %s", rec.Body.String())
	}
	mr.Close()
	if rec := call(); rec.Code != 503 {
		t.Errorf("redis down on a fail-closed route: %d", rec.Code)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
