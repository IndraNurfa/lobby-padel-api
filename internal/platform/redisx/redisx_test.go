package redisx

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestKey(t *testing.T) {
	if got := Key("production", "rl", "login", "a@b.c", "123"); got != "lp:production:rl:login:a@b.c:123" {
		t.Errorf("got %s", got)
	}
	if got := Key("test", "x:y"); got != "lp:test:x_y" {
		t.Errorf("colon must be neutralised: %s", got)
	}
	if got := Key("test"); got != "lp:test" {
		t.Errorf("got %s", got)
	}
}

func TestOpenAndPingAgainstFake(t *testing.T) {
	mr := miniredis.RunT(t)
	ctx := context.Background()
	c, err := Open(ctx, "redis://"+mr.Addr()+"/0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := Ping(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := c.Set(ctx, Key("test", "k"), "v", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if v, _ := mr.Get(Key("test", "k")); v != "v" {
		t.Errorf("stored %q", v)
	}
}

func TestPingFailsWhenRedisStops(t *testing.T) {
	mr := miniredis.RunT(t)
	ctx := context.Background()
	c, err := Open(ctx, "redis://"+mr.Addr()+"/0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	mr.Close()
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := Ping(pctx, c); err == nil {
		t.Error("ping must fail once redis is down (readiness relies on this)")
	}
}

func TestOpenErrorsNeverEchoPassword(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, url := range []string{"http://:hunter2-pass@x", "redis://:hunter2-pass@127.0.0.1:1/0"} {
		_, err := Open(ctx, url)
		if err == nil {
			t.Fatalf("%q: expected an error", url)
		}
		if strings.Contains(err.Error(), "hunter2-pass") {
			t.Errorf("error leaks password: %v", err)
		}
	}
}

// Runs against a real Redis when TEST_REDIS_URL is set (CI service container).
func TestRealRedis(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL not set")
	}
	ctx := context.Background()
	c, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := Ping(ctx, c); err != nil {
		t.Fatal(err)
	}
}
