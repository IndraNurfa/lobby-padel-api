// Package payment owns payments and their history: offline payments at the
// desk, and Midtrans payments with their notifications and reconciliation.
package payment

import (
	"context"
	"fmt"
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/contact"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/booking"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/outbox"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
)

// Payments stores payments.
type Payments struct {
	store  *db.Store
	ledger *refund.Ledger
	outbox *outbox.Writer
}

var _ booking.Payments = (*Payments)(nil)

// New returns a Payments.
func New(store *db.Store, ledger *refund.Ledger, w *outbox.Writer) *Payments {
	return &Payments{store, ledger, w}
}

// RecordOffline implements booking.Payments.
func (p *Payments) RecordOffline(ctx context.Context, o booking.OfflinePayment) error {
	return p.store.WithTx(ctx, func(ctx context.Context) error {
		id := uuid.Must(uuid.NewV7())
		err := p.store.Conn(ctx).Exec(`INSERT INTO payments
			(id, venue_id, booking_id, provider, status, amount, method, paid_at, created_at, updated_at)
			VALUES (?, ?, ?, 'OFFLINE', 'PAID', ?, ?, ?, ?, ?)`,
			id, o.VenueID, o.BookingID, o.Amount, o.Method, o.At, o.At, o.At).Error
		if err != nil {
			return fmt.Errorf("payment: offline: %w", err)
		}
		err = p.store.Conn(ctx).Exec(`INSERT INTO payment_history (id, payment_id, to_status, source, created_at)
			VALUES (?, ?, 'PAID', 'ADMIN', ?)`, uuid.Must(uuid.NewV7()), id, o.At).Error
		if err != nil {
			return fmt.Errorf("payment: history: %w", err)
		}
		return p.ledger.Record(ctx, refund.Entry{VenueID: o.VenueID, BookingID: o.BookingID, PaymentID: id,
			RecordedBy: o.RecordedBy, Type: refund.OfflinePaymentRecorded, Method: o.Method,
			CashDelta: o.Amount, OccurredAt: o.At})
	})
}

// Summaries implements booking.Payments.
func (p *Payments) Summaries(ctx context.Context, bookingIDs []uuid.UUID) (map[uuid.UUID]booking.PaymentSummary, error) {
	ids := make([]string, len(bookingIDs))
	for i, id := range bookingIDs {
		ids[i] = id.String()
	}
	var rows []struct {
		BookingID, ID uuid.UUID
		Status        string
		Method        *string
	}
	err := p.store.Conn(ctx).Raw(`SELECT DISTINCT ON (booking_id) booking_id, id, status, method FROM payments
		WHERE booking_id IN ? ORDER BY booking_id, created_at DESC, id DESC`, ids).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("payment: summaries: %w", err)
	}
	out := make(map[uuid.UUID]booking.PaymentSummary, len(rows))
	for _, r := range rows {
		out[r.BookingID] = booking.PaymentSummary{ID: r.ID, Status: r.Status, Method: r.Method}
	}
	return out, nil
}

// record is a stored payment.
type record struct {
	ID, VenueID, BookingID uuid.UUID
	OrderID                string
	Status                 Status
	Amount                 int64
	SnapToken              *string
	SnapRedirectURL        *string
	ExpiresAt              *time.Time
	UpdatedAt              time.Time
}

const columns = `id, venue_id, booking_id, order_id, status, amount, snap_token, snap_redirect_url, expires_at, updated_at`

func (p *Payments) one(ctx context.Context, where string, args ...any) (record, bool, error) {
	var rows []record
	if err := p.store.Conn(ctx).Raw("SELECT "+columns+" FROM payments WHERE "+where, args...).Scan(&rows).Error; err != nil {
		return record{}, false, fmt.Errorf("payment: find: %w", err)
	}
	if len(rows) == 0 {
		return record{}, false, nil
	}
	return rows[0], true, nil
}

