// Package payment owns payments and their history. M6 needs only offline
// payments for walk-ins; Midtrans arrives in M7.
package payment

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/booking"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
)

// Payments stores payments.
type Payments struct {
	store  *db.Store
	ledger *refund.Ledger
}

var _ booking.Payments = (*Payments)(nil)

// New returns a Payments.
func New(store *db.Store, ledger *refund.Ledger) *Payments { return &Payments{store, ledger} }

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
