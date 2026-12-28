// Package refund owns refunds and the financial ledger.
package refund

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

// Entry types of the ledger.
const (
	OfflinePaymentRecorded = "OFFLINE_PAYMENT_RECORDED"
	PaymentReceived        = "PAYMENT_RECEIVED"
	Owed                   = "REFUND_OWED"
	Paid                   = "REFUND_PAID"
	Reversal               = "REVERSAL"
)

// Entry is one money movement. The ledger is append-only.
type Entry struct {
	VenueID, BookingID, PaymentID, RefundID, RecordedBy uuid.UUID
	Reverses                                            uuid.UUID // the entry a Reversal corrects
	Type, Method, Note                                  string
	CashDelta, LiabilityDelta                           int64
	OccurredAt                                          time.Time
}

// Ledger writes ledger entries.
type Ledger struct{ store *db.Store }

// NewLedger returns a Ledger.
func NewLedger(store *db.Store) *Ledger { return &Ledger{store} }

// Record adds an entry. Call it inside the transaction that moves the money.
func (l *Ledger) Record(ctx context.Context, e Entry) error {
	recorder := uuid.NullUUID{UUID: e.RecordedBy, Valid: e.RecordedBy != uuid.Nil}
	err := l.store.Conn(ctx).Exec(`INSERT INTO ledger_entries
		(id, venue_id, entry_type, cash_delta, refund_liability_delta, method, booking_id, payment_id, refund_id, recorded_by, occurred_at, reverses_entry_id, note)
		VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, NULLIF(?, ''))`,
		uuid.Must(uuid.NewV7()), e.VenueID, e.Type, e.CashDelta, e.LiabilityDelta, e.Method, e.BookingID, e.PaymentID,
		uuid.NullUUID{UUID: e.RefundID, Valid: e.RefundID != uuid.Nil}, recorder, e.OccurredAt,
		uuid.NullUUID{UUID: e.Reverses, Valid: e.Reverses != uuid.Nil}, e.Note).Error
	if err != nil {
		return fmt.Errorf("refund: ledger %s: %w", e.Type, err)
	}
	return nil
}

// Summaries returns the refund to show for each booking that has one: that of
// its cancellation before that of a late payment.
func (s *Service) Summaries(ctx context.Context, bookingIDs []uuid.UUID) (map[uuid.UUID]Summary, error) {
	ids := make([]string, len(bookingIDs))
	for i, id := range bookingIDs {
		ids[i] = id.String()
	}
	var rows []struct {
		BookingID uuid.UUID
		Status    string
		Amount    int64
	}
	err := s.d.Store.Conn(ctx).Raw(`SELECT DISTINCT ON (booking_id) booking_id, status, amount FROM refunds
		WHERE booking_id IN ? ORDER BY booking_id, (reason = ?), created_at DESC`, ids, LatePayment).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("refund: summaries: %w", err)
	}
	out := make(map[uuid.UUID]Summary, len(rows))
	for _, r := range rows {
		out[r.BookingID] = Summary{Status: r.Status, Amount: r.Amount}
	}
	return out, nil
}

// Notice is what the completion email says about a refund.
type Notice struct {
	BookingID uuid.UUID
	Amount    int64
	Status    string
	Reference string // of the transfer, once paid
}

// Notice returns the facts of a refund.
func (s *Service) Notice(ctx context.Context, id uuid.UUID) (Notice, error) {
	var n Notice
	res := s.d.Store.Conn(ctx).Raw(`SELECT booking_id, amount, status, coalesce(reference, '') AS reference FROM refunds WHERE id = ?`, id).Scan(&n)
	if res.Error != nil || res.RowsAffected == 0 {
		return Notice{}, fmt.Errorf("refund: notice %s: %w", id, errors.Join(res.Error, errNotFound))
	}
	return n, nil
}

var errNotFound = errors.New("no such refund")

