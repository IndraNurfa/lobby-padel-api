// Package clock is the single source of "now" so tests can freeze time.
// It also embeds the timezone database so Asia/Jakarta loads on minimal images.
package clock

import (
	"sync"
	"time"
	_ "time/tzdata" // Asia/Jakarta must load even on images without zoneinfo
)

// VenueTimeZone is the IANA name of the venue's local time zone (D-008).
const VenueTimeZone = "Asia/Jakarta"

// Jakarta is the venue location (GMT+7, no daylight saving).
var Jakarta = mustLoad(VenueTimeZone)

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic("clock: cannot load " + name + ": " + err.Error())
	}
	return loc
}

// Clock returns the current instant.
type Clock interface {
	Now() time.Time
}

// System is the production clock. Instants are UTC internally.
type System struct{}

// Now returns the current time in UTC.
func (System) Now() time.Time { return time.Now().UTC() }

// Fake is a manually controlled clock for tests. It is safe for concurrent use.
type Fake struct {
	mu sync.Mutex
	t  time.Time
}

// NewFake starts a fake clock at t.
func NewFake(t time.Time) *Fake { return &Fake{t: t.UTC()} }

// Now returns the fake time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

// Set moves the fake clock to t.
func (f *Fake) Set(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = t.UTC()
}

// Advance moves the fake clock forward by d.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
}
