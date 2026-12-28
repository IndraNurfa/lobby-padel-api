package booking

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/contact"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/crypto"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/ratelimit"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
	"github.com/IndraNurfa/lobby-padel-api/internal/venue"
)

// Emails requests an email inside the current transaction. A repeated dedupe
// key does nothing.
type Emails interface {
	Request(ctx context.Context, userID uuid.UUID, template, dedupeKey string) error
}

// Users locks a user row, so that one player's holds are counted one request
// at a time, and tells admins who booked. The identity module implements it.
type Users interface {
	LockUser(ctx context.Context, userID uuid.UUID) error
	// Contacts and Matching serve the admin views.
	Contacts(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contact.Contact, error)
	Matching(ctx context.Context, q string) ([]uuid.UUID, error)
}

// OfflinePayment is money taken at the desk for a walk-in.
type OfflinePayment struct {
	VenueID, BookingID, RecordedBy uuid.UUID
	Amount                         int64
	Method                         string
	At                             time.Time
}

// Payments is what booking needs from the payment module, which implements it.
// Booking never imports payment (LLD 01 section 2).
type Payments interface {
	// RecordOffline stores a paid offline payment with its history and ledger
	// entry, inside the current transaction.
	RecordOffline(ctx context.Context, p OfflinePayment) error
	// CancelPending asks for the unfinished online payment of a cancelled
	// booking to be stopped, inside the current transaction.
	CancelPending(ctx context.Context, bookingID uuid.UUID) error
	// Summaries returns the latest payment of each booking that has one.
	Summaries(ctx context.Context, bookingIDs []uuid.UUID) (map[uuid.UUID]PaymentSummary, error)
	// Settled is the payment that confirmed the booking, if money arrived.
	Settled(ctx context.Context, bookingID uuid.UUID) (id uuid.UUID, amount int64, ok bool, err error)
}

// Refunds records the refunds of cancelled paid bookings.
type Refunds interface {
	Owe(ctx context.Context, r refund.Refund) error
	Summaries(ctx context.Context, bookingIDs []uuid.UUID) (map[uuid.UUID]refund.Summary, error)
}

// Deps wires a Service. Limiter may be nil (no rate limit); the scheduler and
// worker roles leave Users, Payments, Refunds and Phones unset.
type Deps struct {
	Store    *db.Store
	Claims   *Claims
	Venue    *venue.Service
	Clock    clock.Clock
	Audit    *audit.Repository
	Users    Users
	Payments Payments
	Refunds  Refunds
	Phones   *crypto.Cipher
	Limiter  *ratelimit.Limiter
}

// Service holds the booking use cases.
type Service struct{ d Deps }

// NewService returns a Service.
func NewService(d Deps) *Service { return &Service{d} }

const (
	templateConfirmed = "booking_confirmed"
	templateCancelled = "booking_cancelled"
	templateReminder  = "booking_reminder"
	reminderWindow    = 24 * time.Hour
	expiryBatch       = 100
)

var ruleCreate = ratelimit.Rule{Scope: "booking_create", Limit: 10, Window: time.Minute, OnDown: ratelimit.FailOpen}

func notFound() error { return problem.New(problem.NotFound, "The booking does not exist.") }

func fieldError(field, code, message string) problem.FieldError {
	return problem.FieldError{Field: field, Code: code, Message: message}
}

// Request is a wish to book a court.
type Request struct {
	CourtID  uuid.UUID
	StartsAt time.Time
	Hours    int
}

func (r Request) hash() []byte {
	h := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%d", r.CourtID, r.StartsAt.UTC().Format(time.RFC3339Nano), r.Hours))
	return h[:]
}

func (r Request) end() time.Time { return r.StartsAt.Add(time.Duration(r.Hours) * time.Hour) }

func (r Request) fieldErrors(maxHours int) []problem.FieldError {
	var bad []problem.FieldError
	if r.StartsAt.IsZero() || !r.StartsAt.Equal(r.StartsAt.Truncate(time.Hour)) {
		bad = append(bad, fieldError("starts_at", "NOT_WHOLE_HOUR", "Must be on the hour."))
	}
	if r.Hours < 1 || r.Hours > maxHours {
		bad = append(bad, fieldError("hours", "OUT_OF_RANGE", fmt.Sprintf("Must be between 1 and %d.", maxHours)))
	}
	return bad
}

