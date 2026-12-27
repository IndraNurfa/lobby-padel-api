// Package refund owns refunds and the financial ledger. M6 needs only the
// ledger entry of an offline payment; the refund rules arrive in M8.
package refund

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// Entry types of the ledger used so far.
const (
	OfflinePaymentRecorded = "OFFLINE_PAYMENT_RECORDED"
	PaymentReceived        = "PAYMENT_RECEIVED"
)

// Entry is one money movement. The ledger is append-only.
type Entry struct {
	VenueID, BookingID, PaymentID, RecordedBy uuid.UUID
	Type, Method                              string
	CashDelta                                 int64
	OccurredAt                                time.Time
}

// Ledger writes ledger entries.
type Ledger struct{ store *db.Store }

// NewLedger returns a Ledger.
func NewLedger(store *db.Store) *Ledger { return &Ledger{store} }

// Record adds an entry. Call it inside the transaction that moves the money.
func (l *Ledger) Record(ctx context.Context, e Entry) error {
	recorder := uuid.NullUUID{UUID: e.RecordedBy, Valid: e.RecordedBy != uuid.Nil}
	err := l.store.Conn(ctx).Exec(`INSERT INTO ledger_entries
		(id, venue_id, entry_type, cash_delta, method, booking_id, payment_id, recorded_by, occurred_at)
		VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?)`,
		uuid.Must(uuid.NewV7()), e.VenueID, e.Type, e.CashDelta, e.Method, e.BookingID, e.PaymentID, recorder, e.OccurredAt).Error
	if err != nil {
		return fmt.Errorf("refund: ledger %s: %w", e.Type, err)
	}
	return nil
}
