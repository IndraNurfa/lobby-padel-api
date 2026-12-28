package booking

import (
	"errors"
	"testing"
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

var now = time.Date(2026, 12, 24, 12, 0, 0, 0, clock.Jakarta)

func code(err error) problem.Code {
	var p *problem.Error
	if errors.As(err, &p) {
		return p.Code
	}
	if err != nil {
		return "OTHER"
	}
	return ""
}

// Every (from, to, actor, kind) combination is refused unless it is a row of
// the table in LLD 03 section 1.1.
func TestTransitionTable(t *testing.T) {
	type row struct {
		from, to Status
		actor    Actor
		kind     Kind
	}
	allowed := map[row]bool{
		{None, PendingPayment, ActorPlayer, Online}:       true,
		{None, Confirmed, ActorAdmin, KindWalkIn}:         true,
		{PendingPayment, Confirmed, ActorWebhook, Online}: true,
		{PendingPayment, Confirmed, ActorSystem, Online}:  true,
		{PendingPayment, Expired, ActorSystem, Online}:    true,
		{PendingPayment, Cancelled, ActorPlayer, Online}:  true,
		{PendingPayment, Cancelled, ActorAdmin, Online}:   true,
		{Confirmed, Cancelled, ActorAdmin, Online}:        true,
	}
	statuses := []Status{None, PendingPayment, Confirmed, Cancelled, Expired}
	for _, from := range statuses {
		for _, to := range statuses {
			for _, actor := range []Actor{ActorPlayer, ActorAdmin, ActorSystem, ActorWebhook} {
				for _, kind := range []Kind{Online, KindWalkIn} {
					// Times that satisfy the condition of every row.
					hold := now.Add(time.Hour)
					if to == Expired {
						hold = now
					}
					err := checkTransition(Change{From: from, To: to, Actor: actor, Kind: kind,
						StartsAt: now.Add(48 * time.Hour), HoldExpiresAt: &hold, Now: now})
					if want := allowed[row{from, to, actor, kind}]; (err == nil) != want {
						t.Errorf("%q -> %q by %s (%s): err = %v, want allowed=%v", from, to, actor, kind, err, want)
					}
				}
			}
		}
	}
}

func TestTransitionConditions(t *testing.T) {
	past, future := now.Add(-time.Second), now.Add(time.Second)
	cases := []struct {
		name string
		c    Change
		want problem.Code
	}{
		{"walk-in cannot be cancelled", Change{From: Confirmed, To: Cancelled, Actor: ActorAdmin, Kind: KindWalkIn, StartsAt: future}, problem.BookingNotCancellable},
		{"cancelled stays cancelled", Change{From: Cancelled, To: Cancelled, Actor: ActorPlayer, Kind: Online, StartsAt: future}, problem.BookingNotCancellable},
		{"expired cannot be cancelled", Change{From: Expired, To: Cancelled, Actor: ActorPlayer, Kind: Online, StartsAt: future}, problem.BookingNotCancellable},
		{"started booking", Change{From: Confirmed, To: Cancelled, Actor: ActorAdmin, Kind: Online, StartsAt: now}, problem.BookingStarted},
		{"a player cannot cancel a paid booking", Change{From: Confirmed, To: Cancelled, Actor: ActorPlayer, Kind: Online, StartsAt: future}, problem.BookingNotCancellable},
		{"not started yet", Change{From: Confirmed, To: Cancelled, Actor: ActorAdmin, Kind: Online, StartsAt: future}, ""},
		{"confirm at the deadline", Change{From: PendingPayment, To: Confirmed, Actor: ActorWebhook, Kind: Online, HoldExpiresAt: &now}, ""},
		{"confirm after the deadline", Change{From: PendingPayment, To: Confirmed, Actor: ActorWebhook, Kind: Online, HoldExpiresAt: &past}, problem.BookingNotPayable},
		{"confirm a cancelled booking", Change{From: Cancelled, To: Confirmed, Actor: ActorWebhook, Kind: Online}, problem.BookingNotPayable},
		{"expire before the deadline", Change{From: PendingPayment, To: Expired, Actor: ActorSystem, Kind: Online, HoldExpiresAt: &future}, problem.BookingNotPayable},
	}
	for _, tc := range cases {
		tc.c.Now = now
		if got := code(checkTransition(tc.c)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestPhase(t *testing.T) {
	start, end := now, now.Add(time.Hour)
	for _, tc := range []struct {
		status Status
		at     time.Time
		want   Phase
	}{
		{Confirmed, start.Add(-time.Second), Upcoming},
		{Confirmed, start, InProgress},
		{Confirmed, end, InProgress},
		{Confirmed, end.Add(time.Second), Completed},
		{PendingPayment, start, ""},
		{Cancelled, end.Add(time.Hour), ""},
	} {
		if got := phaseOf(tc.status, start, end, tc.at); got != tc.want {
			t.Errorf("phase(%s at %s) = %q, want %q", tc.status, tc.at, got, tc.want)
		}
	}
}

// The hold ends at min(now + window, start - 1 h).
func TestHoldExpiry(t *testing.T) {
	window, before := 24*time.Hour, time.Hour
	for _, tc := range []struct {
		name    string
		starts  time.Duration
		expires time.Duration
	}{
		{"75 minutes away gives 15 minutes", 75 * time.Minute, 15 * time.Minute},
		{"24 hours away is capped by the start", 24 * time.Hour, 23 * time.Hour},
		{"25 hours away uses the whole window", 25 * time.Hour, 24 * time.Hour},
		{"far away uses the window", 200 * time.Hour, 24 * time.Hour},
	} {
		if got := holdExpiry(now, now.Add(tc.starts), window, before); !got.Equal(now.Add(tc.expires)) {
			t.Errorf("%s: %s", tc.name, got.Sub(now))
		}
	}
}
