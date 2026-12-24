// Package ratelimit implements the fixed-window counters from LLD 04 section 5.
// Counters live in Redis under lp:{env}:rl:{scope}:{subject-hash}:{window}.
// Each scope declares what happens when Redis is down: refuse (auth endpoints,
// where an outage must not remove brute-force protection) or allow (endpoints
// protected by other constraints).
package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/redisx"
)

// FailMode is the behaviour when Redis cannot be reached.
type FailMode int

const (
	// FailClosed refuses the request with 503 SERVICE_UNAVAILABLE.
	FailClosed FailMode = iota
	// FailOpen lets the request through and flags the result as Degraded.
	FailOpen
)

// Rule describes one limit.
type Rule struct {
	Scope  string // for example "login", "register"
	Limit  int
	Window time.Duration // whole seconds, at least one
	OnDown FailMode
}

// Result is the outcome of one check.
type Result struct {
	Allowed    bool
	Remaining  int
	RetryAfter time.Duration // time until the window resets (set when not allowed)
	Degraded   bool          // Redis was unreachable and the rule failed open
	FirstBlock bool          // this is the first refusal of the window
}

// Limiter checks rules against Redis.
type Limiter struct {
	rdb   redis.Cmdable
	env   string
	clock clock.Clock
}

// New creates a Limiter. env namespaces the keys (development, production, ...).
func New(rdb redis.Cmdable, env string, c clock.Clock) *Limiter {
	return &Limiter{rdb: rdb, env: env, clock: c}
}

// incr increments the counter and sets the expiry on first use, atomically, so
// a crash between the two can never leave an immortal counter.
var incr = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 then redis.call('EXPIRE', KEYS[1], ARGV[1]) end
return n
`)

// SubjectHash keeps personal data (emails, IPs) out of Redis keys.
func SubjectHash(subject string) string {
	h := sha256.Sum256([]byte(subject))
	return hex.EncodeToString(h[:8])
}

// Key returns the Redis key for a rule, subject and instant.
func (l *Limiter) Key(r Rule, subject string, now time.Time) string {
	win := int64(r.Window / time.Second)
	return redisx.Key(l.env, "rl", r.Scope, SubjectHash(subject), strconv.FormatInt(now.Unix()/win, 10))
}

// Check counts one attempt for subject and reports whether it is allowed.
// It returns an error (a *problem.Error with code SERVICE_UNAVAILABLE) only
// for FailClosed rules when Redis is down.
func (l *Limiter) Check(ctx context.Context, r Rule, subject string) (Result, error) {
	win := int64(r.Window / time.Second)
	if win < 1 || r.Limit < 1 {
		return Result{}, errors.New("ratelimit: rule needs a window of at least one second and a positive limit")
	}
	now := l.clock.Now()
	key := l.Key(r, subject, now)

	n, err := incr.Run(ctx, l.rdb, []string{key}, win+1).Int64() // +1s slack so the key outlives its window
	if err != nil {
		if r.OnDown == FailOpen {
			return Result{Allowed: true, Remaining: r.Limit, Degraded: true}, nil
		}
		return Result{}, problem.Wrap(problem.ServiceUnavailable, "The service is temporarily unavailable. Try again shortly.", err)
	}
	if n > int64(r.Limit) {
		reset := time.Duration(win-now.Unix()%win) * time.Second
		return Result{Allowed: false, RetryAfter: reset, FirstBlock: n == int64(r.Limit)+1}, nil
	}
	return Result{Allowed: true, Remaining: r.Limit - int(n)}, nil
}

// Reset forgets the current window of subject, for example after a successful
// login. It is best effort: the counter expires by itself.
func (l *Limiter) Reset(ctx context.Context, r Rule, subject string) {
	_ = l.rdb.Del(ctx, l.Key(r, subject, l.clock.Now())).Err()
}
