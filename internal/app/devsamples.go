package app

import (
	"context"
	"fmt"
	"io"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/contact"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/booking"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/crypto"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/venue"
)

// SeedSampleBookings adds development bookings, as the given admin and player
// would make them: two walk-ins and one unpaid hold in the next three days. It
// does nothing when the venue already has a booking.
func SeedSampleBookings(ctx context.Context, cfg *config.Config, adminEmail, playerEmail string, out io.Writer) error {
	store, err := db.Open(ctx, cfg.DatabaseURL.Reveal(), db.Options{ApplicationName: "lobby-padel-cli"})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	phones, err := crypto.NewCipher(cfg.PhoneEnc.Keys, cfg.PhoneEnc.ActiveID)
	if err != nil {
		return err
	}
	clk := clock.System{}
	// Walk-ins and holds send no email, and the holds are counted without the
	// HTTP rate limit.
	_, venues, bookings := newBooking(bookingDeps{store: store, clock: clk, users: noLock{}, phones: phones})

	userID := func(email string) (id uuid.UUID, err error) {
		err = store.SQL().QueryRowContext(ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(&id)
		if err != nil {
			err = fmt.Errorf("sample bookings: find %s: %w", email, err)
		}
		return id, err
	}
	adminID, err := userID(adminEmail)
	if err != nil {
		return err
	}
	playerID, err := userID(playerEmail)
	if err != nil {
		return err
	}
	v, err := venues.Settings(ctx)
	if err != nil {
		return err
	}
	admin := auth.WithIdentity(ctx, auth.Identity{UserID: adminID, VenueID: v.ID, Role: auth.RoleAdmin, Status: auth.StatusActive})
	player := auth.WithIdentity(ctx, auth.Identity{UserID: playerID, Role: auth.RolePlayer, Status: auth.StatusActive})

	_, total, err := bookings.List(admin, booking.Filter{}, httpx.Page{Number: 1, Size: 1})
	if err != nil || total > 0 {
		return err
	}
	courts, _, err := venues.BookableCourts(ctx, v.ID, 3, 0)
	if err != nil {
		return err
	}
	if len(courts) < 3 {
		_, err = fmt.Fprintln(out, "fewer than three bookable courts; no sample bookings")
		return err
	}
	today := venue.LocalDate(clk.Now())
	request := func(court, days, hour, hours int) booking.Request {
		return booking.Request{CourtID: courts[court].ID, StartsAt: today.AddDays(days).At(hour), Hours: hours}
	}
	for _, w := range []booking.WalkIn{
		{Request: request(0, 1, 10, 2), CustomerName: "Budi", PaymentMethod: "cash", Confirm: true},
		{Request: request(2, 2, 18, 1), CustomerName: "Sari", PaymentMethod: "transfer", Confirm: true},
	} {
		if _, err := bookings.CreateWalkIn(admin, w); err != nil {
			return fmt.Errorf("sample walk-in: %w", err)
		}
	}
	if _, err := bookings.Create(player, uuid.New(), request(1, 3, 19, 1)); err != nil {
		return fmt.Errorf("sample booking: %w", err)
	}
	_, err = fmt.Fprintln(out, "added 3 sample bookings")
	return err
}

// noLock is for the single-writer command line.
type noLock struct{}

func (noLock) LockUser(context.Context, uuid.UUID) error { return nil }

// The command line shows no admin view.
func (noLock) Contacts(context.Context, []uuid.UUID) (map[uuid.UUID]contact.Contact, error) {
	return nil, nil
}
func (noLock) Matching(context.Context, string) ([]uuid.UUID, error) { return nil, nil }
