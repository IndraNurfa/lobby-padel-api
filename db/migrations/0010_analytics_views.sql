-- +goose Up
-- Dates are grouped in venue local time (GMT+7), see LLD 02 section 5.
CREATE VIEW v_booking_facts AS
SELECT b.id AS booking_id,
       b.venue_id,
       b.court_id,
       b.kind,
       b.status,
       b.hours,
       b.total_amount,
       b.starts_at,
       (b.starts_at AT TIME ZONE 'Asia/Jakarta')::date                          AS local_date,
       extract(hour FROM b.starts_at AT TIME ZONE 'Asia/Jakarta')::int          AS local_hour,
       CASE WHEN extract(isodow FROM b.starts_at AT TIME ZONE 'Asia/Jakarta') >= 6
            THEN 'WEEKEND' ELSE 'WEEKDAY' END                                   AS day_type,
       b.created_at,
       (b.created_at AT TIME ZONE 'Asia/Jakarta')::date                         AS created_local_date
FROM bookings b;

CREATE VIEW v_revenue_daily AS
SELECT l.venue_id,
       (l.occurred_at AT TIME ZONE 'Asia/Jakarta')::date AS local_date,
       -- A REVERSAL carries the opposite sign of the entry it corrects, so it
       -- reduces that side instead of counting on the other one.
       COALESCE(SUM(l.cash_delta) FILTER (
         WHERE (l.cash_delta > 0) <> (l.entry_type = 'REVERSAL')), 0)  AS received,
       COALESCE(-SUM(l.cash_delta) FILTER (
         WHERE (l.cash_delta < 0) <> (l.entry_type = 'REVERSAL')), 0) AS refunded,
       SUM(l.cash_delta)                                               AS net
FROM ledger_entries l
GROUP BY l.venue_id, (l.occurred_at AT TIME ZONE 'Asia/Jakarta')::date;

GRANT SELECT ON v_booking_facts, v_revenue_daily TO lobby_app, lobby_readonly;

-- +goose Down
DROP VIEW v_revenue_daily, v_booking_facts;
