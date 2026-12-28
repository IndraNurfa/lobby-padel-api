package payment

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
)

// What an admin decides about a late payment (LLD 03 section 3.2).
const (
	RefundOwed = "REFUND_OWED"
	NoRefund   = "NO_REFUND"
)

// Review settles a payment flagged for review: either the money received is
// owed back, or it is not. Both need a note and happen once.
func (s *Service) Review(ctx context.Context, id uuid.UUID, action, note string) (AdminPayment, error) {
	who := auth.FromContext(ctx)
	note = strings.TrimSpace(note)
	status := map[string]string{RefundOwed: "RESOLVED_REFUND", NoRefund: "RESOLVED_NO_REFUND"}[action]
	var bad []problem.FieldError
	if status == "" {
		bad = append(bad, problem.FieldError{Field: "action", Code: "INVALID", Message: "Use REFUND_OWED or NO_REFUND."})
	}
	if note == "" || utf8.RuneCountInString(note) > 500 {
		bad = append(bad, problem.FieldError{Field: "note", Code: "INVALID", Message: "Give a note of 1 to 500 characters."})
	}
	if len(bad) > 0 {
		return AdminPayment{}, problem.Validation(bad...)
	}
	var out AdminPayment
	err := s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		p, found, err := s.d.Repo.one(ctx, "venue_id = ? AND id = ?", who.VenueID, id)
		if err != nil {
			return err
		}
		if !found {
			return problem.New(problem.NotFound, "The payment does not exist.")
		}
		// The booking before the payment, in the order a notification takes
		// them, so that the two cannot deadlock.
		if _, err := s.d.Bookings.Lock(ctx, p.BookingID); err != nil {
			return err
		}
		updated, err := s.d.Repo.resolveReview(ctx, p.ID, status, note, who.UserID, s.d.Clock.Now())
		if err != nil {
			return err
		}
		if !updated {
			return problem.New(problem.PaymentAlreadyReview, "The payment is not waiting for review.")
		}
		if action == RefundOwed {
			amount, err := s.d.Repo.received(ctx, p.ID)
			if err != nil {
				return err
			}
			if amount <= 0 {
				return fmt.Errorf("payment: review %s: no money recorded", p.ID)
			}
			err = s.d.Refunds.Owe(ctx, refund.Refund{VenueID: p.VenueID, BookingID: p.BookingID, PaymentID: p.ID,
				Amount: amount, Status: refund.Pending, Reason: refund.LatePayment})
			if err != nil {
				return err
			}
		}
		err = s.d.Audit.Record(ctx, audit.Entry{VenueID: p.VenueID, ActorID: who.UserID, Action: "PAYMENT_REVIEWED",
			TargetType: "payment", TargetID: p.ID, Details: map[string]any{"action": action, "note": note}})
		if err != nil {
			return err
		}
		out, _, err = s.d.Repo.adminByID(ctx, who.VenueID, p.ID)
		return err
	})
	if err != nil {
		return out, err
	}
	one := []AdminPayment{out}
	err = s.addCustomers(ctx, one)
	return one[0], err
}
