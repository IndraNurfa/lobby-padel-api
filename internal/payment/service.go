package payment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/booking"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/ratelimit"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
)

// Deps wires a Service. Limiter may be nil (no rate limit).
type Deps struct {
	Store    *db.Store
	Repo     *Payments
	Bookings *booking.Service
	Ledger   *refund.Ledger
	Refunds  *refund.Service // only the API reviews payments
	Audit    *audit.Repository
	Events   *audit.SystemEvents
	Emails   booking.Emails
	Clock    clock.Clock
	Limiter  *ratelimit.Limiter
	Provider ProviderConfig
	WebURL   string // where the payment page sends the player back
}

// Service holds the payment use cases.
type Service struct {
	d  Deps
	mt midtrans
}

// NewService returns a Service.
func NewService(d Deps) *Service { return &Service{d, newMidtrans(d.Provider)} }

const (
	// startingGrace is how long a payment without a page counts as being made
	// by another request; it is well over the provider timeout.
	startingGrace = 30 * time.Second
	// reconcileAfter is how long a notification is given before asking.
	reconcileAfter = 2 * time.Minute
	// abandonAfter is how long past its deadline a payment nobody used is kept.
	abandonAfter = time.Hour

	templateLate = "payment_late"
)

var ruleStart = ratelimit.Rule{Scope: "payment_start", Limit: 10, Window: time.Minute, OnDown: ratelimit.FailOpen}

// Checkout is what the client needs to show the payment page.
type Checkout struct {
	SnapToken, RedirectURL string
	ExpiresAt              time.Time
}

// Start begins or resumes the payment of the caller's held booking. Midtrans
// is never called inside a transaction: the attempt is stored first, and a
// failed call marks it FAILED so that the next one gets a new order id.
func (s *Service) Start(ctx context.Context, bookingID uuid.UUID) (Checkout, error) {
	if s.d.Limiter != nil {
		res, err := s.d.Limiter.Check(ctx, ruleStart, auth.FromContext(ctx).UserID.String())
		if err != nil {
			return Checkout{}, err
		}
		if !res.Allowed {
			return Checkout{}, problem.RateLimit(res.RetryAfter)
		}
	}
	var (
		r        record
		ready    bool
		deadline Expiry
	)
	err := s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		b, err := s.d.Bookings.ForPayment(ctx, bookingID)
		if err != nil {
			return err
		}
		now := s.d.Clock.Now()
		notPayable := problem.New(problem.BookingNotPayable, "This booking is not waiting for payment.")
		if b.Status != booking.PendingPayment || b.HoldExpiresAt == nil || !now.Before(*b.HoldExpiresAt) {
			return notPayable
		}
		var payable bool
		if deadline, payable = expiry(b.CreatedAt, *b.HoldExpiresAt, now); !payable {
			return notPayable
		}
		open, found, err := s.d.Repo.pendingOf(ctx, b.ID)
		if err != nil {
			return err
		}
		if found {
			switch {
			case open.SnapToken != nil:
				r, ready = open, true
				return nil
			case now.Sub(open.UpdatedAt) < startingGrace:
				return problem.New(problem.RequestInProgress, "The payment is being started. Try again shortly.")
			}
			// The request that made it never finished.
			if err := s.d.Repo.setStatus(ctx, open, Failed, SourceSystem, Notification{}, "no payment page", now); err != nil {
				return err
			}
		}
		n, err := s.d.Repo.attempts(ctx, b.ID)
		if err != nil {
			return err
		}
		r = record{ID: uuid.Must(uuid.NewV7()), VenueID: b.VenueID, BookingID: b.ID, OrderID: orderID(b.ID, n+1),
			Status: Pending, Amount: b.TotalAmount, ExpiresAt: b.HoldExpiresAt}
		return s.d.Repo.insert(ctx, r, now)
	})
	if err != nil {
		return Checkout{}, err
	}
	if ready {
		return checkout(r), nil
	}
	token, redirect, err := s.mt.create(ctx, r.OrderID, r.Amount, deadline, s.d.WebURL+"/bookings/"+r.BookingID.String())
	if err != nil {
		// The player may have gone away; the attempt must still be closed.
		failed := s.apply(context.WithoutCancel(ctx), r.ID, Notification{TransactionStatus: "failure"}, SourceSystem, err.Error())
		return Checkout{}, errors.Join(problem.New(problem.PaymentProviderError, "The payment provider did not answer. Try again."), failed)
	}
	if err := s.d.Repo.setSnap(ctx, r.ID, token, redirect, s.d.Clock.Now()); err != nil {
		return Checkout{}, err
	}
	r.SnapToken, r.SnapRedirectURL = &token, &redirect
	return checkout(r), nil
}

