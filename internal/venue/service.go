package venue

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Service holds the venue use cases. Every admin change is written to the
// audit log in the same transaction.
type Service struct {
	store  *db.Store
	repo   *Repository
	audit  *audit.Repository
	claims SlotClaimer
	clock  clock.Clock
}

// NewService returns a Service.
func NewService(store *db.Store, claims SlotClaimer, clk clock.Clock) *Service {
	return &Service{store, NewRepository(store), audit.NewRepository(store), claims, clk}
}

func notFound(what string) error {
	return problem.New(problem.NotFound, what+" does not exist.")
}

func invalid(field, code, message string) error {
	return problem.Validation(problem.FieldError{Field: field, Code: code, Message: message})
}

// text trims a required value and checks its length.
func text(field, v string, max int) (string, []problem.FieldError) {
	v = strings.TrimSpace(v)
	if v == "" || utf8.RuneCountInString(v) > max || strings.ContainsFunc(v, unicode.IsControl) {
		return v, []problem.FieldError{{Field: field, Code: "INVALID", Message: "Required text without control characters."}}
	}
	return v, nil
}

const (
	maxName  = 100
	maxPrice = 1_000_000_000 // keeps price x hours far from overflow
)

func priceErrors(p int64) []problem.FieldError {
	if p < 0 || p > maxPrice {
		return []problem.FieldError{{Field: "hourly_price", Code: "OUT_OF_RANGE", Message: "Must be between 0 and 1000000000."}}
	}
	return nil
}

func (s *Service) record(ctx context.Context, action, targetType string, targetID uuid.UUID, details map[string]any) error {
	who := auth.FromContext(ctx)
	return s.audit.Record(ctx, audit.Entry{
		VenueID: who.VenueID, ActorID: who.UserID, Action: action,
		TargetType: targetType, TargetID: targetID, Details: details,
	})
}

type change struct {
	Old any `json:"old"`
	New any `json:"new"`
}

func diff[T comparable](d map[string]any, name string, old, now T) {
	if old != now {
		d[name] = change{old, now}
	}
}

// Settings returns the venue.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	v, ok, err := s.repo.settings(ctx, false)
	if err == nil && !ok {
		return v, notFound("The venue")
	}
	return v, err
}

// Calendar returns the opening-hours calendar of a venue.
func (s *Service) Calendar(ctx context.Context, venueID uuid.UUID) (Calendar, error) {
	h, err := s.repo.hours(ctx, venueID)
	return NewCalendar(h), err
}

// Hours returns the configured hours per day type.
func (s *Service) Hours(ctx context.Context, venueID uuid.UUID) (map[DayType]Hours, error) {
	return s.repo.hours(ctx, venueID)
}

// BookableCourts lists courts open for new bookings.
func (s *Service) BookableCourts(ctx context.Context, venueID uuid.UUID, limit, offset int) ([]Court, int, error) {
	return s.repo.courts(ctx, venueID, true, limit, offset)
}

// BookableCourt returns one court that is open for new bookings.
func (s *Service) BookableCourt(ctx context.Context, venueID, id uuid.UUID) (Court, error) {
	c, ok, err := s.repo.court(ctx, venueID, id, false)
	if err == nil && (!ok || !c.Bookable()) {
		return Court{}, notFound("The court")
	}
	return c, err
}

// AllCourts lists every court of a venue, including inactive ones, to name the
// courts of existing bookings.
func (s *Service) AllCourts(ctx context.Context, venueID uuid.UUID) (map[uuid.UUID]Court, error) {
	list, _, err := s.repo.courts(ctx, venueID, false, 1000, 0)
	out := make(map[uuid.UUID]Court, len(list))
	for _, c := range list {
		out[c.ID] = c
	}
	return out, err
}

// Courts lists every court, for admins.
func (s *Service) Courts(ctx context.Context, p httpx.Page) ([]Court, int, error) {
	return s.repo.courts(ctx, auth.FromContext(ctx).VenueID, false, p.Size, p.Offset())
}

// CourtTypes lists every court type.
func (s *Service) CourtTypes(ctx context.Context, p httpx.Page) ([]CourtType, int, error) {
	return s.repo.courtTypes(ctx, auth.FromContext(ctx).VenueID, p.Size, p.Offset())
}

