package refund

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Refund statuses (LLD 03 section 1.3).
const (
	Pending     = "REFUND_PENDING"
	Refunded    = "REFUNDED"
	NotEligible = "NOT_ELIGIBLE"
)

// Why a refund exists.
const (
	PlayerCancel = "PLAYER_CANCEL"
	AdminCancel  = "ADMIN_CANCEL"
	LatePayment  = "LATE_PAYMENT"
)

const templateCompleted = "refund_completed"

// Refund is money of one payment that is, or is not, to be paid back. The
// system never moves it: an admin does, then records it here (FR-R5).
type Refund struct {
	ID, VenueID, BookingID, PaymentID uuid.UUID
	Amount                            int64
	Status, Reason                    string
	Reference, Note                   *string
	ResolvedBy                        *uuid.UUID
	ResolvedAt                        *time.Time
	CreatedAt                         time.Time
}

// Summary is what a booking shows about its refund.
type Summary struct {
	Status string
	Amount int64
}

// Emails queues an email inside the current transaction.
type Emails interface {
	Request(ctx context.Context, userID uuid.UUID, template, dedupeKey string) error
}

// Deps wires a Service. Audit and Emails are only needed to resolve a refund.
type Deps struct {
	Store  *db.Store
	Clock  clock.Clock
	Audit  *audit.Repository
	Emails Emails
}

// Service holds the refund use cases.
type Service struct {
	d      Deps
	ledger *Ledger
}

// NewService returns a Service.
func NewService(d Deps) *Service { return &Service{d: d, ledger: NewLedger(d.Store)} }

// Owe records the refund of a payment, inside the caller's transaction. A
// refund that is owed adds to the liability in the ledger; one that is not
// eligible is only recorded. A payment has at most one refund.
func (s *Service) Owe(ctx context.Context, r Refund) error {
	r.ID, r.CreatedAt = uuid.Must(uuid.NewV7()), s.d.Clock.Now()
	if err := s.insert(ctx, r); err != nil {
		return err
	}
	if r.Status != Pending {
		return nil
	}
	return s.ledger.Record(ctx, Entry{VenueID: r.VenueID, BookingID: r.BookingID, PaymentID: r.PaymentID,
		RefundID: r.ID, Type: Owed, LiabilityDelta: r.Amount, OccurredAt: r.CreatedAt,
		RecordedBy: auth.FromContext(ctx).UserID})
}

// Resolve marks a pending refund as paid back by the calling admin.
func (s *Service) Resolve(ctx context.Context, id uuid.UUID, reference, note string) (Refund, error) {
	who := auth.FromContext(ctx)
	reference, note = strings.TrimSpace(reference), strings.TrimSpace(note)
	var bad []problem.FieldError
	if reference == "" || utf8.RuneCountInString(reference) > 100 {
		bad = append(bad, problem.FieldError{Field: "reference", Code: "INVALID", Message: "Give a reference of 1 to 100 characters."})
	}
	if utf8.RuneCountInString(note) > 500 {
		bad = append(bad, problem.FieldError{Field: "note", Code: "INVALID", Message: "Keep the note under 500 characters."})
	}
	if len(bad) > 0 {
		return Refund{}, problem.Validation(bad...)
	}
	var out Refund
	err := s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		r, found, err := s.lock(ctx, id, who.VenueID)
		if err != nil {
			return err
		}
		if !found {
			return problem.New(problem.NotFound, "The refund does not exist.")
		}
		if r.Status != Pending {
			return problem.New(problem.RefundAlreadyResolved, "The refund is not pending.")
		}
		now := s.d.Clock.Now()
		r.Status, r.Reference, r.ResolvedBy, r.ResolvedAt = Refunded, &reference, &who.UserID, &now
		if note != "" {
			r.Note = &note
		}
		if err := s.setRefunded(ctx, r); err != nil {
			return err
		}
		method, err := s.paymentMethod(ctx, r.PaymentID)
		if err != nil {
			return err
		}
		err = s.ledger.Record(ctx, Entry{VenueID: r.VenueID, BookingID: r.BookingID, PaymentID: r.PaymentID,
			RefundID: r.ID, Type: Paid, Method: method, CashDelta: -r.Amount, LiabilityDelta: -r.Amount,
			RecordedBy: who.UserID, OccurredAt: now})
		if err != nil {
			return err
		}
		err = s.d.Audit.Record(ctx, audit.Entry{VenueID: r.VenueID, ActorID: who.UserID, Action: "REFUND_MARKED_PAID",
			TargetType: "refund", TargetID: r.ID, Details: map[string]any{"reference": reference, "amount": r.Amount}})
		if err != nil {
			return err
		}
		owner, err := s.owner(ctx, r.BookingID)
		if err != nil {
			return err
		}
		if owner != uuid.Nil {
			if err := s.requestCompleted(ctx, owner, r.ID); err != nil {
				return err
			}
		}
		out = r
		return nil
	})
	return out, err
}