// checkTime applies the rules on when a court can be booked. A start before
// floor is in the past; one before earliest is too soon.
func (s *Service) checkTime(ctx context.Context, v venue.Settings, r Request, floor, earliest time.Time) error {
	now := s.d.Clock.Now()
	switch {
	case r.StartsAt.Before(floor):
		return problem.New(problem.InThePast, "The start time has passed.")
	case r.StartsAt.Before(earliest):
		return problem.New(problem.TooSoon, fmt.Sprintf("Book at least %d minutes ahead.", v.MinOnlineLeadMinutes))
	case !r.StartsAt.Before(venue.LocalDate(now).AddDays(v.MaxAdvanceDays + 1).At(0)):
		return problem.New(problem.TooFar, fmt.Sprintf("Book at most %d days ahead.", v.MaxAdvanceDays))
	}
	cal, err := s.d.Venue.Calendar(ctx, v.ID)
	if err != nil {
		return err
	}
	if !cal.WithinHours(r.StartsAt, r.end()) {
		return problem.New(problem.OutsideOpeningHours, "The venue is not open for all of this time.")
	}
	return nil
}

// Create holds a court for the calling player until the payment deadline. A
// repeat with the same key and request returns the first answer.
func (s *Service) Create(ctx context.Context, key uuid.UUID, r Request) (View, error) {
	who := auth.FromContext(ctx)
	if s.d.Limiter != nil {
		res, err := s.d.Limiter.Check(ctx, ruleCreate, who.UserID.String())
		if err != nil {
			return View{}, err
		}
		if !res.Allowed {
			return View{}, problem.RateLimit(res.RetryAfter)
		}
	}
	var out View
	err := s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		fresh, prior, err := s.d.Claims.reserveKey(ctx, who.UserID, key, r.hash())
		if err != nil {
			return err
		}
		if !fresh {
			switch {
			case !slices.Equal(prior.RequestHash, r.hash()):
				return problem.New(problem.IdempotencyKeyReused, "This key was used for a different request.")
			case prior.Status != "DONE":
				return problem.New(problem.RequestInProgress, "This request is still being processed.")
			}
			return json.Unmarshal([]byte(prior.Body), &out)
		}
		if out, err = s.hold(ctx, who.UserID, r); err != nil {
			return err
		}
		body, err := json.Marshal(out)
		if err != nil {
			return fmt.Errorf("booking: response: %w", err)
		}
		return s.d.Claims.finishKey(ctx, who.UserID, key, 201, body)
	})
	return out, err
}

func (s *Service) hold(ctx context.Context, userID uuid.UUID, r Request) (View, error) {
	v, err := s.d.Venue.Settings(ctx)
	if err != nil {
		return View{}, err
	}
	if bad := r.fieldErrors(v.MaxBookingHours); bad != nil {
		return View{}, problem.Validation(bad...)
	}
	court, err := s.d.Venue.BookableCourt(ctx, v.ID, r.CourtID)
	if err != nil {
		return View{}, err
	}
	now := s.d.Clock.Now()
	if err := s.checkTime(ctx, v, r, now, now.Add(time.Duration(v.MinOnlineLeadMinutes)*time.Minute)); err != nil {
		return View{}, err
	}
	if err := s.d.Users.LockUser(ctx, userID); err != nil {
		return View{}, err
	}
	held, err := s.d.Claims.unpaidHolds(ctx, userID)
	if err != nil {
		return View{}, err
	}
	if held >= v.MaxUnpaidHolds {
		return View{}, problem.New(problem.HoldLimitReached, "Pay or cancel an unpaid booking first.")
	}
	expires := holdExpiry(now, r.StartsAt, time.Duration(v.HoldWindowMinutes)*time.Minute,
		time.Duration(v.HoldEndBeforeStartMinutes)*time.Minute)
	b := newBooking(v.ID, court, r, now)
	b.Kind, b.Status, b.UserID, b.CreatedBy, b.HoldExpiresAt = Online, PendingPayment, &userID, userID, &expires
	if err := checkTransition(Change{To: PendingPayment, Actor: ActorPlayer, Kind: Online, Now: now}); err != nil {
		return View{}, err
	}
	if err := s.store(ctx, b, &expires, nil, ActorPlayer); err != nil {
		return View{}, err
	}
	return s.view(b, court, nil, nil), nil
}

