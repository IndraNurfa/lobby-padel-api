// Package scheduler runs periodic loops in one replica at a time: whoever
// holds a PostgreSQL advisory lock (LLD 06 section 3).
package scheduler

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
)

// lockKey is the fixed advisory lock of the scheduler.
const lockKey = 727001

// Loop is one periodic job.
type Loop struct {
	Name string
	next func(now time.Time) time.Time
	run  func(ctx context.Context) error
}

// Every runs fn at a fixed interval.
func Every(name string, d time.Duration, fn func(context.Context) error) Loop {
	return Loop{name, func(now time.Time) time.Time { return now.Add(d) }, fn}
}

// Daily runs fn once a day at hour:minute venue time.
func Daily(name string, hour, minute int, fn func(context.Context) error) Loop {
	return Loop{name, func(now time.Time) time.Time {
		y, m, d := now.In(clock.Jakarta).Date()
		t := time.Date(y, m, d, hour, minute, 0, 0, clock.Jakarta)
		if !t.After(now) {
			t = t.AddDate(0, 0, 1)
		}
		return t
	}, fn}
}

// Scheduler holds the loops.
type Scheduler struct {
	db    *sql.DB
	log   *slog.Logger
	fail  func(ctx context.Context, loop string)
	loops []Loop
	retry time.Duration // how often a standby asks for the lock
}

// New returns a Scheduler. fail is told about every failed iteration.
func New(db *sql.DB, log *slog.Logger, fail func(ctx context.Context, loop string)) *Scheduler {
	return &Scheduler{db: db, log: log, fail: fail, retry: 5 * time.Second}
}

// Add registers a loop.
func (s *Scheduler) Add(l Loop) { s.loops = append(s.loops, l) }

// Run waits for the lock, runs the loops while it holds it, and starts over if
// the lock's connection dies. It returns when ctx is cancelled.
func (s *Scheduler) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		if err := s.lead(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("scheduler lock failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
		case <-time.After(s.retry):
		}
	}
	return nil
}

func (s *Scheduler) lead(ctx context.Context) error {
	// The lock belongs to this connection: losing it releases the lock.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var held bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&held); err != nil || !held {
		return err
	}
	// Closing returns the connection to the pool, so unlock explicitly.
	defer func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(uctx, `SELECT pg_advisory_unlock($1)`, lockKey)
	}()
	s.log.Info("scheduler is active")

	lctx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { stop(); wg.Wait() }()
	for _, l := range s.loops {
		wg.Go(func() { s.loop(lctx, l) })
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(s.retry):
			if err := conn.PingContext(ctx); err != nil {
				return err
			}
		}
	}
}

func (s *Scheduler) loop(ctx context.Context, l Loop) {
	for {
		timer := time.NewTimer(time.Until(l.next(time.Now())))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if err := l.run(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("scheduler loop failed", "loop", l.Name, "error", err.Error())
			s.fail(ctx, l.Name)
		}
	}
}