func settingsErrors(v Settings) []problem.FieldError {
	var out []problem.FieldError
	check := func(field string, value, min, max int) {
		if value < min || value > max {
			out = append(out, problem.FieldError{Field: field, Code: "OUT_OF_RANGE", Message: "The value is out of range."})
		}
	}
	check("hold_window_minutes", v.HoldWindowMinutes, 15, 4320)
	check("hold_end_before_start_minutes", v.HoldEndBeforeStartMinutes, 0, 1440)
	check("min_online_lead_minutes", v.MinOnlineLeadMinutes, 0, 10080)
	check("max_advance_days", v.MaxAdvanceDays, 1, 365)
	check("max_booking_hours", v.MaxBookingHours, 1, 3)
	check("max_unpaid_holds", v.MaxUnpaidHolds, 1, 20)
	check("refund_cutoff_hours", v.RefundCutoffHours, 0, 720)
	// A hold must last at least 15 minutes (FR-B3a).
	if v.MinOnlineLeadMinutes < v.HoldEndBeforeStartMinutes+15 {
		out = append(out, problem.FieldError{Field: "min_online_lead_minutes", Code: "TOO_SHORT",
			Message: "Must be at least 15 minutes more than hold_end_before_start_minutes."})
	}
	return out
}

// ChangeSettings updates the booking rules. Existing bookings are not touched.
func (s *Service) ChangeSettings(ctx context.Context, c SettingsChange) (Settings, error) {
	var out Settings
	err := s.store.WithTx(ctx, func(ctx context.Context) error {
		old, ok, err := s.repo.settings(ctx, true)
		if err != nil {
			return err
		}
		if !ok || old.ID != auth.FromContext(ctx).VenueID {
			return notFound("The venue")
		}
		out = old
		details := map[string]any{}
		for _, f := range []struct {
			name string
			dst  *int
			src  *int
		}{
			{"hold_window_minutes", &out.HoldWindowMinutes, c.HoldWindowMinutes},
			{"hold_end_before_start_minutes", &out.HoldEndBeforeStartMinutes, c.HoldEndBeforeStartMinutes},
			{"min_online_lead_minutes", &out.MinOnlineLeadMinutes, c.MinOnlineLeadMinutes},
			{"max_advance_days", &out.MaxAdvanceDays, c.MaxAdvanceDays},
			{"max_booking_hours", &out.MaxBookingHours, c.MaxBookingHours},
			{"max_unpaid_holds", &out.MaxUnpaidHolds, c.MaxUnpaidHolds},
			{"refund_cutoff_hours", &out.RefundCutoffHours, c.RefundCutoffHours},
		} {
			if f.src != nil {
				diff(details, f.name, *f.dst, *f.src)
				*f.dst = *f.src
			}
		}
		if c == (SettingsChange{}) {
			return invalid("body", "EMPTY", "Give at least one setting to change.")
		}
		if bad := settingsErrors(out); bad != nil {
			return problem.Validation(bad...)
		}
		if err := s.repo.saveSettings(ctx, out); err != nil {
			return err
		}
		return s.record(ctx, "VENUE_SETTINGS_CHANGED", "venue", out.ID, details)
	})
	return out, err
}

// SetHours sets the opening hours of a day type. Existing bookings are not
// touched.
func (s *Service) SetHours(ctx context.Context, day DayType, h Hours) error {
	if day != Weekday && day != Weekend {
		return notFound("The day type")
	}
	venueID := auth.FromContext(ctx).VenueID
	return s.store.WithTx(ctx, func(ctx context.Context) error {
		// Locking the venue row serialises concurrent changes.
		if _, _, err := s.repo.settings(ctx, true); err != nil {
			return err
		}
		all, err := s.repo.hours(ctx, venueID)
		if err != nil {
			return err
		}
		if err := s.repo.saveHours(ctx, venueID, day, h); err != nil {
			return err
		}
		return s.record(ctx, "HOURS_CHANGED", "venue", venueID,
			map[string]any{"day_type": day, "old": all[day], "new": h})
	})
}