func newBooking(venueID uuid.UUID, court venue.Court, r Request, now time.Time) Booking {
	return Booking{
		ID: uuid.Must(uuid.NewV7()), VenueID: venueID, CourtID: court.ID,
		StartsAt: r.StartsAt, EndsAt: r.end(), Hours: r.Hours,
		HourlyPrice: court.HourlyPrice, TotalAmount: court.HourlyPrice * int64(r.Hours), CreatedAt: now,
	}
}

// store writes a new booking, its claim and its first history row. Expired
// holds in the range are released first, so they never block it.
func (s *Service) store(ctx context.Context, b Booking, expires, confirmedAt *time.Time, actor Actor) error {
	if err := s.d.Claims.releaseExpired(ctx, b.CourtID, b.StartsAt, b.EndsAt); err != nil {
		return err
	}
	if err := s.d.Claims.insert(ctx, b, confirmedAt); err != nil {
		return err
	}
	if err := s.d.Claims.claim(ctx, b, expires); err != nil {
		return err
	}
	return s.d.Claims.history(ctx, b.ID, None, b.Status, actor, &b.CreatedBy, "")
}

// WalkIn is a booking taken and paid at the desk.
type WalkIn struct {
	Request
	CustomerName, CustomerPhone, PaymentMethod string
	// Confirm must be set: a walk-in cannot be cancelled (D-032).
	Confirm bool
}

var (
	paymentMethods = []string{"cash", "transfer", "card_terminal", "other"}
	phonePattern   = regexp.MustCompile(`^\+?[0-9]{8,15}$`)
)

func (w *WalkIn) fieldErrors(maxHours int) []problem.FieldError {
	bad := w.Request.fieldErrors(maxHours)
	w.CustomerName = strings.TrimSpace(w.CustomerName)
	if w.CustomerName == "" || utf8.RuneCountInString(w.CustomerName) > 100 || strings.ContainsFunc(w.CustomerName, unicode.IsControl) {
		bad = append(bad, fieldError("customer_name", "INVALID", "Required text without control characters."))
	}
	if w.CustomerPhone != "" && !phonePattern.MatchString(w.CustomerPhone) {
		bad = append(bad, fieldError("customer_phone", "INVALID", "Enter 8 to 15 digits, optionally starting with +."))
	}
	if !slices.Contains(paymentMethods, w.PaymentMethod) {
		bad = append(bad, fieldError("payment_method", "INVALID", "Use cash, transfer, card_terminal or other."))
	}
	if !w.Confirm {
		bad = append(bad, fieldError("confirm", "REQUIRED", "Confirm the walk-in: it cannot be cancelled."))
	}
	return bad
}

