package refund

// The read side of the ledger. These queries reach the database through
// Store.Conn, so this file needs no GORM import. They join venues only for the
// time zone that dates and days are read in.

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// ledgerQuery selects the entries of one venue; zero values do not filter.
type ledgerQuery struct {
	venueID           uuid.UUID
	from, to          string // local dates YYYY-MM-DD, both inclusive
	entryType, method string
}

const ledgerFrom = " FROM ledger_entries l JOIN venues v ON v.id = l.venue_id WHERE "

// The first instant of a local date, and the first instant after it.
const (
	dayStart = "(CAST(? AS date)::timestamp AT TIME ZONE v.timezone)"
	dayEnd   = "((CAST(? AS date) + 1)::timestamp AT TIME ZONE v.timezone)"
)

func (q ledgerQuery) where() (string, []any) {
	where, args := "l.venue_id = ?", []any{q.venueID}
	and := func(cond, v string) {
		if v != "" {
			where, args = where+" AND "+cond, append(args, v)
		}
	}
	and("l.occurred_at >= "+dayStart, q.from)
	and("l.occurred_at < "+dayEnd, q.to)
	and("l.entry_type = ?", q.entryType)
	and("l.method = ?", q.method)
	return where, args
}

type ledgerRow struct {
	ID                                         uuid.UUID
	EntryType, Timezone                        string
	CashDelta, RefundLiabilityDelta            int64
	Method, Note                               *string
	BookingID, PaymentID, RefundID, RecordedBy *uuid.UUID
	OccurredAt                                 time.Time
}

const ledgerSelect = `SELECT l.id, l.entry_type, l.cash_delta, l.refund_liability_delta, l.method, l.note,
	l.booking_id, l.payment_id, l.refund_id, l.recorded_by, l.occurred_at, v.timezone` + ledgerFrom

const newestFirst = " ORDER BY l.occurred_at DESC, l.id DESC"

// localize puts every occurred_at in the venue's time zone.
func localize(rows []ledgerRow) error {
	if len(rows) == 0 {
		return nil
	}
	loc, err := time.LoadLocation(rows[0].Timezone) // one venue per query
	if err != nil {
		return fmt.Errorf("refund: venue time zone: %w", err)
	}
	for i := range rows {
		rows[i].OccurredAt = rows[i].OccurredAt.In(loc)
	}
	return nil
}

func listLedger(ctx context.Context, store *db.Store, q ledgerQuery, limit, offset int) ([]ledgerRow, int, error) {
	where, args := q.where()
	var total int
	if err := store.Conn(ctx).Raw("SELECT count(*)"+ledgerFrom+where, args...).Scan(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("refund: count ledger: %w", err)
	}
	var rows []ledgerRow
	err := store.Conn(ctx).Raw(ledgerSelect+where+newestFirst+" LIMIT ? OFFSET ?", append(args, limit, offset)...).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("refund: list ledger: %w", err)
	}
	return rows, total, localize(rows)
}

func allLedger(ctx context.Context, store *db.Store, q ledgerQuery) ([]ledgerRow, error) {
	where, args := q.where()
	var rows []ledgerRow
	if err := store.Conn(ctx).Raw(ledgerSelect+where+newestFirst, args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("refund: export ledger: %w", err)
	}
	return rows, localize(rows)
}

type cashRow struct {
	Key                 string
	CashIn, RefundsPaid int64
}

// Keys of the summary rows. Entries without a method are grouped as "unknown".
const (
	byDay    = "to_char(l.occurred_at AT TIME ZONE v.timezone, 'YYYY-MM-DD')"
	byMethod = "COALESCE(l.method, 'unknown')"
)

// cashByKey sums the entries that moved money, grouped by byDay or byMethod.
// A REVERSAL carries the opposite sign of the entry it corrects, so it reduces
// that side instead of counting on the other one, as in v_revenue_daily.
func cashByKey(ctx context.Context, store *db.Store, q ledgerQuery, key string) ([]cashRow, error) {
	where, args := q.where()
	var rows []cashRow
	err := store.Conn(ctx).Raw("SELECT "+key+` AS key,
		COALESCE(SUM(l.cash_delta) FILTER (WHERE (l.cash_delta > 0) <> (l.entry_type = 'REVERSAL')), 0)::bigint AS cash_in,
		COALESCE(-SUM(l.cash_delta) FILTER (WHERE (l.cash_delta < 0) <> (l.entry_type = 'REVERSAL')), 0)::bigint AS refunds_paid`+
		ledgerFrom+where+" AND l.cash_delta <> 0 GROUP BY 1 ORDER BY 1", args...).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("refund: ledger summary: %w", err)
	}
	return rows, nil
}

// outstanding is what the venue owed players at the end of q.to.
func outstanding(ctx context.Context, store *db.Store, q ledgerQuery) (int64, error) {
	where, args := ledgerQuery{venueID: q.venueID, to: q.to}.where()
	var n int64
	err := store.Conn(ctx).Raw("SELECT COALESCE(SUM(l.refund_liability_delta), 0)::bigint"+ledgerFrom+where, args...).Scan(&n).Error
	if err != nil {
		return 0, fmt.Errorf("refund: outstanding refunds: %w", err)
	}
	return n, nil
}

// CheckInvariant compares the refunds the ledger says are owed with the sum of
// the REFUND_PENDING refunds (LLD 02 section 2.4). They are equal unless a
// writer is broken. One statement reads both, so they come from one snapshot.
func CheckInvariant(ctx context.Context, store *db.Store) (liability, pending int64, err error) {
	var out struct{ Liability, Pending int64 }
	err = store.Conn(ctx).Raw(`SELECT
		(SELECT COALESCE(SUM(refund_liability_delta), 0) FROM ledger_entries)::bigint AS liability,
		(SELECT COALESCE(SUM(amount), 0) FROM refunds WHERE status = 'REFUND_PENDING')::bigint AS pending`).Scan(&out).Error
	if err != nil {
		return 0, 0, fmt.Errorf("refund: ledger invariant: %w", err)
	}
	return out.Liability, out.Pending, nil
}