// CreateCourtType adds a court type.
func (s *Service) CreateCourtType(ctx context.Context, name string, price int64) (CourtType, error) {
	name, bad := text("name", name, maxName)
	if bad = append(bad, priceErrors(price)...); bad != nil {
		return CourtType{}, problem.Validation(bad...)
	}
	t := CourtType{ID: uuid.Must(uuid.NewV7()), Name: name, HourlyPrice: price, IsActive: true}
	err := s.store.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.insertCourtType(ctx, auth.FromContext(ctx).VenueID, t); err != nil {
			return duplicateName(err)
		}
		return s.record(ctx, "COURT_TYPE_CREATED", "court_type", t.ID,
			map[string]any{"name": t.Name, "hourly_price": t.HourlyPrice})
	})
	return t, err
}

func duplicateName(err error) error {
	if errors.Is(err, errDuplicate) {
		return invalid("name", "DUPLICATE", "This name is already in use.")
	}
	return err
}

// UpdateCourtType changes a type. A new price applies to new bookings only:
// each booking keeps its own price snapshot.
func (s *Service) UpdateCourtType(ctx context.Context, id uuid.UUID, name *string, price *int64, active *bool) (CourtType, error) {
	var out CourtType
	err := s.store.WithTx(ctx, func(ctx context.Context) error {
		old, ok, err := s.repo.courtType(ctx, auth.FromContext(ctx).VenueID, id, true)
		if err != nil {
			return err
		}
		if !ok {
			return notFound("The court type")
		}
		out = old
		var bad []problem.FieldError
		if name != nil {
			out.Name, bad = text("name", *name, maxName)
		}
		if price != nil {
			out.HourlyPrice = *price
			bad = append(bad, priceErrors(*price)...)
		}
		if active != nil {
			out.IsActive = *active
		}
		if bad != nil {
			return problem.Validation(bad...)
		}
		if err := s.repo.saveCourtType(ctx, out); err != nil {
			return duplicateName(err)
		}
		if old.HourlyPrice != out.HourlyPrice {
			if err := s.record(ctx, "PRICE_CHANGED", "court_type", id,
				map[string]any{"hourly_price": change{old.HourlyPrice, out.HourlyPrice}}); err != nil {
				return err
			}
		}
		return s.recordUpdate(ctx, "COURT_TYPE", "court_type", id, old.IsActive, out.IsActive,
			func(d map[string]any) { diff(d, "name", old.Name, out.Name) })
	})
	return out, err
}

// recordUpdate logs a deactivation under its own action and other changes as
// an update.
func (s *Service) recordUpdate(ctx context.Context, prefix, target string, id uuid.UUID, wasActive, isActive bool, fill func(map[string]any)) error {
	d := map[string]any{}
	fill(d)
	diff(d, "is_active", wasActive, isActive)
	if len(d) == 0 {
		return nil
	}
	action := prefix + "_UPDATED"
	if wasActive && !isActive {
		action = prefix + "_DEACTIVATED"
	}
	return s.record(ctx, action, target, id, d)
}

// CreateCourt adds a court.
func (s *Service) CreateCourt(ctx context.Context, name string, typeID uuid.UUID) (Court, error) {
	name, bad := text("name", name, maxName)
	if bad != nil {
		return Court{}, problem.Validation(bad...)
	}
	var out Court
	err := s.store.WithTx(ctx, func(ctx context.Context) error {
		venueID := auth.FromContext(ctx).VenueID
		if err := s.requireType(ctx, venueID, typeID); err != nil {
			return err
		}
		id := uuid.Must(uuid.NewV7())
		if err := s.repo.insertCourt(ctx, venueID, Court{ID: id, Name: name, CourtTypeID: typeID}); err != nil {
			return duplicateName(err)
		}
		var err error
		if out, _, err = s.repo.court(ctx, venueID, id, false); err != nil {
			return err
		}
		return s.record(ctx, "COURT_CREATED", "court", id, map[string]any{"name": name, "court_type_id": typeID})
	})
	return out, err
}

func (s *Service) requireType(ctx context.Context, venueID, typeID uuid.UUID) error {
	_, ok, err := s.repo.courtType(ctx, venueID, typeID, false)
	if err == nil && !ok {
		return invalid("court_type_id", "UNKNOWN", "This court type does not exist.")
	}
	return err
}