// CreateWalkIn books a court as confirmed and records the offline payment.
func (s *Service) CreateWalkIn(ctx context.Context, w WalkIn) (View, error) {
	who := auth.FromContext(ctx)
	var out View
	err := s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		v, err := s.d.Venue.Settings(ctx)
		if err != nil {
			return err
		}
		if bad := w.fieldErrors(v.MaxBookingHours); bad != nil {
			return problem.Validation(bad...)
		}
		court, err := s.d.Venue.BookableCourt(ctx, who.VenueID, w.CourtID)
		if err != nil {
			return err
		}
		now := s.d.Clock.Now()
		// The desk may sell the hour already running (D-053). Venue time is a
		// whole-hour offset, so truncating gives the start of that hour.
		hour := now.Truncate(time.Hour)
		if err := s.checkTime(ctx, v, w.Request, hour, hour); err != nil {
			return err
		}
		b := newBooking(who.VenueID, court, w.Request, now)
		b.Kind, b.Status, b.CustomerName, b.CreatedBy = KindWalkIn, Confirmed, &w.CustomerName, who.UserID
		if w.CustomerPhone != "" {
			if b.CustomerPhone, err = s.d.Phones.Encrypt([]byte(w.CustomerPhone), b.ID[:]); err != nil {
				return fmt.Errorf("booking: phone: %w", err)
			}
		}
		if err := checkTransition(Change{To: Confirmed, Actor: ActorAdmin, Kind: b.Kind, Now: now}); err != nil {
			return err
		}
		if err := s.store(ctx, b, nil, &now, ActorAdmin); err != nil {
			return err
		}
		err = s.d.Payments.RecordOffline(ctx, OfflinePayment{VenueID: b.VenueID, BookingID: b.ID,
			RecordedBy: who.UserID, Amount: b.TotalAmount, Method: w.PaymentMethod, At: now})
		if err != nil {
			return err
		}
		err = s.d.Audit.Record(ctx, audit.Entry{VenueID: b.VenueID, ActorID: who.UserID, Action: "WALK_IN_CREATED",
			TargetType: "booking", TargetID: b.ID, Details: map[string]any{"court_id": b.CourtID,
				"starts_at": b.StartsAt, "hours": b.Hours, "amount": b.TotalAmount, "method": w.PaymentMethod}})
		if err != nil {
			return err
		}
		views, err := s.adminViews(ctx, []Booking{b})
		if err != nil {
			return err
		}
		out = views[0]
		return nil
	})
	return out, err
}

func isAdmin(who auth.Identity) bool { return who.Role == auth.RoleAdmin }

// owned finds a booking the caller may see: a player's own, or any of the
// admin's venue. Others read as absent, so ids cannot be probed.
func (s *Service) owned(ctx context.Context, id uuid.UUID, lock bool) (Booking, error) {
	who := auth.FromContext(ctx)
	b, ok, err := s.d.Claims.find(ctx, id, lock)
	if err != nil {
		return b, err
	}
	switch {
	case !ok,
		isAdmin(who) && b.VenueID != who.VenueID,
		!isAdmin(who) && (b.UserID == nil || *b.UserID != who.UserID):
		return Booking{}, notFound()
	}
	return b, nil
}

// Cancel cancels a booking. An admin gives a reason; a player does not.
func (s *Service) Cancel(ctx context.Context, id uuid.UUID, reason string) (View, error) {
	who := auth.FromContext(ctx)
	actor := ActorPlayer
	if isAdmin(who) {
		actor = ActorAdmin
		reason = strings.TrimSpace(reason)
		if reason == "" || utf8.RuneCountInString(reason) > 500 {
			return View{}, problem.Validation(fieldError("reason", "INVALID", "Give a reason of 1 to 500 characters."))
		}
	}
	var out View
	err := s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		b, err := s.owned(ctx, id, true)
		if err != nil {
			return err
		}
		if err := checkTransition(b.change(Cancelled, actor, s.d.Clock.Now())); err != nil {
			return err
		}
		from := b.Status
		if err := s.d.Claims.setCancelled(ctx, b.ID, who.UserID, reason); err != nil {
			return err
		}
		if err := s.d.Claims.release(ctx, b.ID); err != nil {
			return err
		}
		if err := s.d.Claims.history(ctx, b.ID, from, Cancelled, actor, &who.UserID, reason); err != nil {
			return err
		}
		b.Status, b.HoldExpiresAt = Cancelled, nil
		if err := s.d.Payments.CancelPending(ctx, b.ID); err != nil {
			return err
		}
		if from == Confirmed {
			if err := s.refund(ctx, b, actor); err != nil {
				return err
			}
			if err := s.d.Claims.emails.Request(ctx, *b.UserID, templateCancelled, templateCancelled+":"+b.ID.String()); err != nil {
				return err
			}
		}
		if actor == ActorAdmin {
			err = s.d.Audit.Record(ctx, audit.Entry{VenueID: b.VenueID, ActorID: who.UserID, Action: "BOOKING_CANCELLED",
				TargetType: "booking", TargetID: b.ID, Details: map[string]any{"from": from, "reason": reason}})
			if err != nil {
				return err
			}
		}
		views, err := s.views(ctx, []Booking{b})
		if err != nil {
			return err
		}
		out = views[0]
		return nil
	})
	return out, err
}

