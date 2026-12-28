package analytics

import (
	"testing"
	"time"
)

func ptr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func TestParsePeriod(t *testing.T) {
	// 18:00 UTC on 24 December is already 25 December at the venue.
	now := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	for _, c := range []struct{ from, to, gran, wantFrom, wantTo, wantGran string }{
		{"", "", "", "2026-11-26", "2026-12-25", "day"},
		{"", "2026-03-15", "week", "2026-02-14", "2026-03-15", "week"},
		{"2026-12-25", "", "month", "2026-12-25", "2026-12-25", "month"},
		{"2028-01-01", "2028-12-31", "", "2028-01-01", "2028-12-31", "day"}, // leap year, 366 days
	} {
		got, err := parsePeriod(now, params{ptr(c.from), ptr(c.to), ptr(c.gran)})
		want := period{c.wantFrom, c.wantTo, c.wantGran}
		if err != nil || got != want {
			t.Errorf("parsePeriod(%q, %q, %q) = %v, %v; want %v", c.from, c.to, c.gran, got, err, want)
		}
	}
	for _, c := range []struct{ from, to, gran string }{
		{"2026-12-26", "", ""}, // after today
		{"2027-01-01", "2028-01-02", ""},
		{"x", "", ""},
		{"", "2026-13-01", ""},
		{"", "", "hour"},
		{"0000-01-01", "0000-01-05", ""},
		{"", "0001-01-05", ""}, // the default start would be before year 1
	} {
		if _, err := parsePeriod(now, params{ptr(c.from), ptr(c.to), ptr(c.gran)}); err == nil {
			t.Errorf("parsePeriod(%q, %q, %q) accepted", c.from, c.to, c.gran)
		}
	}
}
