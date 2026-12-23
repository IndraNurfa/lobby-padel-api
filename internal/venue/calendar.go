// Package venue owns the venue settings, opening hours, court types, courts
// and maintenance blocks.
package venue

import (
	"fmt"
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
)

// This file is the only place that does local-time math (LLD 01 section 4).

// DayType selects which opening hours apply.
type DayType string

// The two day types: Saturday and Sunday are the weekend.
const (
	Weekday DayType = "WEEKDAY"
	Weekend DayType = "WEEKEND"
)

// Hours are whole opening hours; Close may be 24 (midnight).
type Hours struct{ Open, Close int }

// Date is a calendar day in venue local time.
type Date struct{ midnight time.Time }

// ParseDate reads YYYY-MM-DD.
func ParseDate(s string) (Date, error) {
	t, err := time.ParseInLocation(time.DateOnly, s, clock.Jakarta)
	if err != nil {
		return Date{}, fmt.Errorf("venue: invalid date: %w", err)
	}
	return Date{t}, nil
}

// LocalDate is the venue's date at the instant t.
func LocalDate(t time.Time) Date {
	y, m, d := t.In(clock.Jakarta).Date()
	return Date{time.Date(y, m, d, 0, 0, 0, 0, clock.Jakarta)}
}

// At is the instant of the given local hour on this date (24 is midnight).
func (d Date) At(hour int) time.Time { return d.midnight.Add(time.Duration(hour) * time.Hour) }

// AddDays returns the date n days later.
func (d Date) AddDays(n int) Date { return Date{d.midnight.AddDate(0, 0, n)} }

// Before reports whether d is an earlier day than o.
func (d Date) Before(o Date) bool { return d.midnight.Before(o.midnight) }

func (d Date) String() string { return d.midnight.Format(time.DateOnly) }

// DayType tells whether weekday or weekend hours apply.
func (d Date) DayType() DayType {
	switch d.midnight.Weekday() {
	case time.Saturday, time.Sunday:
		return Weekend
	default:
		return Weekday
	}
}

// Calendar answers questions about opening hours.
type Calendar struct{ hours map[DayType]Hours }

// NewCalendar builds a calendar; a day type without hours is closed.
func NewCalendar(hours map[DayType]Hours) Calendar { return Calendar{hours} }

// OpeningRange returns the opening and closing instants of a date.
func (c Calendar) OpeningRange(d Date) (open, closing time.Time, ok bool) {
	h, ok := c.hours[d.DayType()]
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	return d.At(h.Open), d.At(h.Close), true
}

// Slots returns the start of every one-hour slot of a date.
func (c Calendar) Slots(d Date) []time.Time {
	open, closing, ok := c.OpeningRange(d)
	if !ok {
		return nil
	}
	var out []time.Time
	for t := open; t.Before(closing); t = t.Add(time.Hour) {
		out = append(out, t)
	}
	return out
}

// WithinHours reports whether [start, end) lies inside one day's opening hours.
func (c Calendar) WithinHours(start, end time.Time) bool {
	open, closing, ok := c.OpeningRange(LocalDate(start))
	return ok && end.After(start) && !start.Before(open) && !end.After(closing)
}

// HoursBetween counts the whole hours from start to end.
func HoursBetween(start, end time.Time) int { return int(end.Sub(start) / time.Hour) }
