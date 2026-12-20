package clock

import (
	"sync"
	"testing"
	"time"
)

func TestJakartaIsPlusSevenAllYear(t *testing.T) {
	for _, m := range []time.Month{time.January, time.July} {
		ts := time.Date(2026, m, 15, 12, 0, 0, 0, time.UTC).In(Jakarta)
		if _, off := ts.Zone(); off != 7*3600 {
			t.Errorf("month %v: offset %d, want 25200", m, off)
		}
	}
}

func TestJakartaCrossesMidnight(t *testing.T) {
	utc := time.Date(2026, 12, 24, 17, 30, 0, 0, time.UTC)
	local := utc.In(Jakarta)
	if local.Day() != 25 || local.Hour() != 0 || local.Minute() != 30 {
		t.Errorf("got %v", local)
	}
}

func TestSystemClockIsUTCAndCurrent(t *testing.T) {
	before := time.Now().UTC()
	got := System{}.Now()
	if got.Location() != time.UTC {
		t.Errorf("location %v", got.Location())
	}
	if got.Before(before) || time.Since(got) > time.Minute {
		t.Errorf("system clock off: %v", got)
	}
}

func TestFakeClock(t *testing.T) {
	start := time.Date(2026, 12, 24, 19, 0, 0, 0, Jakarta)
	f := NewFake(start)
	if !f.Now().Equal(start) || f.Now().Location() != time.UTC {
		t.Fatalf("start: %v", f.Now())
	}
	f.Advance(75 * time.Minute)
	if want := start.Add(75 * time.Minute); !f.Now().Equal(want) {
		t.Errorf("advance: %v want %v", f.Now(), want)
	}
	f.Set(start)
	if !f.Now().Equal(start) {
		t.Error("set failed")
	}
}

func TestFakeClockConcurrent(t *testing.T) {
	f := NewFake(time.Unix(0, 0))
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); f.Advance(time.Second); _ = f.Now() }()
	}
	wg.Wait()
	if f.Now().Unix() != 50 {
		t.Errorf("got %d", f.Now().Unix())
	}
}

var _ Clock = System{}
var _ Clock = (*Fake)(nil)