func (s *Service) insert(ctx context.Context, r Refund) error {
	err := s.d.Store.Conn(ctx).Exec(`INSERT INTO refunds (id, venue_id, booking_id, payment_id, amount, status, reason, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, r.ID, r.VenueID, r.BookingID, r.PaymentID, r.Amount, r.Status, r.Reason, r.CreatedAt).Error
	if err != nil {
		return fmt.Errorf("refund: insert: %w", err)
	}
	return nil
}

func (s *Service) lock(ctx context.Context, id, venueID uuid.UUID) (Refund, bool, error) {
	var r Refund
	res := s.d.Store.Conn(ctx).Raw(`SELECT * FROM refunds WHERE id = ? AND venue_id = ? FOR UPDATE`, id, venueID).Scan(&r)
	if res.Error != nil {
		return r, false, fmt.Errorf("refund: find: %w", res.Error)
	}
	return r, res.RowsAffected == 1, nil
}

func (s *Service) setRefunded(ctx context.Context, r Refund) error {
	err := s.d.Store.Conn(ctx).Exec(`UPDATE refunds SET status = ?, reference = ?, note = ?, resolved_by = ?, resolved_at = ?
		WHERE id = ?`, r.Status, r.Reference, r.Note, r.ResolvedBy, r.ResolvedAt, r.ID).Error
	if err != nil {
		return fmt.Errorf("refund: resolve: %w", err)
	}
	return nil
}

func (s *Service) paymentMethod(ctx context.Context, paymentID uuid.UUID) (string, error) {
	var m string
	err := s.d.Store.Conn(ctx).Raw(`SELECT coalesce(method, '') FROM payments WHERE id = ?`, paymentID).Scan(&m).Error
	if err != nil {
		return "", fmt.Errorf("refund: method: %w", err)
	}
	return m, nil
}

func (s *Service) owner(ctx context.Context, bookingID uuid.UUID) (uuid.UUID, error) {
	var id uuid.NullUUID
	err := s.d.Store.Conn(ctx).Raw(`SELECT user_id FROM bookings WHERE id = ?`, bookingID).Scan(&id).Error
	if err != nil {
		return uuid.Nil, fmt.Errorf("refund: owner: %w", err)
	}
	return id.UUID, nil
}

func (s *Service) list(ctx context.Context, venueID uuid.UUID, status string, page httpx.Page) ([]Refund, int, error) {
	var total int
	conn := s.d.Store.Conn(ctx)
	err := conn.Raw(`SELECT count(*) FROM refunds WHERE venue_id = ? AND status = ?`, venueID, status).Scan(&total).Error
	var out []Refund
	if err == nil {
		err = conn.Raw(`SELECT * FROM refunds WHERE venue_id = ? AND status = ? ORDER BY created_at, id LIMIT ? OFFSET ?`,
			venueID, status, page.Size, (page.Number-1)*page.Size).Scan(&out).Error
	}
	if err != nil {
		return nil, 0, fmt.Errorf("refund: list: %w", err)
	}
	return out, total, nil
}

// pendingAge counts the pending refunds and finds the oldest one.
func pendingAge(ctx context.Context, store *db.Store) (int64, *time.Time, error) {
	var out struct {
		N      int64
		Oldest *time.Time
	}
	err := store.Conn(ctx).Raw(`SELECT count(*) AS n, min(created_at) AS oldest FROM refunds WHERE status = ?`, Pending).Scan(&out).Error
	if err != nil {
		return 0, nil, fmt.Errorf("refund: pending: %w", err)
	}
	return out.N, out.Oldest, nil
}

// paidEntry is a REFUND_PAID entry of the ledger.
type paidEntry struct {
	ID                              uuid.UUID
	CashDelta, RefundLiabilityDelta int64
	Method                          string
}

// unreversedPaid is the payment of a refund that no reversal has corrected.
func (s *Service) unreversedPaid(ctx context.Context, refundID uuid.UUID) (paidEntry, error) {
	var e paidEntry
	res := s.d.Store.Conn(ctx).Raw(`SELECT id, cash_delta, refund_liability_delta, coalesce(method, '') AS method
		FROM ledger_entries p WHERE refund_id = ? AND entry_type = ?
		AND NOT EXISTS (SELECT 1 FROM ledger_entries r WHERE r.reverses_entry_id = p.id)`, refundID, Paid).Scan(&e)
	if res.Error != nil || res.RowsAffected != 1 {
		return e, fmt.Errorf("refund: paid entry of %s (%d found): %w", refundID, res.RowsAffected, errors.Join(res.Error, errNotFound))
	}
	return e, nil
}

// reversals counts how often a refund was undone.
func (s *Service) reversals(ctx context.Context, refundID uuid.UUID) (int, error) {
	var n int
	err := s.d.Store.Conn(ctx).Raw(`SELECT count(*) FROM ledger_entries WHERE refund_id = ? AND entry_type = ?`,
		refundID, Reversal).Scan(&n).Error
	if err != nil {
		return 0, fmt.Errorf("refund: reversals: %w", err)
	}
	return n, nil
}

func (s *Service) setPending(ctx context.Context, id uuid.UUID) error {
	err := s.d.Store.Conn(ctx).Exec(`UPDATE refunds SET status = ?, reference = NULL, note = NULL, resolved_by = NULL,
		resolved_at = NULL WHERE id = ?`, Pending, id).Error
	if err != nil {
		return fmt.Errorf("refund: reopen: %w", err)
	}
	return nil
}