// refund records what a cancelled paid booking owes (LLD 03 section 3.4): an
// admin's cancellation always the full amount, a player's only when the start
// is strictly further away than the venue's cutoff.
func (s *Service) refund(ctx context.Context, b Booking, by Actor) error {
	paymentID, amount, paid, err := s.d.Payments.Settled(ctx, b.ID)
	if err != nil || !paid {
		return err
	}
	r := refund.Refund{VenueID: b.VenueID, BookingID: b.ID, PaymentID: paymentID, Amount: amount,
		Status: refund.Pending, Reason: refund.AdminCancel}
	if by == ActorPlayer {
		settings, err := s.d.Venue.Settings(ctx)
		if err != nil {
			return err
		}
		r.Reason = refund.PlayerCancel
		if b.StartsAt.Sub(s.d.Clock.Now()) <= time.Duration(settings.RefundCutoffHours)*time.Hour {
			r.Status = refund.NotEligible
		}
	}
	return s.d.Refunds.Owe(ctx, r)
}

// ForPayment locks the caller's own booking for the rest of the transaction.
func (s *Service) ForPayment(ctx context.Context, id uuid.UUID) (Booking, error) {
	return s.owned(ctx, id, true)
}

// Lock locks any booking for the rest of the transaction. It is for the
// payment module, which has no caller to check.
func (s *Service) Lock(ctx context.Context, id uuid.UUID) (Booking, error) {
	b, ok, err := s.d.Claims.find(ctx, id, true)
	if err == nil && !ok {
		err = notFound()
	}
	return b, err
}

// Confirm makes a paid hold permanent. It fails when the deadline has passed
// or the booking is no longer waiting for payment; the payment module then
// handles the money as a late payment.
func (s *Service) Confirm(ctx context.Context, id uuid.UUID, actor Actor) error {
	return s.d.Store.WithTx(ctx, func(ctx context.Context) error {
		b, ok, err := s.d.Claims.find(ctx, id, true)
		if err != nil {
			return err
		}
		if !ok {
			return notFound()
		}
		if err := checkTransition(b.change(Confirmed, actor, s.d.Clock.Now())); err != nil {
			return err
		}
		if err := s.d.Claims.setConfirmed(ctx, id); err != nil {
			return err
		}
		if err := s.d.Claims.history(ctx, id, b.Status, Confirmed, actor, nil, ""); err != nil {
			return err
		}
		return s.d.Claims.emails.Request(ctx, *b.UserID, templateConfirmed, templateConfirmed+":"+id.String())
	})
}

// ExpireHolds releases every hold whose deadline has passed and reports how
// many there were.
func (s *Service) ExpireHolds(ctx context.Context) (int, error) {
	total := 0
	for {
		var n int
		err := s.d.Store.WithTx(ctx, func(ctx context.Context) (err error) {
			n, err = s.d.Claims.expireDue(ctx, expiryBatch)
			return err
		})
		if err != nil {
			return total, err
		}
		total += n
		if n < expiryBatch {
			return total, nil
		}
	}
}

// SendReminders requests the reminder of each confirmed online booking that
// starts within a day. The dedupe key stops repeats.
func (s *Service) SendReminders(ctx context.Context) error {
	due, err := s.d.Claims.dueReminders(ctx, reminderWindow)
	if err != nil {
		return err
	}
	for _, b := range due {
		if err := s.d.Claims.emails.Request(ctx, b.UserID, templateReminder, "reminder:"+b.ID.String()); err != nil {
			return err
		}
	}
	return nil
}

// Notice is what an email says about a booking.
type Notice struct {
	UserID           uuid.UUID
	Status           Status
	Court            string
	Start, End       time.Time
	Total            int64
	CancelledByOwner bool
	Refund           *RefundSummary
}