// attempts counts the Midtrans payments of a booking.
func (p *Payments) attempts(ctx context.Context, bookingID uuid.UUID) (int, error) {
	var n int
	err := p.store.Conn(ctx).Raw(`SELECT count(*) FROM payments WHERE booking_id = ? AND provider = 'MIDTRANS'`, bookingID).Scan(&n).Error
	if err != nil {
		return 0, fmt.Errorf("payment: attempts: %w", err)
	}
	return n, nil
}

func (p *Payments) insert(ctx context.Context, r record, now time.Time) error {
	err := p.store.Conn(ctx).Exec(`INSERT INTO payments
		(id, venue_id, booking_id, provider, order_id, status, amount, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, 'MIDTRANS', ?, 'PENDING', ?, ?, ?, ?)`,
		r.ID, r.VenueID, r.BookingID, r.OrderID, r.Amount, r.ExpiresAt, now, now).Error
	if err != nil {
		return fmt.Errorf("payment: insert: %w", err)
	}
	return p.history(ctx, r.ID, "", Pending, SourceSystem, "", "", now)
}

func (p *Payments) setSnap(ctx context.Context, id uuid.UUID, token, redirect string, now time.Time) error {
	err := p.store.Conn(ctx).Exec(`UPDATE payments SET snap_token = ?, snap_redirect_url = ?, updated_at = ? WHERE id = ?`,
		token, redirect, now, id).Error
	if err != nil {
		return fmt.Errorf("payment: snap: %w", err)
	}
	return nil
}

// setStatus moves a payment and writes its history row.
func (p *Payments) setStatus(ctx context.Context, r record, to Status, source string, n Notification, note string, now time.Time) error {
	err := p.store.Conn(ctx).Exec(`UPDATE payments SET status = ?, updated_at = ?,
		method = COALESCE(NULLIF(?, ''), method), midtrans_transaction_id = COALESCE(NULLIF(?, ''), midtrans_transaction_id),
		paid_at = CASE WHEN ? = 'PAID' THEN ?::timestamptz ELSE paid_at END
		WHERE id = ?`, to, now, n.PaymentType, n.TransactionID, to, now, r.ID).Error
	if err != nil {
		return fmt.Errorf("payment: status: %w", err)
	}
	return p.history(ctx, r.ID, r.Status, to, source, n.TransactionStatus, note, now)
}

func (p *Payments) history(ctx context.Context, id uuid.UUID, from, to Status, source, providerStatus, note string, now time.Time) error {
	err := p.store.Conn(ctx).Exec(`INSERT INTO payment_history
		(id, payment_id, from_status, to_status, source, midtrans_status, note, created_at)
		VALUES (?, ?, NULLIF(?, ''), ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?)`,
		uuid.Must(uuid.NewV7()), id, string(from), to, source, providerStatus, note, now).Error
	if err != nil {
		return fmt.Errorf("payment: history: %w", err)
	}
	return nil
}

func (p *Payments) markLate(ctx context.Context, id uuid.UUID, reason string) error {
	err := p.store.Conn(ctx).Exec(`UPDATE payments SET is_late = true, review_status = 'NEEDS_REVIEW', review_reason = ?
		WHERE id = ?`, reason, id).Error
	if err != nil {
		return fmt.Errorf("payment: late: %w", err)
	}
	return nil
}

