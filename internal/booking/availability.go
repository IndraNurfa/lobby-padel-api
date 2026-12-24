package booking

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
	"github.com/IndraNurfa/lobby-padel-api/internal/venue"
)

// Slot is one bookable hour of one court. It never says who holds it.
type Slot struct {
	CourtID   uuid.UUID
	StartsAt  time.Time
	Available bool
}

// Availability answers which hours can still be booked online.
type Availability struct {
	venue  *venue.Service
	claims *Claims
	clock  clock.Clock
}

// NewAvailability returns an Availability service.
func NewAvailability(v *venue.Service, claims *Claims, clk clock.Clock) *Availability {
	return &Availability{v, claims, clk}
}

// maxCourts bounds the all-courts query; one venue has a handful.
const maxCourts = 100

// Slots returns the hourly slots of a date, for one court or all of them. A
// slot is unavailable when it is claimed or starts sooner than the minimum
// online lead time.
func (a *Availability) Slots(ctx context.Context, date string, courtID *uuid.UUID) (venue.Date, []Slot, error) {
	day, err := venue.ParseDate(date)
	if err != nil {
		return day, nil, dateError("INVALID", "Use YYYY-MM-DD.")
	}
	v, err := a.venue.Settings(ctx)
	if err != nil {
		return day, nil, err
	}
	now := a.clock.Now()
	today := venue.LocalDate(now)
	if day.Before(today.AddDays(-1)) || today.AddDays(v.MaxAdvanceDays).Before(day) {
		return day, nil, dateError("OUT_OF_RANGE", "The date is outside the booking window.")
	}
	var courts []venue.Court
	if courtID != nil {
		c, err := a.venue.BookableCourt(ctx, v.ID, *courtID)
		if err != nil {
			return day, nil, err
		}
		courts = []venue.Court{c}
	} else if courts, _, err = a.venue.BookableCourts(ctx, v.ID, maxCourts, 0); err != nil {
		return day, nil, err
	}
	cal, err := a.venue.Calendar(ctx, v.ID)
	if err != nil {
		return day, nil, err
	}
	busy, err := a.claims.busy(ctx, v.ID, day.At(0), day.At(24))
	if err != nil {
		return day, nil, err
	}
	earliest := now.Add(time.Duration(v.MinOnlineLeadMinutes) * time.Minute)
	out := []Slot{}
	for _, c := range courts {
		for _, start := range cal.Slots(day) {
			free := !start.Before(earliest)
			for _, b := range busy {
				if b.CourtID == c.ID && start.Before(b.End) && b.Start.Before(start.Add(time.Hour)) {
					free = false
				}
			}
			out = append(out, Slot{c.ID, start, free})
		}
	}
	return day, out, nil
}

func dateError(code, message string) error {
	return problem.Validation(problem.FieldError{Field: "date", Code: code, Message: message})
}