// Notice returns the current facts of an online booking.
func (s *Service) Notice(ctx context.Context, id uuid.UUID) (Notice, error) {
	b, ok, err := s.d.Claims.find(ctx, id, false)
	if err == nil && (!ok || b.UserID == nil) {
		err = notFound()
	}
	if err != nil {
		return Notice{}, err
	}
	courts, err := s.d.Venue.AllCourts(ctx, b.VenueID)
	if err != nil {
		return Notice{}, err
	}
	refunds, err := s.d.Refunds.Summaries(ctx, []uuid.UUID{b.ID})
	if err != nil {
		return Notice{}, err
	}
	var owed *RefundSummary
	if r, ok := refunds[b.ID]; ok {
		owed = &RefundSummary{Status: r.Status, Amount: r.Amount}
	}
	return Notice{Refund: owed, UserID: *b.UserID, Status: b.Status, Court: courts[b.CourtID].Name,
		Start: b.StartsAt, End: b.EndsAt, Total: b.TotalAmount,
		CancelledByOwner: b.CancelledBy != nil && *b.CancelledBy == *b.UserID}, nil
}

func (s *Service) view(b Booking, court venue.Court, payment *PaymentSummary, refund *RefundSummary) View {
	local := func(t time.Time) time.Time { return t.In(clock.Jakarta) }
	var hold *time.Time
	if b.HoldExpiresAt != nil {
		t := local(*b.HoldExpiresAt)
		hold = &t
	}
	return View{
		ID: b.ID, Court: CourtRef{ID: court.ID, Name: court.Name, Type: court.TypeName},
		Kind: b.Kind, Status: b.Status, Phase: phaseOf(b.Status, b.StartsAt, b.EndsAt, s.d.Clock.Now()),
		StartsAt: local(b.StartsAt), EndsAt: local(b.EndsAt), Hours: b.Hours,
		HourlyPrice: b.HourlyPrice, TotalAmount: b.TotalAmount, HoldExpiresAt: hold,
		Payment: payment, Refund: refund, CreatedAt: local(b.CreatedAt),
	}
}

func (s *Service) views(ctx context.Context, list []Booking) ([]View, error) {
	if len(list) == 0 {
		return []View{}, nil
	}
	courts, err := s.d.Venue.AllCourts(ctx, list[0].VenueID)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, len(list))
	for i, b := range list {
		ids[i] = b.ID
	}
	payments, err := s.d.Payments.Summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	refunds, err := s.d.Refunds.Summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(list))
	for i, b := range list {
		var p *PaymentSummary
		if found, ok := payments[b.ID]; ok {
			p = &found
		}
		var r *RefundSummary
		if found, ok := refunds[b.ID]; ok {
			r = &RefundSummary{Status: found.Status, Amount: found.Amount}
		}
		out[i] = s.view(b, courts[b.CourtID], p, r)
	}
	return out, nil
}

// adminViews adds who booked.
func (s *Service) adminViews(ctx context.Context, list []Booking) ([]View, error) {
	out, err := s.views(ctx, list)
	if err != nil {
		return nil, err
	}
	who, err := s.contacts(ctx, list)
	if err != nil {
		return nil, err
	}
	for i, b := range list {
		c := who[b.ID]
		out[i].UserID = b.UserID
		if c.Name != "" {
			out[i].CustomerName = &c.Name
		}
		out[i].CustomerEmail, out[i].CustomerPhone = c.Email, c.Phone
	}
	return out, nil
}

// contacts is who booked, by booking id: the account of an online booking, or
// what the desk wrote down for a walk-in, whose phone admins see in full.
func (s *Service) contacts(ctx context.Context, list []Booking) (map[uuid.UUID]contact.Contact, error) {
	var ids []uuid.UUID
	for _, b := range list {
		if b.UserID != nil {
			ids = append(ids, *b.UserID)
		}
	}
	accounts, err := s.d.Users.Contacts(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]contact.Contact, len(list))
	for _, b := range list {
		var c contact.Contact
		if b.UserID != nil {
			c = accounts[*b.UserID]
		}
		if b.CustomerName != nil {
			c.Name = *b.CustomerName
		}
		if len(b.CustomerPhone) > 0 {
			plain, err := s.d.Phones.Decrypt(b.CustomerPhone, b.ID[:])
			if err != nil {
				return nil, fmt.Errorf("booking: phone: %w", err)
			}
			c.Phone = string(plain)
		}
		out[b.ID] = c
	}
	return out, nil
}

