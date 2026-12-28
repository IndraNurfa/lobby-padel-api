package booking

import (
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Status is the stored state of a booking.
type Status string

// The statuses. None stands for a booking that does not exist yet.
const (
	None           Status = ""
	PendingPayment Status = "PENDING_PAYMENT"
	Confirmed      Status = "CONFIRMED"
	Cancelled      Status = "CANCELLED"
	Expired        Status = "EXPIRED"
)

// Kind tells who made the booking.
type Kind string

// The kinds.
const (
	Online     Kind = "ONLINE"
	KindWalkIn Kind = "WALK_IN"
)

// Actor is who changes a booking.
type Actor string

// The actors, as stored in booking_history.
const (
	ActorPlayer  Actor = "PLAYER"
	ActorAdmin   Actor = "ADMIN"
	ActorSystem  Actor = "SYSTEM"
	ActorWebhook Actor = "WEBHOOK"
)

// Phase is where a confirmed booking is in time. It is derived, never stored
// (D-044).
type Phase string

// The phases.
const (
	Upcoming   Phase = "UPCOMING"
	InProgress Phase = "IN_PROGRESS"
	Completed  Phase = "COMPLETED"
)

// Change is one requested status change and the facts its conditions need.
type Change struct {
	From, To      Status
	Actor         Actor
	Kind          Kind
	StartsAt      time.Time
	HoldExpiresAt *time.Time
	Now           time.Time
}

// checkTransition is the one place the state table of LLD 03 section 1.1
// lives. Every status change goes through it.
func checkTransition(c Change) error {
	switch c.To {
	case PendingPayment:
		if c.From == None && c.Actor == ActorPlayer && c.Kind == Online {
			return nil
		}
	case Confirmed:
		if c.From == None && c.Actor == ActorAdmin && c.Kind == KindWalkIn {
			return nil
		}
		if c.From == PendingPayment && c.Kind == Online && (c.Actor == ActorWebhook || c.Actor == ActorSystem) &&
			c.HoldExpiresAt != nil && !c.Now.After(*c.HoldExpiresAt) {
			return nil
		}
		return problem.New(problem.BookingNotPayable, "This booking can no longer be confirmed.")
	case Expired:
		if c.From == PendingPayment && c.Kind == Online && c.Actor == ActorSystem &&
			c.HoldExpiresAt != nil && !c.HoldExpiresAt.After(c.Now) {
			return nil
		}
		return problem.New(problem.BookingNotPayable, "This booking cannot expire.")
	case Cancelled:
		switch {
		case c.Kind == KindWalkIn:
			return problem.New(problem.BookingNotCancellable, "Walk-in bookings cannot be cancelled.")
		case c.Actor != ActorPlayer && c.Actor != ActorAdmin:
		case c.From == PendingPayment:
			return nil
		case c.From == Confirmed:
			if !c.StartsAt.After(c.Now) {
				return problem.New(problem.BookingStarted, "This booking has already started.")
			}
			// A player asks the venue, and an admin cancels (D-056).
			if c.Actor == ActorPlayer {
				return problem.New(problem.BookingNotCancellable, "Contact the venue to cancel a paid booking.")
			}
			return nil
		}
		return problem.New(problem.BookingNotCancellable, "This booking cannot be cancelled.")
	}
	return problem.New(problem.Forbidden, "This change is not allowed.")
}

func phaseOf(s Status, start, end, now time.Time) Phase {
	switch {
	case s != Confirmed:
		return ""
	case now.Before(start):
		return Upcoming
	case now.After(end):
		return Completed
	default:
		return InProgress
	}
}

// holdExpiry is min(now + window, start - before).
func holdExpiry(now, start time.Time, window, before time.Duration) time.Time {
	end := now.Add(window)
	if latest := start.Add(-before); latest.Before(end) {
		return latest
	}
	return end
}

// Booking is one court reservation.
type Booking struct {
	ID            uuid.UUID
	VenueID       uuid.UUID
	CourtID       uuid.UUID
	UserID        *uuid.UUID
	Kind          Kind
	Status        Status
	StartsAt      time.Time
	EndsAt        time.Time
	Hours         int
	HourlyPrice   int64 `gorm:"column:hourly_price_snapshot"`
	TotalAmount   int64
	HoldExpiresAt *time.Time
	CustomerName  *string
	CustomerPhone []byte `gorm:"column:customer_phone_enc"`
	CreatedBy     uuid.UUID
	CancelledBy   *uuid.UUID
	CancelReason  *string
	CreatedAt     time.Time
}

func (b Booking) change(to Status, actor Actor, now time.Time) Change {
	return Change{From: b.Status, To: to, Actor: actor, Kind: b.Kind,
		StartsAt: b.StartsAt, HoldExpiresAt: b.HoldExpiresAt, Now: now}
}

// CourtRef names the court of a booking.
type CourtRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Type string    `json:"type"`
}

// PaymentSummary is what a booking shows about its latest payment.
type PaymentSummary struct {
	ID     uuid.UUID `json:"id"`
	Status string    `json:"status"`
	Method *string   `json:"method"`
}

// RefundSummary is what a booking shows about its refund.
type RefundSummary struct {
	Status string `json:"status"`
	Amount int64  `json:"amount"`
}

// View is a booking as the API shows it. It is also what an idempotent repeat
// returns, so it round-trips through JSON.
type View struct {
	ID            uuid.UUID       `json:"id"`
	Court         CourtRef        `json:"court"`
	Kind          Kind            `json:"kind"`
	Status        Status          `json:"status"`
	Phase         Phase           `json:"phase"`
	StartsAt      time.Time       `json:"starts_at"`
	EndsAt        time.Time       `json:"ends_at"`
	Hours         int             `json:"hours"`
	HourlyPrice   int64           `json:"hourly_price"`
	TotalAmount   int64           `json:"total_amount"`
	HoldExpiresAt *time.Time      `json:"hold_expires_at"`
	Payment       *PaymentSummary `json:"payment"`
	Refund        *RefundSummary  `json:"refund"`
	CreatedAt     time.Time       `json:"created_at"`
	// Admin views only.
	UserID        *uuid.UUID `json:"user_id,omitempty"`
	CustomerName  *string    `json:"customer_name,omitempty"`
	CustomerEmail string     `json:"customer_email,omitempty"`
	CustomerPhone string     `json:"customer_phone,omitempty"`
}
