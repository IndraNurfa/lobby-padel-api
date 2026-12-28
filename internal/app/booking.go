package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/booking"
	"github.com/IndraNurfa/lobby-padel-api/internal/identity"
	"github.com/IndraNurfa/lobby-padel-api/internal/notification"
	"github.com/IndraNurfa/lobby-padel-api/internal/payment"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/crypto"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/outbox"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/ratelimit"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
	"github.com/IndraNurfa/lobby-padel-api/internal/venue"
)

// bookingDeps is what differs between the roles that use the booking module.
type bookingDeps struct {
	store  *db.Store
	clock  clock.Clock
	emails booking.Emails
	// The api role only.
	users   booking.Users
	phones  *crypto.Cipher
	limiter *ratelimit.Limiter
}

var ruleNotification = ratelimit.Rule{Scope: "midtrans_webhook", Limit: 600, Window: time.Minute, OnDown: ratelimit.FailOpen}

// newPayment wires the Midtrans side of the payment module.
func newPayment(cfg *config.Config, store *db.Store, clk clock.Clock, emails booking.Emails,
	bookings *booking.Service, limiter *ratelimit.Limiter) *payment.Service {
	ledger := refund.NewLedger(store)
	return payment.NewService(payment.Deps{
		Store: store, Repo: payment.New(store, ledger, outbox.NewWriter(store, clk)), Bookings: bookings,
		Ledger: ledger, Refunds: newRefunds(store, clk, emails), Audit: audit.NewRepository(store), Events: audit.NewSystemEvents(store, clk), Emails: emails, Clock: clk, Limiter: limiter,
		Provider: payment.ProviderConfig{ServerKey: cfg.MidtransKey.Reveal(), SignatureKey: cfg.MidtransSignature.Reveal(), SnapURL: cfg.MidtransBase, APIURL: cfg.MidtransAPI},
		WebURL:   cfg.WebBaseURL,
	})
}

// newBooking wires the venue and booking modules.
func newBooking(d bookingDeps) (*booking.Claims, *venue.Service, *booking.Service) {
	claims := booking.NewClaims(d.store, d.clock, d.emails)
	venues := venue.NewService(d.store, claims, d.clock)
	return claims, venues, booking.NewService(booking.Deps{
		Store: d.store, Claims: claims, Venue: venues, Clock: d.clock, Audit: audit.NewRepository(d.store),
		Users: d.users, Payments: payment.New(d.store, refund.NewLedger(d.store), outbox.NewWriter(d.store, d.clock)), Refunds: refund.NewService(refund.Deps{Store: d.store, Clock: d.clock}),
		Phones: d.phones, Limiter: d.limiter,
	})
}

// bookingEmails provides the data of the booking emails. Facts are read when
// the email is sent; the booking id comes from the dedupe key.
func bookingEmails(mail *notification.Service, bookings *booking.Service, payments *payment.Service,
	accounts *identity.Service, refunds *refund.Service, webURL string) {
	// The completed refund email is keyed by refund.
	mail.RegisterLoader("refund_completed", func(ctx context.Context, d notification.Delivery) (string, notification.Data, error) {
		// refund_completed:{refund}, with a counter after a reversal.
		_, raw, _ := strings.Cut(d.DedupeKey, ":")
		raw, _, _ = strings.Cut(raw, ":")
		id, err := uuid.Parse(raw)
		if err != nil {
			return "", nil, notification.ErrPermanent
		}
		r, err := refunds.Notice(ctx, id)
		if err != nil {
			return "", nil, errors.Join(errors.New("refund email: could not load the refund"), err)
		}
		// Reversed before this was sent: the money did not go out.
		if r.Status != refund.Refunded {
			return "", nil, notification.ErrPermanent
		}
		n, err := bookings.Notice(ctx, r.BookingID)
		if err != nil {
			return "", nil, errors.Join(errors.New("refund email: could not load the booking"), err)
		}
		email, name, err := accounts.Recipient(ctx, n.UserID)
		if err != nil {
			return "", nil, err
		}
		// The reference lets the player find the transfer in their statement.
		return email, notification.RefundCompleted{Name: name, Amount: r.Amount, Reference: r.Reference}, nil
	})
	// The late payment email is keyed by payment, not by booking.
	mail.RegisterLoader("payment_late", func(ctx context.Context, d notification.Delivery) (string, notification.Data, error) {
		_, raw, _ := strings.Cut(d.DedupeKey, ":")
		id, err := uuid.Parse(raw)
		if err != nil {
			return "", nil, notification.ErrPermanent
		}
		p, err := payments.Notice(ctx, id)
		if err != nil {
			return "", nil, errors.Join(errors.New("payment email: could not load the payment"), err)
		}
		n, err := bookings.Notice(ctx, p.BookingID)
		if err != nil {
			return "", nil, errors.Join(errors.New("payment email: could not load the booking"), err)
		}
		email, name, err := accounts.Recipient(ctx, n.UserID)
		if err != nil {
			return "", nil, err
		}
		return email, notification.PaymentLate{Amount: p.Amount,
			Booking: notification.Booking{Name: name, Court: n.Court, Start: n.Start, End: n.End}}, nil
	})

	load := func(template string, data func(booking.Notice, notification.Booking, string) notification.Data) {
		mail.RegisterLoader(template, func(ctx context.Context, d notification.Delivery) (string, notification.Data, error) {
			_, raw, ok := strings.Cut(d.DedupeKey, ":")
			id, err := uuid.Parse(raw)
			if !ok || err != nil {
				return "", nil, notification.ErrPermanent
			}
			n, err := bookings.Notice(ctx, id)
			if err != nil {
				return "", nil, errors.Join(errors.New("booking email: could not load the booking"), err)
			}
			email, name, err := accounts.Recipient(ctx, n.UserID)
			if err != nil {
				return "", nil, err
			}
			facts := notification.Booking{Name: name, Court: n.Court, Start: n.Start, End: n.End}
			return email, data(n, facts, id.String()), nil
		})
	}
	load("booking_confirmed", func(n booking.Notice, b notification.Booking, id string) notification.Data {
		return notification.BookingConfirmed{Booking: b, Total: n.Total, Link: webURL + "/bookings/" + id}
	})
	load("payment_expired", func(_ booking.Notice, b notification.Booking, _ string) notification.Data {
		return notification.PaymentExpired{Booking: b, RebookLink: webURL + "/availability"}
	})
	load("booking_cancelled", func(n booking.Notice, b notification.Booking, _ string) notification.Data {
		by := "the venue"
		if n.CancelledByOwner {
			by = "you"
		}
		out := notification.BookingCancelled{Booking: b, CancelledBy: by}
		if n.Refund != nil {
			out.RefundOwed, out.Amount = n.Refund.Status != refund.NotEligible, n.Refund.Amount
		}
		return out
	})
	load("booking_reminder", func(_ booking.Notice, b notification.Booking, _ string) notification.Data {
		return notification.BookingReminder{Booking: b}
	})
}

// newRefunds wires the refund module for the roles that resolve refunds or
// write its emails.
func newRefunds(store *db.Store, clk clock.Clock, emails refund.Emails) *refund.Service {
	return refund.NewService(refund.Deps{Store: store, Clock: clk, Audit: audit.NewRepository(store), Emails: emails})
}