// requestCompleted queues the completion email. A refund paid again after a
// reversal needs a new key, or the player would not hear of the new transfer.
func (s *Service) requestCompleted(ctx context.Context, owner, refundID uuid.UUID) error {
	n, err := s.reversals(ctx, refundID)
	if err != nil {
		return err
	}
	key := templateCompleted + ":" + refundID.String()
	if n > 0 {
		key += ":" + strconv.Itoa(n)
	}
	return s.d.Emails.Request(ctx, owner, templateCompleted, key)
}

// Reverse undoes a refund wrongly marked as paid (D-054): it waits to be paid
// again, and a REVERSAL entry corrects the ledger. Nothing is edited or
// removed there.
func (s *Service) Reverse(ctx context.Context, id uuid.UUID, reason string) (Refund, error) {
	who := auth.FromContext(ctx)
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > 500 {
		return Refund{}, problem.Validation(problem.FieldError{Field: "reason", Code: "INVALID", Message: "Give a reason of 1 to 500 characters."})
	}
	var out Refund
	err := s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		r, found, err := s.lock(ctx, id, who.VenueID)
		if err != nil {
			return err
		}
		if !found {
			return problem.New(problem.NotFound, "The refund does not exist.")
		}
		if r.Status != Refunded {
			return problem.New(problem.RefundNotResolved, "Only a refund marked as paid can be reversed.")
		}
		paid, err := s.unreversedPaid(ctx, r.ID)
		if err != nil {
			return err
		}
		err = s.ledger.Record(ctx, Entry{VenueID: r.VenueID, BookingID: r.BookingID, PaymentID: r.PaymentID,
			RefundID: r.ID, Reverses: paid.ID, Type: Reversal, Method: paid.Method, Note: reason,
			CashDelta: -paid.CashDelta, LiabilityDelta: -paid.RefundLiabilityDelta,
			RecordedBy: who.UserID, OccurredAt: s.d.Clock.Now()})
		if err != nil {
			return err
		}
		if err := s.setPending(ctx, r.ID); err != nil {
			return err
		}
		var reference string
		if r.Reference != nil {
			reference = *r.Reference
		}
		err = s.d.Audit.Record(ctx, audit.Entry{VenueID: r.VenueID, ActorID: who.UserID, Action: "REFUND_REVERSED",
			TargetType: "refund", TargetID: r.ID, Details: map[string]any{"reason": reason, "reference": reference, "amount": r.Amount}})
		if err != nil {
			return err
		}
		r.Status, r.Reference, r.Note, r.ResolvedBy, r.ResolvedAt = Pending, nil, nil, nil, nil
		out = r
		return nil
	})
	return out, err
}

// List returns the venue's refunds of one status, oldest first.
func (s *Service) List(ctx context.Context, status string, page httpx.Page) ([]Refund, int, error) {
	switch status {
	case "":
		status = Pending
	case Pending, Refunded, NotEligible:
	default:
		return nil, 0, problem.Validation(problem.FieldError{Field: "status", Code: "INVALID", Message: "Unknown status."})
	}
	return s.list(ctx, auth.FromContext(ctx).VenueID, status, page)
}
