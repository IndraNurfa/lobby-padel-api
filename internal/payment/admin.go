package payment

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// AdminFilter narrows the venue's payments. From and To are venue dates of
// creation, both included.
type AdminFilter struct {
	Status, Provider, ReviewStatus, From, To string
}

func (f AdminFilter) query() (adminQuery, []problem.FieldError) {
	q := adminQuery{status: f.Status, provider: f.Provider, reviewStatus: f.ReviewStatus}
	var bad []problem.FieldError
	invalid := func(field, message string) {
		bad = append(bad, problem.FieldError{Field: field, Code: "INVALID", Message: message})
	}
	oneOf := func(field, v string, allowed ...string) {
		if v != "" && !slices.Contains(allowed, v) {
			invalid(field, "Use "+strings.Join(allowed, ", ")+".")
		}
	}
	oneOf("status", f.Status, string(Pending), string(Paid), string(Failed), string(Expired), string(Cancelled))
	oneOf("provider", f.Provider, "MIDTRANS", "OFFLINE")
	oneOf("review_status", f.ReviewStatus, "NONE", "NEEDS_REVIEW", "RESOLVED_REFUND", "RESOLVED_NO_REFUND")
	// The midnight that starts the venue day, days later.
	date := func(field, v string, days int) *time.Time {
		if v == "" {
			return nil
		}
		d, err := time.ParseInLocation(time.DateOnly, v, clock.Jakarta)
		if err != nil {
			invalid(field, "Use YYYY-MM-DD.")
			return nil
		}
		d = d.AddDate(0, 0, days)
		return &d
	}
	q.from, q.to = date("from", f.From, 0), date("to", f.To, 1)
	return q, bad
}

// AdminList returns the payments of the caller's venue, newest first.
func (s *Service) AdminList(ctx context.Context, f AdminFilter, page httpx.Page) ([]AdminPayment, int, error) {
	q, bad := f.query()
	if bad != nil {
		return nil, 0, problem.Validation(bad...)
	}
	q.venueID = auth.FromContext(ctx).VenueID
	list, total, err := s.d.Repo.adminList(ctx, q, page.Size, page.Offset())
	if err == nil {
		err = s.addCustomers(ctx, list)
	}
	return list, total, err
}

func (s *Service) addCustomers(ctx context.Context, list []AdminPayment) error {
	ids := make([]uuid.UUID, len(list))
	for i, p := range list {
		ids[i] = p.BookingID
	}
	who, err := s.d.Bookings.Customers(ctx, ids)
	if err != nil {
		return err
	}
	for i := range list {
		list[i].Customer = who[list[i].BookingID]
	}
	return nil
}

// AdminDetail returns a payment of the caller's venue and its history.
func (s *Service) AdminDetail(ctx context.Context, id uuid.UUID) (AdminPayment, []HistoryEntry, error) {
	p, found, err := s.d.Repo.adminByID(ctx, auth.FromContext(ctx).VenueID, id)
	if err != nil {
		return AdminPayment{}, nil, err
	}
	if !found {
		return AdminPayment{}, nil, problem.New(problem.NotFound, "The payment does not exist.")
	}
	one := []AdminPayment{p}
	if err := s.addCustomers(ctx, one); err != nil {
		return AdminPayment{}, nil, err
	}
	history, err := s.d.Repo.historyOf(ctx, p.ID)
	return one[0], history, err
}