func checkout(r record) Checkout {
	return Checkout{SnapToken: *r.SnapToken, RedirectURL: *r.SnapRedirectURL, ExpiresAt: r.ExpiresAt.In(clock.Jakarta)}
}

// Notify handles a Midtrans notification. The signature is the only thing
// trusted about it; everything else is checked against our records.
func (s *Service) Notify(ctx context.Context, raw []byte) error {
	var n Notification
	if err := json.Unmarshal(raw, &n); err != nil {
		return problem.New(problem.BadRequest, "The notification is not valid JSON.")
	}
	if !n.signedBy(s.d.Provider.SignatureKey) {
		if err := s.d.Events.Record(ctx, audit.Warn, audit.WebhookSignatureInvalid, nil); err != nil {
			return err
		}
		return problem.New(problem.Unauthenticated, "The signature is not valid.")
	}
	var timing struct {
		TransactionTime string `json:"transaction_time"`
	}
	_ = json.Unmarshal(raw, &timing) // already parsed once
	key := strings.Join([]string{n.OrderID, n.TransactionStatus, n.StatusCode, timing.TransactionTime}, "|")

	unknown := false
	err := s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		now := s.d.Clock.Now()
		added, err := s.d.Repo.addEvent(ctx, n.OrderID, key, raw, now)
		if err != nil || !added {
			return err
		}
		p, found, err := s.d.Repo.one(ctx, "order_id = ?", n.OrderID)
		if err != nil {
			return err
		}
		outcome := "ok"
		if !found {
			unknown, outcome = true, "unknown_order"
			err = s.d.Events.Record(ctx, audit.Warn, audit.WebhookUnknownOrder, map[string]any{"order_id": n.OrderID})
		} else if err = s.apply(ctx, p.ID, n, SourceWebhook, ""); err == nil {
			err = s.d.Events.Record(ctx, audit.Info, audit.WebhookReceived,
				map[string]any{"order_id": n.OrderID, "status": n.TransactionStatus})
		}
		if err != nil {
			return err
		}
		return s.d.Repo.finishEvent(ctx, key, outcome, now)
	})
	if err == nil && unknown {
		return problem.New(problem.NotFound, "The order does not exist.")
	}
	return err
}

// apply is the one path by which a provider status changes a payment, from a
// notification, reconciliation or a failed start. It locks the booking before
// the payment, the order every other writer uses.
func (s *Service) apply(ctx context.Context, paymentID uuid.UUID, n Notification, source, note string) error {
	return s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		p, found, err := s.d.Repo.one(ctx, "id = ?", paymentID)
		if err != nil || !found {
			return errors.Join(err, errMissing(found))
		}
		b, err := s.d.Bookings.Lock(ctx, p.BookingID)
		if err != nil {
			return err
		}
		if p, _, err = s.d.Repo.one(ctx, "id = ? FOR UPDATE", paymentID); err != nil {
			return err
		}
		to := providerStatus(n.TransactionStatus, n.StatusCode, n.FraudStatus)
		if !moves(p.Status, to) {
			switch n.TransactionStatus {
			case "refund", "partial_refund", "chargeback":
				return s.d.Events.Record(ctx, audit.Info, audit.MidtransRefundNotification,
					map[string]any{"payment_id": p.ID, "status": n.TransactionStatus})
			}
			return nil
		}
		now := s.d.Clock.Now()
		if err := s.d.Repo.setStatus(ctx, p, to, source, n, note, now); err != nil {
			return err
		}
		if source == SourceReconciliation {
			err := s.d.Events.Record(ctx, audit.Warn, audit.ReconciliationFixed, map[string]any{"payment_id": p.ID, "status": to})
			if err != nil {
				return err
			}
		}
		if to != Paid {
			return nil
		}
		return s.paid(ctx, p, b, n, source, now)
	})
}

func errMissing(found bool) error {
	if found {
		return nil
	}
	return fmt.Errorf("payment: no such payment: %w", asynq.SkipRetry)
}

