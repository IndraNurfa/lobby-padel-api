package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

func TestDailyRunsAtVenueTime(t *testing.T) {
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, clock.Jakarta) }
	l := Daily("x", 3, 10, nil)
	for now, want := range map[time.Time]time.Time{
		at(24, 1, 0):        at(24, 3, 10),
		at(24, 3, 10):       at(25, 3, 10),
		at(24, 22, 0).UTC(): at(25, 3, 10),
	} {
		if got := l.next(now); !got.Equal(want) {
			t.Errorf("next(%v) = %v, want %v", now, got, want)
		}
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out waiting for " + what)
}

func TestOnlyOneSchedulerIsActiveAndTheOtherTakesOver(t *testing.T) {
	d := testdb.Open(t, true)
	var runs [2]atomic.Int64
	var failures atomic.Int64
	start := func(i int) (context.CancelFunc, chan struct{}) {
		s := New(d.Connect(t, d.AppURL), slog.New(slog.DiscardHandler), func(context.Context, string) { failures.Add(1) })
		s.retry = 20 * time.Millisecond
		s.Add(Every("tick", 10*time.Millisecond, func(context.Context) error {
			runs[i].Add(1)
			return errors.New("boom") // a failing loop keeps running
		}))
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = s.Run(ctx) }()
		return cancel, done
	}

	stopA, doneA := start(0)
	waitFor(t, "the first scheduler", func() bool { return runs[0].Load() > 2 })
	stopB, doneB := start(1)
	defer func() { stopB(); <-doneB }()
	time.Sleep(200 * time.Millisecond)
	if runs[1].Load() != 0 {
		t.Fatal("a second scheduler ran while the first holds the lock")
	}
	stopA()
	<-doneA
	waitFor(t, "takeover", func() bool { return runs[1].Load() > 0 })
	if failures.Load() == 0 {
		t.Error("loop failures must be reported")
	}
}
