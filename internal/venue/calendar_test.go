package venue_test

import (
	"testing"
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/venue"
)

func wib(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, clock.Jakarta)
}

// Weekdays 07-22, weekends 07-24.
var cal = venue.NewCalendar(map[venue.DayType]venue.Hours{
	venue.Weekday: {Open: 7, Close: 22},
	venue.Weekend: {Open: 7, Close: 24},
})

func date(t *testing.T, s string) venue.Date {
	t.Helper()
	d, err := venue.ParseDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestParseDateRejectsBadInput(t *testing.T) {
	for _, s := range []string{"", "2026-12-32", "2026-02-29", "24-12-2026", "2026-12-24T00:00:00Z"} {
		if _, err := venue.ParseDate(s); err == nil {
			t.Errorf("ParseDate(%q) succeeded", s)
		}
	}
}

func TestLocalDateUsesVenueTimeNotUTC(t *testing.T) {
	// 00:30 local on the 21st is 17:30 UTC on the 20th.
	got := venue.LocalDate(wib(21, 0, 30).UTC())
	if got.String() != "2026-12-21" {
		t.Errorf("LocalDate = %s", got)
	}
}

func TestDayType(t *testing.T) {
	for s, want := range map[string]venue.DayType{
		"2026-12-25": venue.Weekday, // Friday
		"2026-12-26": venue.Weekend,
		"2026-12-27": venue.Weekend,
		"2026-12-28": venue.Weekday,
	} {
		if got := date(t, s).DayType(); got != want {
			t.Errorf("%s: %s, want %s", s, got, want)
		}
	}
}

func TestSlotsCoverOpeningHours(t *testing.T) {
	got := cal.Slots(date(t, "2026-12-24"))
	if len(got) != 15 || !got[0].Equal(wib(24, 7, 0)) || !got[14].Equal(wib(24, 21, 0)) {
		t.Errorf("weekday slots: %d %v", len(got), got)
	}
	// Closing at midnight: the last slot starts at 23:00 the same day.
	got = cal.Slots(date(t, "2026-12-26"))
	if len(got) != 17 || !got[16].Equal(wib(26, 23, 0)) {
		t.Errorf("weekend slots: %d %v", len(got), got)
	}
}

func TestWithinHours(t *testing.T) {
	for _, c := range []struct {
		name       string
		start, end time.Time
		want       bool
	}{
		{"first hour", wib(24, 7, 0), wib(24, 8, 0), true},
		{"ends at closing", wib(24, 20, 0), wib(24, 22, 0), true},
		{"past closing", wib(24, 21, 0), wib(24, 23, 0), false},
		{"before opening", wib(24, 6, 0), wib(24, 8, 0), false},
		{"ends at midnight", wib(26, 23, 0), wib(27, 0, 0), true},
		{"crosses midnight", wib(26, 23, 0), wib(27, 1, 0), false},
		{"empty", wib(24, 9, 0), wib(24, 9, 0), false},
		{"same instant in UTC", wib(24, 7, 0).UTC(), wib(24, 8, 0).UTC(), true},
	} {
		if got := cal.WithinHours(c.start, c.end); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHoursBetween(t *testing.T) {
	if got := venue.HoursBetween(wib(26, 23, 0), wib(27, 1, 0)); got != 2 {
		t.Errorf("HoursBetween = %d", got)
	}
}

func TestMissingDayTypeHasNoSlots(t *testing.T) {
	c := venue.NewCalendar(nil)
	if n := len(c.Slots(date(t, "2026-12-24"))); n != 0 {
		t.Errorf("slots = %d", n)
	}
}