// UpdateCourt changes or deactivates a court. Existing bookings stay.
func (s *Service) UpdateCourt(ctx context.Context, id uuid.UUID, name *string, typeID *uuid.UUID, active *bool) (Court, error) {
	var out Court
	err := s.store.WithTx(ctx, func(ctx context.Context) error {
		venueID := auth.FromContext(ctx).VenueID
		old, ok, err := s.repo.court(ctx, venueID, id, true)
		if err != nil {
			return err
		}
		if !ok {
			return notFound("The court")
		}
		next := old
		if name != nil {
			var bad []problem.FieldError
			if next.Name, bad = text("name", *name, maxName); bad != nil {
				return problem.Validation(bad...)
			}
		}
		if typeID != nil {
			if err := s.requireType(ctx, venueID, *typeID); err != nil {
				return err
			}
			next.CourtTypeID = *typeID
		}
		if active != nil {
			next.IsActive = *active
		}
		if err := s.repo.saveCourt(ctx, next); err != nil {
			return duplicateName(err)
		}
		if out, _, err = s.repo.court(ctx, venueID, id, false); err != nil {
			return err
		}
		return s.recordUpdate(ctx, "COURT", "court", id, old.IsActive, next.IsActive, func(d map[string]any) {
			diff(d, "name", old.Name, next.Name)
			diff(d, "court_type_id", old.CourtTypeID, next.CourtTypeID)
		})
	})
	return out, err
}

func (s *Service) requireCourt(ctx context.Context, id uuid.UUID) error {
	_, ok, err := s.repo.court(ctx, auth.FromContext(ctx).VenueID, id, false)
	if err == nil && !ok {
		return notFound("The court")
	}
	return err
}

// Blocks lists the current and future blocks of a court.
func (s *Service) Blocks(ctx context.Context, courtID uuid.UUID, p httpx.Page) ([]Block, int, error) {
	if err := s.requireCourt(ctx, courtID); err != nil {
		return nil, 0, err
	}
	return s.repo.blocks(ctx, courtID, s.clock.Now(), p.Size, p.Offset())
}

func wholeHour(t time.Time) bool { return t.Equal(t.Truncate(time.Hour)) }

// CreateBlock blocks a court. It fails with SLOT_UNAVAILABLE when a booking,
// a live hold or another block overlaps.
func (s *Service) CreateBlock(ctx context.Context, courtID uuid.UUID, start, end time.Time, reason string) (Block, error) {
	reason, bad := text("reason", reason, 500)
	if start.IsZero() || !wholeHour(start) {
		bad = append(bad, problem.FieldError{Field: "starts_at", Code: "NOT_WHOLE_HOUR", Message: "Must be on the hour."})
	}
	switch {
	case end.IsZero() || !wholeHour(end):
		bad = append(bad, problem.FieldError{Field: "ends_at", Code: "NOT_WHOLE_HOUR", Message: "Must be on the hour."})
	case !end.After(start) || !end.After(s.clock.Now()):
		bad = append(bad, problem.FieldError{Field: "ends_at", Code: "INVALID_RANGE", Message: "Must be after starts_at and in the future."})
	}
	if bad != nil {
		return Block{}, problem.Validation(bad...)
	}
	who := auth.FromContext(ctx)
	b := Block{ID: uuid.Must(uuid.NewV7()), VenueID: who.VenueID, CourtID: courtID, StartsAt: start, EndsAt: end, Reason: reason}
	err := s.store.WithTx(ctx, func(ctx context.Context) error {
		if err := s.requireCourt(ctx, courtID); err != nil {
			return err
		}
		if err := s.repo.insertBlock(ctx, b, who.UserID); err != nil {
			return err
		}
		if err := s.claims.ClaimBlock(ctx, b); err != nil {
			return err
		}
		return s.record(ctx, "BLOCK_CREATED", "court_block", b.ID,
			map[string]any{"court_id": courtID, "starts_at": start, "ends_at": end})
	})
	return b, err
}

// RemoveBlock cancels a block and frees its time.
func (s *Service) RemoveBlock(ctx context.Context, id uuid.UUID) error {
	return s.store.WithTx(ctx, func(ctx context.Context) error {
		b, ok, err := s.repo.cancelBlock(ctx, auth.FromContext(ctx).VenueID, id, s.clock.Now())
		if err != nil {
			return err
		}
		if !ok {
			return notFound("The block")
		}
		if err := s.claims.ReleaseBlock(ctx, id); err != nil {
			return err
		}
		return s.record(ctx, "BLOCK_REMOVED", "court_block", id,
			map[string]any{"court_id": b.CourtID, "starts_at": b.StartsAt, "ends_at": b.EndsAt})
	})
}
