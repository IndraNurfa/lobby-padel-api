package db

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// Integration tests need a PostgreSQL. Set TEST_DATABASE_URL to run them;
// CI provides a service container. Without it they are skipped.
func testStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	s, err := Open(ctx, url, Options{ApplicationName: "lobby-padel-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tbl := "tx_test_" + strings.ReplaceAll(strings.ToLower(t.Name()), "/", "_")
	if err := s.Conn(ctx).Exec("CREATE TABLE " + tbl + " (id int PRIMARY KEY, v text)").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Conn(context.Background()).Exec("DROP TABLE IF EXISTS " + tbl).Error })
	t.Setenv("TEST_TABLE", tbl)
	return s
}

func count(t *testing.T, s *Store) int {
	t.Helper()
	var n int64
	if err := s.Conn(context.Background()).Table(os.Getenv("TEST_TABLE")).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return int(n)
}

func insert(ctx context.Context, s *Store, id int) error {
	return s.Conn(ctx).Exec("INSERT INTO "+os.Getenv("TEST_TABLE")+" (id, v) VALUES (?, 'x')", id).Error
}

func TestPingAndSessionSettings(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	var tz, app string
	row := s.Conn(ctx).Raw("SHOW timezone")
	if err := row.Scan(&tz).Error; err != nil || tz != "Asia/Jakarta" {
		t.Errorf("session timezone = %q (%v), want Asia/Jakarta", tz, err)
	}
	if err := s.Conn(ctx).Raw("SHOW application_name").Scan(&app).Error; err != nil || app != "lobby-padel-test" {
		t.Errorf("application_name = %q (%v)", app, err)
	}
	var iso string
	if err := s.Conn(ctx).Raw("SHOW default_transaction_isolation").Scan(&iso).Error; err != nil || iso != "read committed" {
		t.Errorf("isolation = %q (%v)", iso, err)
	}
}

func TestWithTxCommit(t *testing.T) {
	s := testStore(t)
	err := s.WithTx(context.Background(), func(ctx context.Context) error {
		if !InTx(ctx) {
			t.Error("ctx must carry the transaction")
		}
		return insert(ctx, s, 1)
	})
	if err != nil || count(t, s) != 1 {
		t.Fatalf("commit: err=%v count=%d", err, count(t, s))
	}
}

func TestWithTxRollbackOnError(t *testing.T) {
	s := testStore(t)
	boom := errors.New("boom")
	err := s.WithTx(context.Background(), func(ctx context.Context) error {
		if e := insert(ctx, s, 1); e != nil {
			return e
		}
		return boom
	})
	if !errors.Is(err, boom) || count(t, s) != 0 {
		t.Fatalf("rollback: err=%v count=%d", err, count(t, s))
	}
}

func TestWithTxRollbackOnPanicAndRepanics(t *testing.T) {
	s := testStore(t)
	defer func() {
		if r := recover(); r != "kaboom" {
			t.Errorf("panic must propagate, got %v", r)
		}
		if count(t, s) != 0 {
			t.Error("panic must roll back")
		}
	}()
	_ = s.WithTx(context.Background(), func(ctx context.Context) error {
		_ = insert(ctx, s, 1)
		panic("kaboom")
	})
}

func TestWithTxNestedJoinsOuter(t *testing.T) {
	s := testStore(t)
	boom := errors.New("outer fails")
	err := s.WithTx(context.Background(), func(ctx context.Context) error {
		if e := s.WithTx(ctx, func(ctx context.Context) error { return insert(ctx, s, 1) }); e != nil {
			return e
		}
		return boom // the inner call must not have committed on its own
	})
	if !errors.Is(err, boom) || count(t, s) != 0 {
		t.Fatalf("nested must roll back with outer: err=%v count=%d", err, count(t, s))
	}
	err = s.WithTx(context.Background(), func(ctx context.Context) error {
		return s.WithTx(ctx, func(ctx context.Context) error { return insert(ctx, s, 2) })
	})
	if err != nil || count(t, s) != 1 {
		t.Fatalf("nested commit: %v %d", err, count(t, s))
	}
}

func TestConnOutsideTxSeesOnlyCommittedData(t *testing.T) {
	s := testStore(t)
	started, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = s.WithTx(context.Background(), func(ctx context.Context) error {
			_ = insert(ctx, s, 1)
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	if n := count(t, s); n != 0 {
		t.Errorf("uncommitted row visible outside the transaction: %d", n)
	}
	close(release)
	wg.Wait()
	if n := count(t, s); n != 1 {
		t.Errorf("committed row missing: %d", n)
	}
}

func TestWithTxHonoursCancelledContext(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.WithTx(ctx, func(ctx context.Context) error { return nil }); err == nil {
		t.Error("cancelled context must fail")
	}
}

func TestOpenErrorsNeverEchoCredentials(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, url := range []string{
		"not a url with hunter2-pass",
		"postgres://user:hunter2-pass@127.0.0.1:1/db?connect_timeout=1",
	} {
		_, err := Open(ctx, url, Options{})
		if err == nil {
			t.Fatalf("%q: expected an error", url)
		}
		if strings.Contains(err.Error(), "hunter2-pass") {
			t.Errorf("error leaks credentials: %v", err)
		}
	}
}

func TestStats(t *testing.T) {
	s := testStore(t)
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.Stats().MaxOpenConnections != 20 {
		t.Errorf("default pool size: %d", s.Stats().MaxOpenConnections)
	}
}
