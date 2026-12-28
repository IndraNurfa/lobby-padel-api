package analytics

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// Repository runs the reporting queries of one venue.
type Repository struct{ store *db.Store }

// days lists every date of the range with the key of its period: the date
// itself, the Monday of its ISO week or the first day of its month. Parameters
// are cast with CAST because GORM does not end a name at "::".
const days = `WITH days AS (
	SELECT d AS day, date_trunc(@unit, CAST(d AS timestamp))::date AS key
	FROM (SELECT CAST(@from AS date) + i AS d
	      FROM generate_series(0, CAST(@to AS date) - CAST(@from AS date)) AS i) s
)`

func (r Repository) query(ctx context.Context, venueID uuid.UUID, p period, q string, out any) error {
	err := r.store.Conn(ctx).Raw(q, map[string]any{
		"venue": venueID, "from": p.From, "to": p.To, "unit": p.Granularity,
	}).Scan(out).Error
	if err != nil {
		return fmt.Errorf("analytics: %w", err)
	}
	return nil
}

type bookingRow struct {
	Period               string
	Confirmed, Cancelled int
}

// bookings counts bookings of every kind by the date they start.
func (r Repository) bookings(ctx context.Context, venueID uuid.UUID, p period) ([]bookingRow, error) {
	var out []bookingRow
	err := r.query(ctx, venueID, p, days+`
		SELECT days.key::text AS period,
		       count(*) FILTER (WHERE f.status = 'CONFIRMED') AS confirmed,
		       count(*) FILTER (WHERE f.status = 'CANCELLED') AS cancelled
		FROM days
		LEFT JOIN v_booking_facts f ON f.venue_id = @venue AND f.local_date = days.day
		GROUP BY days.key ORDER BY days.key`, &out)
	return out, err
}

type revenueRow struct {
	Period                  string
	Received, Refunded, Net int64
}

// revenue sums the ledger by the date of each entry.
func (r Repository) revenue(ctx context.Context, venueID uuid.UUID, p period) ([]revenueRow, error) {
	var out []revenueRow
	err := r.query(ctx, venueID, p, days+`
		SELECT days.key::text AS period,
		       COALESCE(sum(v.received), 0)::bigint AS received,
		       COALESCE(sum(v.refunded), 0)::bigint AS refunded,
		       COALESCE(sum(v.net), 0)::bigint AS net
		FROM days
		LEFT JOIN v_revenue_daily v ON v.venue_id = @venue AND v.local_date = days.day
		GROUP BY days.key ORDER BY days.key`, &out)
	return out, err
}

type utilizationRow struct {
	Period         string
	CourtID        uuid.UUID
	CourtName      string
	BookedHours    int
	AvailableHours int
}

// utilization gives, per active court and period, the confirmed hours and the
// opening hours left after maintenance blocks. Removed blocks do not count,
// and only the part of a block inside the opening hours is taken off.
func (r Repository) utilization(ctx context.Context, venueID uuid.UUID, p period) ([]utilizationRow, error) {
	var out []utilizationRow
	err := r.query(ctx, venueID, p, days+`,
	open AS (
		SELECT days.day, days.key,
		       (days.day + h.open_time) AT TIME ZONE 'Asia/Jakarta' AS opens,
		       (days.day + h.close_time) AT TIME ZONE 'Asia/Jakarta' AS closes
		FROM days
		LEFT JOIN venue_hours h ON h.venue_id = @venue AND h.day_type =
			CASE WHEN extract(isodow FROM days.day) >= 6 THEN 'WEEKEND' ELSE 'WEEKDAY' END
	),
	booked AS (
		SELECT court_id, local_date, sum(hours) AS hours
		FROM v_booking_facts
		WHERE venue_id = @venue AND status = 'CONFIRMED'
		  AND local_date BETWEEN CAST(@from AS date) AND CAST(@to AS date)
		GROUP BY court_id, local_date
	)
	SELECT o.key::text AS period, c.id AS court_id, c.name AS court_name,
	       COALESCE(sum(b.hours), 0)::int AS booked_hours,
	       COALESCE(sum(extract(epoch FROM o.closes - o.opens) / 3600 - x.hours), 0)::int AS available_hours
	FROM courts c
	CROSS JOIN open o
	LEFT JOIN booked b ON b.court_id = c.id AND b.local_date = o.day
	LEFT JOIN LATERAL (
		SELECT COALESCE(sum(extract(epoch FROM
		       LEAST(k.ends_at, o.closes) - GREATEST(k.starts_at, o.opens)) / 3600), 0) AS hours
		FROM court_blocks k
		WHERE k.venue_id = @venue AND k.court_id = c.id AND k.cancelled_at IS NULL
		  AND k.starts_at < o.closes AND k.ends_at > o.opens
	) x ON true
	WHERE c.venue_id = @venue AND c.is_active
	GROUP BY o.key, c.id, c.name
	ORDER BY o.key, c.name, c.id`, &out)
	return out, err
}

type cancellationRow struct {
	Period                      string
	Created, Cancelled, Expired int
}

// cancellations follows the online bookings by the date they were created.
func (r Repository) cancellations(ctx context.Context, venueID uuid.UUID, p period) ([]cancellationRow, error) {
	var out []cancellationRow
	err := r.query(ctx, venueID, p, days+`
		SELECT days.key::text AS period,
		       count(f.booking_id) AS created,
		       count(*) FILTER (WHERE f.status = 'CANCELLED') AS cancelled,
		       count(*) FILTER (WHERE f.status = 'EXPIRED') AS expired
		FROM days
		LEFT JOIN v_booking_facts f
		       ON f.venue_id = @venue AND f.kind = 'ONLINE' AND f.created_local_date = days.day
		GROUP BY days.key ORDER BY days.key`, &out)
	return out, err
}

type peakRow struct {
	DayType        string
	Hour, Bookings int
}

// peakHours counts confirmed bookings by start hour; empty hours are left out.
func (r Repository) peakHours(ctx context.Context, venueID uuid.UUID, p period) ([]peakRow, error) {
	var out []peakRow
	err := r.query(ctx, venueID, p, `
		SELECT day_type, local_hour AS hour, count(*) AS bookings
		FROM v_booking_facts
		WHERE venue_id = @venue AND status = 'CONFIRMED'
		  AND local_date BETWEEN CAST(@from AS date) AND CAST(@to AS date)
		GROUP BY day_type, local_hour
		ORDER BY day_type, local_hour`, &out)
	return out, err
}

// hoursBooked is the confirmed hours of the range on every court.
func (r Repository) hoursBooked(ctx context.Context, venueID uuid.UUID, p period) (int, error) {
	var n int
	err := r.query(ctx, venueID, p, `
		SELECT COALESCE(sum(hours), 0)::int FROM v_booking_facts
		WHERE venue_id = @venue AND status = 'CONFIRMED'
		  AND local_date BETWEEN CAST(@from AS date) AND CAST(@to AS date)`, &n)
	return n, err
}