// Customers is who made each booking, for the admin views of payments and
// refunds. The caller passes ids of its own venue only.
func (s *Service) Customers(ctx context.Context, bookingIDs []uuid.UUID) (map[uuid.UUID]contact.Contact, error) {
	if len(bookingIDs) == 0 {
		return nil, nil
	}
	list, err := s.d.Claims.byIDs(ctx, bookingIDs)
	if err != nil {
		return nil, err
	}
	return s.contacts(ctx, list)
}

func (s *Service) present(ctx context.Context, list []Booking) ([]View, error) {
	if isAdmin(auth.FromContext(ctx)) {
		return s.adminViews(ctx, list)
	}
	return s.views(ctx, list)
}

// Get returns one booking the caller may see.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (View, error) {
	b, err := s.owned(ctx, id, false)
	if err != nil {
		return View{}, err
	}
	out, err := s.present(ctx, []Booking{b})
	if err != nil {
		return View{}, err
	}
	return out[0], nil
}

// Filter narrows a list. From and To are venue dates, both included. Kind,
// CourtID, UserID, Customer and PaymentStatus are for admins.
type Filter struct {
	Status, Phase, Kind, From, To, Customer string
	// PaymentStatus is the status of the latest payment.
	PaymentStatus   string
	CourtID, UserID *uuid.UUID
}

func (f Filter) query() (query, []problem.FieldError) {
	q := query{status: Status(f.Status), phase: Phase(f.Phase), kind: Kind(f.Kind),
		customer: f.Customer, courtID: f.CourtID, userID: f.UserID, paymentStatus: f.PaymentStatus}
	var bad []problem.FieldError
	oneOf := func(field, v string, allowed ...string) {
		if v != "" && !slices.Contains(allowed, v) {
			bad = append(bad, fieldError(field, "INVALID", "Use "+strings.Join(allowed, ", ")+"."))
		}
	}
	// PostgreSQL refuses these bytes, which would turn a bad search into a 500.
	if !utf8.ValidString(f.Customer) || strings.ContainsFunc(f.Customer, unicode.IsControl) {
		bad = append(bad, fieldError("q", "INVALID", "Use printable characters."))
	}
	oneOf("status", f.Status, string(PendingPayment), string(Confirmed), string(Cancelled), string(Expired))
	oneOf("phase", f.Phase, string(Upcoming), string(InProgress), string(Completed))
	oneOf("kind", f.Kind, string(Online), string(KindWalkIn))
	oneOf("payment_status", f.PaymentStatus, "PENDING", "PAID", "FAILED", "EXPIRED", "CANCELLED")
	date := func(field, v string, days int) *time.Time {
		if v == "" {
			return nil
		}
		d, err := venue.ParseDate(v)
		if err != nil {
			bad = append(bad, fieldError(field, "INVALID", "Use YYYY-MM-DD."))
			return nil
		}
		t := d.AddDays(days).At(0)
		return &t
	}
	q.from, q.to = date("from", f.From, 0), date("to", f.To, 1)
	return q, bad
}

// List returns bookings, newest start first: the caller's own for a player,
// all of the venue for an admin.
func (s *Service) List(ctx context.Context, f Filter, p httpx.Page) ([]View, int, error) {
	q, bad := f.query()
	if bad != nil {
		return nil, 0, problem.Validation(bad...)
	}
	who := auth.FromContext(ctx)
	if isAdmin(who) {
		q.venueID = who.VenueID
	} else {
		v, err := s.d.Venue.Settings(ctx)
		if err != nil {
			return nil, 0, err
		}
		q.venueID, q.userID = v.ID, &who.UserID
	}
	if q.customer != "" && isAdmin(who) {
		ids, err := s.d.Users.Matching(ctx, q.customer)
		if err != nil {
			return nil, 0, err
		}
		q.customerIDs = ids
	}
	rows, total, err := s.d.Claims.list(ctx, q, p.Size, p.Offset())
	if err != nil {
		return nil, 0, err
	}
	out, err := s.present(ctx, rows)
	return out, total, err
}