// paid books the money and then confirms the booking or, when that is no
// longer right, flags the payment for the venue (LLD 03 section 2).
func (s *Service) paid(ctx context.Context, p record, b booking.Booking, n Notification, source string, now time.Time) error {
	received, ok := rupiah(n.GrossAmount)
	if !ok {
		return fmt.Errorf("payment: unreadable amount %q", n.GrossAmount)
	}
	err := s.d.Ledger.Record(ctx, refund.Entry{VenueID: p.VenueID, BookingID: p.BookingID, PaymentID: p.ID,
		Type: refund.PaymentReceived, Method: n.PaymentType, CashDelta: received, OccurredAt: now})
	if err != nil {
		return err
	}
	var reason string
	switch {
	case received != p.Amount:
		reason = AmountMismatch
	case p.Status != Pending:
		reason = PaymentNotPending
	case b.Status == booking.Cancelled || b.Status == booking.Confirmed:
		reason = BookingNotPending
	case b.Status == booking.Expired || b.HoldExpiresAt == nil || now.After(*b.HoldExpiresAt):
		reason = HoldExpired
	default:
		actor := booking.ActorSystem
		if source == SourceWebhook {
			actor = booking.ActorWebhook
		}
		return s.d.Bookings.Confirm(ctx, b.ID, actor)
	}
	if err := s.d.Repo.markLate(ctx, p.ID, reason); err != nil {
		return err
	}
	details := map[string]any{"payment_id": p.ID, "booking_id": b.ID, "reason": reason}
	if reason == AmountMismatch {
		if err := s.d.Events.Record(ctx, audit.Error, audit.PaymentAmountMismatch, details); err != nil {
			return err
		}
	}
	if err := s.d.Events.Record(ctx, audit.Warn, audit.PaymentLate, details); err != nil {
		return err
	}
	return s.d.Emails.Request(ctx, *b.UserID, templateLate, templateLate+":"+p.ID.String())
}

// Due lists the pending payments old enough to ask Midtrans about.
func (s *Service) Due(ctx context.Context) ([]uuid.UUID, error) {
	return s.d.Repo.pendingBefore(ctx, s.d.Clock.Now().Add(-reconcileAfter))
}

// Reconcile asks Midtrans about a pending payment, for a notification that
// never arrived.
func (s *Service) Reconcile(ctx context.Context, paymentID uuid.UUID) error {
	p, found, err := s.d.Repo.one(ctx, "id = ?", paymentID)
	if err != nil || !found || p.Status != Pending {
		return err
	}
	n, known, err := s.mt.status(ctx, p.OrderID)
	switch {
	case err != nil:
		return err
	case known:
		return s.apply(ctx, p.ID, n, SourceReconciliation, "")
	case p.ExpiresAt != nil && s.d.Clock.Now().After(p.ExpiresAt.Add(abandonAfter)):
		return s.apply(ctx, p.ID, Notification{TransactionStatus: "expire"}, SourceSystem, "never used")
	}
	return nil
}

// CancelProvider cancels the Midtrans transaction of a payment still pending.
// The status itself changes when Midtrans reports it.
func (s *Service) CancelProvider(ctx context.Context, paymentID uuid.UUID) error {
	p, found, err := s.d.Repo.one(ctx, "id = ?", paymentID)
	if err != nil || !found || p.Status != Pending {
		return err
	}
	return s.mt.cancel(ctx, p.OrderID)
}

// History lists the caller's own payments.
func (s *Service) History(ctx context.Context, page httpx.Page) ([]Item, int, error) {
	return s.d.Repo.ofUser(ctx, auth.FromContext(ctx).UserID, page.Size, page.Offset())
}

// Notice is what the late payment email says.
type Notice struct {
	BookingID uuid.UUID
	Amount    int64
}

// Notice returns the facts of a payment.
func (s *Service) Notice(ctx context.Context, paymentID uuid.UUID) (Notice, error) {
	p, found, err := s.d.Repo.one(ctx, "id = ?", paymentID)
	if err != nil || !found {
		return Notice{}, errors.Join(err, errMissing(found))
	}
	// Say what was received, which differs from the price on a mismatch.
	amount, err := s.d.Repo.received(ctx, p.ID)
	return Notice{BookingID: p.BookingID, Amount: amount}, err
}
