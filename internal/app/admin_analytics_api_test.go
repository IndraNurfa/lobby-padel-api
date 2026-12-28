package app

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
)

// The seeded week is Monday 30 November to Sunday 6 December 2026: one ISO
// week in two months. Every expected number below is worked out by hand.
const (
	seededRange = "from=2026-11-30&to=2026-12-06"
	apiPath     = "/v1/admin/analytics/"
)

// at is a venue local instant; month 11 or 12 of 2026.
func at(month time.Month, day, hour int) time.Time {
	return time.Date(2026, month, day, hour, 0, 0, 0, clock.Jakarta)
}

type seedVenue struct {
	h            *harness
	venue, admin uuid.UUID
}

func (s seedVenue) booking(court, kind, status string, start time.Time, hours int, created time.Time) {
	s.h.t.Helper()
	var user, customer, hold any = s.admin, nil, nil
	if kind == "WALK_IN" {
		user, customer = nil, "Budi"
	}
	if status == "PENDING_PAYMENT" {
		hold = created.Add(time.Hour)
	}
	s.h.exec(`INSERT INTO bookings (id, venue_id, court_id, user_id, kind, status, starts_at, ends_at, hours,
		hourly_price_snapshot, total_amount, hold_expires_at, customer_name, created_by, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::int,1000,1000*$9::int,$10,$11,$12,$13)`,
		uuid.NewString(), s.venue, court, user, kind, status, start, start.Add(time.Duration(hours)*time.Hour),
		hours, hold, customer, s.admin, created)
}

func (s seedVenue) block(court string, from, to time.Time, cancelled any) {
	s.h.t.Helper()
	s.h.exec(`INSERT INTO court_blocks (id, venue_id, court_id, starts_at, ends_at, reason, created_by, cancelled_at)
		VALUES ($1,$2,$3,$4,$5,'repair',$6,$7)`, uuid.NewString(), s.venue, court, from, to, s.admin, cancelled)
}

func (s seedVenue) ledger(kind string, cash, liability int, when time.Time, reverses any) string {
	s.h.t.Helper()
	id := uuid.NewString()
	s.h.exec(`INSERT INTO ledger_entries (id, venue_id, entry_type, cash_delta, refund_liability_delta,
		occurred_at, reverses_entry_id) VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, s.venue, kind, cash, liability, when, reverses)
	return id
}

// seedAnalytics fills the harness venue. Court 4 is inactive.
func seedAnalytics(h *harness) {
	h.t.Helper()
	s := seedVenue{h, h.venue, h.admin}
	c1, c2, c3, c4 := h.courts[0], h.courts[1], h.courts[2], h.courts[3]
	h.exec(`UPDATE courts SET is_active=false WHERE id=$1`, c4)

	// Local midnight on Monday is still Sunday in UTC.
	s.booking(c1, "ONLINE", "CONFIRMED", at(11, 30, 0), 1, at(11, 30, 0))
	s.booking(c1, "ONLINE", "CONFIRMED", at(11, 30, 18), 2, at(11, 29, 23).Add(59*time.Minute)) // created before
	s.booking(c1, "WALK_IN", "CONFIRMED", at(12, 1, 18), 3, at(12, 1, 8))
	s.booking(c2, "ONLINE", "CONFIRMED", at(12, 5, 18), 2, at(12, 1, 9))
	s.booking(c2, "ONLINE", "CANCELLED", at(12, 2, 19), 1, at(12, 2, 10))
	s.booking(c3, "ONLINE", "CANCELLED", at(11, 30, 19), 2, at(11, 30, 10))
	s.booking(c3, "ONLINE", "EXPIRED", at(12, 3, 18), 1, at(12, 3, 10))
	s.booking(c3, "ONLINE", "PENDING_PAYMENT", at(12, 6, 10), 1, at(12, 6, 23).Add(59*time.Minute))
	s.booking(c4, "ONLINE", "CONFIRMED", at(12, 6, 18), 2, at(12, 4, 10))
	// Outside the range: Monday 7 December 00:00 (Sunday in UTC) and Sunday 29 November.
	s.booking(c1, "ONLINE", "CONFIRMED", at(12, 7, 0), 1, at(12, 7, 0))
	s.booking(c1, "ONLINE", "CANCELLED", at(11, 29, 18), 1, at(11, 29, 10))

	s.block(c1, at(12, 1, 10), at(12, 1, 12), nil)         // 2h on Tuesday
	s.block(c2, at(12, 2, 5), at(12, 2, 9), nil)           // 07-09 only: 2h
	s.block(c2, at(12, 4, 20), at(12, 5, 9), nil)          // Friday 20-22 and Saturday 07-09
	s.block(c3, at(12, 3, 9), at(12, 3, 12), at(12, 2, 9)) // removed: ignored
	s.block(c4, at(12, 1, 7), at(12, 1, 22), nil)          // inactive court

	s.ledger("PAYMENT_RECEIVED", 500000, 0, at(11, 30, 0), nil)
	s.ledger("PAYMENT_RECEIVED", 100000, 0, at(11, 30, 0).Add(-time.Second), nil)
	offline := s.ledger("OFFLINE_PAYMENT_RECORDED", 750000, 0, at(12, 1, 10), nil)
	s.ledger("REFUND_OWED", 0, 200000, at(12, 2, 11), nil)
	paid := s.ledger("REFUND_PAID", -200000, -200000, at(12, 2, 12), nil)
	s.ledger("REVERSAL", -750000, 0, at(12, 3, 9), offline)
	s.ledger("REVERSAL", 200000, 200000, at(12, 5, 9), paid)
	s.ledger("PAYMENT_RECEIVED", 300000, 0, at(12, 7, 0).Add(-time.Second), nil)
	s.ledger("PAYMENT_RECEIVED", 999000, 0, at(12, 7, 0), nil)
}

// otherVenue has data in the same week, no opening hours, and its own admin.
func otherVenue(h *harness) (token string) {
	h.t.Helper()
	s := seedVenue{h, uuid.New(), uuid.New()}
	kind, court := uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO venues (id, name, created_at) VALUES ($1,'Other', now() + interval '1 day')`, s.venue)
	h.exec(`INSERT INTO users (id, venue_id, email, full_name, password_hash, role, status)
		VALUES ($1,$2,'other@example.test','Other','x','ADMIN','ACTIVE')`, s.admin, s.venue)
	h.exec(`INSERT INTO court_types (id, venue_id, name, hourly_price) VALUES ($1,$2,'T',1000)`, kind, s.venue)
	h.exec(`INSERT INTO courts (id, venue_id, court_type_id, name) VALUES ($1,$2,$3,'Elsewhere')`, court, s.venue, kind)
	s.booking(court, "ONLINE", "CONFIRMED", at(12, 1, 18), 3, at(12, 1, 8))
	s.ledger("PAYMENT_RECEIVED", 42, 0, at(12, 1, 10), nil)
	h.ids["other"] = auth.Identity{UserID: s.admin, VenueID: s.venue, Role: auth.RoleAdmin, Status: auth.StatusActive}
	return "other"
}

