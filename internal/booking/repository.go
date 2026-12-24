// Package booking owns court claims and availability (the booking core
// arrives in M6).
package booking

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
	"github.com/IndraNurfa/lobby-padel-api/internal/venue"
)

// Claims reads and writes court_claims, the table whose exclusion constraint
// prevents double booking.
type Claims struct {
	store *db.Store
	clock clock.Clock
}

var _ venue.SlotClaimer = (*Claims)(nil)

// NewClaims returns a Claims repository.
func NewClaims(store *db.Store, clk clock.Clock) *Claims { return &Claims{store, clk} }

type claimed struct {
	CourtID    uuid.UUID
	Start, End time.Time
}

// busy returns the claimed ranges that overlap [from, to). Expired holds that
// are not swept yet do not count.
func (r *Claims) busy(ctx context.Context, venueID uuid.UUID, from, to time.Time) ([]claimed, error) {
	var out []claimed
	err := r.store.Conn(ctx).Raw(`SELECT court_id, lower(during) AS start, upper(during) AS "end"
		FROM court_claims WHERE venue_id = ? AND during && tstzrange(?, ?, '[)')
		AND (expires_at IS NULL OR expires_at > ?)`, venueID, from, to, r.clock.Now()).Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("booking: busy: %w", err)
	}
	return out, nil
}

// releaseExpired frees expired holds in a range and marks their bookings
// EXPIRED (LLD 02 section 5).
// TODO(M4/M6): also write the payment_expired outbox event here.
func (r *Claims) releaseExpired(ctx context.Context, courtID uuid.UUID, from, to time.Time) error {
	var ids []string
	err := r.store.Conn(ctx).Raw(`WITH expired AS (
		  DELETE FROM court_claims WHERE court_id = ? AND during && tstzrange(?, ?, '[)')
		  AND expires_at IS NOT NULL AND expires_at <= ? RETURNING booking_id)
		UPDATE bookings SET status = 'EXPIRED', hold_expires_at = NULL, updated_at = now()
		WHERE id IN (SELECT booking_id FROM expired) AND status = 'PENDING_PAYMENT' RETURNING id::text`,
		courtID, from, to, r.clock.Now()).Scan(&ids).Error
	if err != nil {
		return fmt.Errorf("booking: release expired: %w", err)
	}
	for _, id := range ids {
		err := r.store.Conn(ctx).Exec(`INSERT INTO booking_history (id, booking_id, from_status, to_status, actor_type, reason)
			VALUES (?, ?, 'PENDING_PAYMENT', 'EXPIRED', 'SYSTEM', 'hold expired')`, uuid.Must(uuid.NewV7()), id).Error
		if err != nil {
			return fmt.Errorf("booking: history: %w", err)
		}
	}
	return nil
}

// ClaimBlock implements venue.SlotClaimer.
func (r *Claims) ClaimBlock(ctx context.Context, b venue.Block) error {
	if err := r.releaseExpired(ctx, b.CourtID, b.StartsAt, b.EndsAt); err != nil {
		return err
	}
	err := r.store.Conn(ctx).Exec(`INSERT INTO court_claims (id, venue_id, court_id, kind, block_id, during)
		VALUES (?, ?, ?, 'BLOCK', ?, tstzrange(?, ?, '[)'))`,
		uuid.Must(uuid.NewV7()), b.VenueID, b.CourtID, b.ID, b.StartsAt, b.EndsAt).Error
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23P01" {
		return problem.New(problem.SlotUnavailable, "The court is already taken in this time range.")
	}
	if err != nil {
		return fmt.Errorf("booking: claim block: %w", err)
	}
	return nil
}

// ReleaseBlock implements venue.SlotClaimer.
func (r *Claims) ReleaseBlock(ctx context.Context, blockID uuid.UUID) error {
	if err := r.store.Conn(ctx).Exec(`DELETE FROM court_claims WHERE block_id = ?`, blockID).Error; err != nil {
		return fmt.Errorf("booking: release block: %w", err)
	}
	return nil
}