// addEvent stores a notification. added is false for a repeat.
func (p *Payments) addEvent(ctx context.Context, orderID, key string, payload []byte, now time.Time) (added bool, err error) {
	res := p.store.Conn(ctx).Exec(`INSERT INTO payment_events (id, order_id, event_key, signature_valid, payload, received_at)
		VALUES (?, ?, ?, true, ?::jsonb, ?) ON CONFLICT (event_key) DO NOTHING`,
		uuid.Must(uuid.NewV7()), orderID, key, string(payload), now)
	if res.Error != nil {
		return false, fmt.Errorf("payment: event: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

func (p *Payments) finishEvent(ctx context.Context, key, outcome string, now time.Time) error {
	err := p.store.Conn(ctx).Exec(`UPDATE payment_events SET processed_at = ?, outcome = ? WHERE event_key = ?`,
		now, outcome, key).Error
	if err != nil {
		return fmt.Errorf("payment: event: %w", err)
	}
	return nil
}

// pendingBefore lists Midtrans payments still pending that were made before t.
func (p *Payments) pendingBefore(ctx context.Context, t time.Time) ([]uuid.UUID, error) {
	var ids []string
	err := p.store.Conn(ctx).Raw(`SELECT id::text FROM payments
		WHERE status = 'PENDING' AND provider = 'MIDTRANS' AND created_at <= ? ORDER BY created_at LIMIT 500`, t).Scan(&ids).Error
	if err != nil {
		return nil, fmt.Errorf("payment: pending: %w", err)
	}
	out := make([]uuid.UUID, len(ids))
	for i, s := range ids {
		out[i] = uuid.MustParse(s)
	}
	return out, nil
}

// Item is one line of a player's payment history.
type Item struct {
	ID, BookingID    uuid.UUID
	Provider, Status string
	Method           *string
	Amount           int64
	CreatedAt        time.Time
	PaidAt           *time.Time
}

func (p *Payments) ofUser(ctx context.Context, userID uuid.UUID, limit, offset int) ([]Item, int, error) {
	const from = ` FROM payments p JOIN bookings b ON b.id = p.booking_id WHERE b.user_id = ?`
	var total int
	if err := p.store.Conn(ctx).Raw("SELECT count(*)"+from, userID).Scan(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("payment: count: %w", err)
	}
	var rows []Item
	err := p.store.Conn(ctx).Raw(`SELECT p.id, p.booking_id, p.provider, p.status, p.method, p.amount, p.created_at, p.paid_at`+
		from+` ORDER BY p.created_at DESC, p.id DESC LIMIT ? OFFSET ?`, userID, limit, offset).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("payment: list: %w", err)
	}
	return rows, total, nil
}

// pendingOf returns the pending Midtrans payment of a booking.
func (p *Payments) pendingOf(ctx context.Context, bookingID uuid.UUID) (record, bool, error) {
	return p.one(ctx, `booking_id = ? AND provider = 'MIDTRANS' AND status = 'PENDING' FOR UPDATE`, bookingID)
}

// CancelPending implements booking.Payments: it asks, through the outbox, for
// the Midtrans transaction of a cancelled booking to be cancelled.
func (p *Payments) CancelPending(ctx context.Context, bookingID uuid.UUID) error {
	r, ok, err := p.pendingOf(ctx, bookingID)
	if err != nil || !ok {
		return err
	}
	return p.outbox.Add(ctx, EventBookingCancelled, "booking", bookingID, taskPayload{r.ID})
}

// received is the money the ledger holds for a payment.
func (p *Payments) received(ctx context.Context, paymentID uuid.UUID) (int64, error) {
	var n int64
	err := p.store.Conn(ctx).Raw(`SELECT COALESCE(sum(cash_delta), 0) FROM ledger_entries WHERE payment_id = ?`, paymentID).Scan(&n).Error
	if err != nil {
		return 0, fmt.Errorf("payment: received: %w", err)
	}
	return n, nil
}

// Settled implements booking.Payments.
func (p *Payments) Settled(ctx context.Context, bookingID uuid.UUID) (uuid.UUID, int64, bool, error) {
	var r struct {
		ID     uuid.UUID
		Amount int64
	}
	res := p.store.Conn(ctx).Raw(`SELECT id, amount FROM payments
		WHERE booking_id = ? AND status = 'PAID' AND NOT is_late ORDER BY paid_at LIMIT 1`, bookingID).Scan(&r)
	if res.Error != nil {
		return uuid.Nil, 0, false, fmt.Errorf("payment: settled: %w", res.Error)
	}
	return r.ID, r.Amount, res.RowsAffected == 1, nil
}

// AdminPayment is a payment as the venue sees it. It leaves out what opens the
// payment page.
type AdminPayment struct {
	ID, BookingID    uuid.UUID
	Provider, Status string
	OrderID, Method  *string
	Amount           int64
	IsLate           bool
	ReviewStatus     string
	ReviewReason     *string
	ReviewNote       *string
	ReviewedBy       *uuid.UUID
	ReviewedAt       *time.Time
	CreatedAt        time.Time
	PaidAt           *time.Time
	// Customer is who made the booking; the service fills it.
	Customer contact.Contact `gorm:"-"`
}

// HistoryEntry is one status change of a payment.
type HistoryEntry struct {
	FromStatus     *string
	ToStatus       string
	Source         string
	MidtransStatus *string
	Note           *string
	CreatedAt      time.Time
}

const adminColumns = `id, booking_id, provider, order_id, status, method, amount, is_late,
	review_status, review_reason, review_note, reviewed_by, reviewed_at, created_at, paid_at`

// adminQuery selects the payments of a venue; zero values do not filter.
type adminQuery struct {
	venueID                        uuid.UUID
	status, provider, reviewStatus string
	from, to                       *time.Time // created_at in [from, to)
}

func (p *Payments) adminList(ctx context.Context, f adminQuery, limit, offset int) ([]AdminPayment, int, error) {
	where, args := "venue_id = ?", []any{f.venueID}
	and := func(cond string, v any) { where, args = where+" AND "+cond, append(args, v) }
	if f.status != "" {
		and("status = ?", f.status)
	}
	if f.provider != "" {
		and("provider = ?", f.provider)
	}
	if f.reviewStatus != "" {
		and("review_status = ?", f.reviewStatus)
	}
	if f.from != nil {
		and("created_at >= ?", *f.from)
	}
	if f.to != nil {
		and("created_at < ?", *f.to)
	}
	var total int
	if err := p.store.Conn(ctx).Raw("SELECT count(*) FROM payments WHERE "+where, args...).Scan(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("payment: admin count: %w", err)
	}
	var rows []AdminPayment
	err := p.store.Conn(ctx).Raw("SELECT "+adminColumns+" FROM payments WHERE "+where+
		" ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?", append(args, limit, offset)...).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("payment: admin list: %w", err)
	}
	return rows, total, nil
}

// adminByID returns a payment of the venue.
func (p *Payments) adminByID(ctx context.Context, venueID, id uuid.UUID) (AdminPayment, bool, error) {
	var rows []AdminPayment
	err := p.store.Conn(ctx).Raw("SELECT "+adminColumns+" FROM payments WHERE venue_id = ? AND id = ?", venueID, id).
		Scan(&rows).Error
	if err != nil {
		return AdminPayment{}, false, fmt.Errorf("payment: admin find: %w", err)
	}
	if len(rows) == 0 {
		return AdminPayment{}, false, nil
	}
	return rows[0], true, nil
}

// historyOf lists the status changes of a payment, oldest first.
func (p *Payments) historyOf(ctx context.Context, paymentID uuid.UUID) ([]HistoryEntry, error) {
	var rows []HistoryEntry
	err := p.store.Conn(ctx).Raw(`SELECT from_status, to_status, source, midtrans_status, note, created_at
		FROM payment_history WHERE payment_id = ? ORDER BY created_at, id`, paymentID).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("payment: admin history: %w", err)
	}
	return rows, nil
}

// resolveReview closes a payment that waits for review. done is false when it
// does not.
func (p *Payments) resolveReview(ctx context.Context, id uuid.UUID, status, note string, by uuid.UUID, now time.Time) (bool, error) {
	res := p.store.Conn(ctx).Exec(`UPDATE payments SET review_status = ?, review_note = ?, reviewed_by = ?, reviewed_at = ?
		WHERE id = ? AND review_status = 'NEEDS_REVIEW'`, status, note, by, now, id)
	if res.Error != nil {
		return false, fmt.Errorf("payment: review: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

// countPayments counts over all venues; where is a fixed condition.
func countPayments(ctx context.Context, store *db.Store, where string) (int64, error) {
	var n int64
	if err := store.Conn(ctx).Raw("SELECT count(*) FROM payments WHERE " + where).Scan(&n).Error; err != nil {
		return 0, fmt.Errorf("payment: count: %w", err)
	}
	return n, nil
}