func rows(o obj) []obj { return items(obj{"items": o["rows"]}) }

// flat renders rows as one line each, with the named fields; floats to 6 places.
func flat(o obj, fields ...string) string {
	out := ""
	for _, r := range rows(o) {
		for i, f := range fields {
			if i > 0 {
				out += " "
			}
			switch v := r[f].(type) {
			case float64:
				out += fmt.Sprint(math.Round(v*1e6) / 1e6)
			default:
				out += fmt.Sprint(v)
			}
		}
		out += "\n"
	}
	return out
}

func TestAnalyticsFigures(t *testing.T) {
	h := newHarness(t)
	seedAnalytics(h)
	other := otherVenue(h)

	get := func(name, query string) obj {
		return h.call("admin", "GET", apiPath+name+"?"+query, "", 200)
	}
	check := func(label, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s:\ngot:\n%swant:\n%s", label, got, want)
		}
	}
	figure := func(o obj, k string, want float64) {
		t.Helper()
		if got, ok := o[k].(float64); !ok || math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v, want %v", k, o[k], want)
		}
	}

	sum := get("summary", seededRange)
	for k, want := range map[string]float64{
		"bookings_confirmed": 5, "bookings_cancelled": 2, "hours_booked": 10,
		"cash_received": 800000, "cash_refunded": 0, "net_cash": 800000,
		"cancellation_rate": 2.0 / 7, "expiry_rate": 1.0 / 7,
		// Active courts 1 to 3: 6+2+0 booked of 105+101+107 hours.
		"utilization_rate": 8.0 / 313,
	} {
		figure(sum, k, want)
	}

	b := []string{"period", "confirmed", "cancelled"}
	check("bookings by day", flat(get("bookings", seededRange), b...),
		"2026-11-30 2 1\n2026-12-01 1 0\n2026-12-02 0 1\n2026-12-03 0 0\n2026-12-04 0 0\n2026-12-05 1 0\n2026-12-06 1 0\n")
	check("bookings by week", flat(get("bookings", seededRange+"&granularity=week"), b...), "2026-11-30 5 2\n")
	check("bookings by month", flat(get("bookings", seededRange+"&granularity=month"), b...),
		"2026-11-01 2 1\n2026-12-01 3 1\n")
	// The week is keyed by its Monday even when the range starts later.
	check("partial week", flat(get("bookings", "from=2026-12-05&to=2026-12-07&granularity=week"), b...),
		"2026-11-30 2 0\n2026-12-07 1 0\n")

	m := []string{"period", "received", "refunded", "net"}
	check("revenue by day", flat(get("revenue", seededRange), m...),
		"2026-11-30 500000 0 500000\n2026-12-01 750000 0 750000\n2026-12-02 0 200000 -200000\n"+
			"2026-12-03 -750000 0 -750000\n2026-12-04 0 0 0\n2026-12-05 0 -200000 200000\n2026-12-06 300000 0 300000\n")
	check("revenue by week", flat(get("revenue", seededRange+"&granularity=week"), m...), "2026-11-30 800000 0 800000\n")
	check("revenue by month", flat(get("revenue", seededRange+"&granularity=month"), m...),
		"2026-11-01 500000 0 500000\n2026-12-01 300000 0 300000\n")

	u := []string{"period", "court_name", "booked_hours", "available_hours", "rate"}
	check("utilization by week", flat(get("utilization", seededRange+"&granularity=week"), u...),
		"2026-11-30 Court 1 6 105 0.057143\n2026-11-30 Court 2 2 101 0.019802\n2026-11-30 Court 3 0 107 0\n")
	check("utilization by month", flat(get("utilization", seededRange+"&granularity=month"), u...),
		"2026-11-01 Court 1 3 15 0.2\n2026-11-01 Court 2 0 15 0\n2026-11-01 Court 3 0 15 0\n"+
			"2026-12-01 Court 1 3 90 0.033333\n2026-12-01 Court 2 2 86 0.023256\n2026-12-01 Court 3 0 92 0\n")
	check("utilization of one Friday", flat(get("utilization", "from=2026-12-04&to=2026-12-04"), "court_name", "available_hours"),
		"Court 1 15\nCourt 2 13\nCourt 3 15\n")

	c := []string{"period", "created", "cancelled", "expired", "cancellation_rate", "expiry_rate"}
	check("cancellations by month", flat(get("cancellations", seededRange+"&granularity=month"), c...),
		"2026-11-01 2 1 0 0.5 0\n2026-12-01 5 1 1 0.2 0.2\n")
	check("cancellations by week", flat(get("cancellations", seededRange+"&granularity=week"), c...),
		"2026-11-30 7 2 1 0.285714 0.142857\n")
	check("nothing created", flat(get("cancellations", "from=2026-12-05&to=2026-12-05"), c...), "2026-12-05 0 0 0 0 0\n")

	check("peak hours", flat(get("peak-hours", seededRange), "day_type", "hour", "bookings"),
		"WEEKDAY 0 1\nWEEKDAY 18 2\nWEEKEND 18 2\n")

	// The other venue sees only its own rows; without opening hours the rate is 0.
	o := h.call(other, "GET", apiPath+"summary?"+seededRange, "", 200)
	for k, want := range map[string]float64{"bookings_confirmed": 1, "hours_booked": 3, "cash_received": 42, "utilization_rate": 0} {
		figure(o, k, want)
	}
	check("other venue", flat(h.call(other, "GET", apiPath+"utilization?"+seededRange+"&granularity=week", "", 200), u...),
		"2026-11-30 Elsewhere 3 0 0\n")
}

func TestAnalyticsRangeAndAccess(t *testing.T) {
	h := newHarness(t)
	player, _ := h.player()
	for _, name := range []string{"summary", "bookings", "revenue", "utilization", "cancellations", "peak-hours"} {
		path := apiPath + name
		h.call(player, "GET", path, "", 403)
		h.call("", "GET", path, "", 401)
		out := h.call("admin", "GET", path, "", 200)
		from, err1 := time.Parse(time.DateOnly, fmt.Sprint(out["from"]))
		to, err2 := time.Parse(time.DateOnly, fmt.Sprint(out["to"]))
		if err1 != nil || err2 != nil || to.Sub(from) != 29*24*time.Hour {
			t.Errorf("%s default range = %v to %v", name, out["from"], out["to"])
		}
		for _, q := range []string{
			"from=2026-12-02&to=2026-12-01", "from=2026-01-01&to=2027-01-02", "from=01-12-2026",
			"to=2026-02-30", "granularity=year", "from=0001-01-01&to=9999-12-31",
		} {
			h.call("admin", "GET", path+"?"+q, "", 422)
		}
		h.call("admin", "GET", path+"?from=2026-01-01&to=2027-01-01", "", 200) // 366 days
	}
}
