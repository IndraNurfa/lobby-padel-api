// Package booking owns bookings, court claims, availability and the booking
// state machine.
package booking

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	store  *db.Store
	clock  clock.Clock
	emails Emails
}

var _ venue.SlotClaimer = (*Claims)(nil)

// NewClaims returns a Claims repository.
func NewClaims(store *db.Store, clk clock.Clock, emails Emails) *Claims {
	return &Claims{store, clk, emails}
}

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

// lockCourt queues the writers of one court's claims until the transaction
// ends. Without it, concurrent inserts that collide on the exclusion constraint
// can wait for each other and fail as a deadlock instead of SLOT_UNAVAILABLE.
// The constraint, not this lock, is what prevents double booking.
func (r *Claims) lockCourt(ctx context.Context, courtID uuid.UUID) error {
	err := r.store.Conn(ctx).Exec(`SELECT pg_advisory_xact_lock(?, hashtext(?))`, courtLockSpace, courtID.String()).Error
	if err != nil {
		return fmt.Errorf("booking: lock court: %w", err)
	}
	return nil
}

// courtLockSpace keeps these advisory locks apart from others.
const courtLockSpace = 1001

// releaseExpired frees expired holds in a range and marks their bookings
// EXPIRED (LLD 02 section 5). It runs inside the caller's transaction.
func (r *Claims) releaseExpired(ctx context.Context, courtID uuid.UUID, from, to time.Time) error {
	if err := r.lockCourt(ctx, courtID); err != nil {
		return err
	}
	var ids []string
	err := r.store.Conn(ctx).Raw(`SELECT booking_id::text FROM court_claims
		WHERE court_id = ? AND during && tstzrange(?, ?, '[)')
		AND booking_id IS NOT NULL AND expires_at <= ? ORDER BY booking_id`,
		courtID, from, to, r.clock.Now()).Scan(&ids).Error
	if err != nil {
		return fmt.Errorf("booking: find expired: %w", err)
	}
	_, err = r.expire(ctx, ids)
	return err
}

// expireDue expires up to limit holds whose deadline passed, skipping rows
// another transaction is working on.
func (r *Claims) expireDue(ctx context.Context, limit int) (int, error) {
	var ids []string
	err := r.store.Conn(ctx).Raw(`SELECT id::text FROM bookings
		WHERE status = 'PENDING_PAYMENT' AND hold_expires_at <= ?
		ORDER BY hold_expires_at LIMIT ? FOR UPDATE SKIP LOCKED`, r.clock.Now(), limit).Scan(&ids).Error
	if err != nil {
		return 0, fmt.Errorf("booking: find due: %w", err)
	}
	return r.expire(ctx, ids)
}

// expire is PENDING_PAYMENT to EXPIRED for those of the bookings that are still
// due: claim removed, history written, email requested. It updates the booking
// before the claim, the same lock order as a cancellation.
func (r *Claims) expire(ctx context.Context, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	now := r.clock.Now()
	var done []struct{ ID, UserID uuid.UUID }
	err := r.store.Conn(ctx).Raw(`UPDATE bookings SET status = 'EXPIRED', hold_expires_at = NULL, updated_at = ?
		WHERE id IN ? AND status = 'PENDING_PAYMENT' AND hold_expires_at <= ? RETURNING id, user_id`,
		now, ids, now).Scan(&done).Error
	if err != nil {
		return 0, fmt.Errorf("booking: expire: %w", err)
	}
	for _, b := range done {
		if err := r.release(ctx, b.ID); err != nil {
			return 0, err
		}
		if err := r.history(ctx, b.ID, PendingPayment, Expired, ActorSystem, nil, "hold expired"); err != nil {
			return 0, err
		}
		if err := r.emails.Request(ctx, b.UserID, "payment_expired", "payment_expired:"+b.ID.String()); err != nil {
			return 0, fmt.Errorf("booking: expiry email: %w", err)
		}
	}
	return len(done), nil
}

// release frees the court time of a booking.
func (r *Claims) release(ctx context.Context, bookingID uuid.UUID) error {
	if err := r.store.Conn(ctx).Exec(`DELETE FROM court_claims WHERE booking_id = ?`, bookingID).Error; err != nil {
		return fmt.Errorf("booking: release claim: %w", err)
	}
	return nil
}

// claim occupies the court for a booking. expires is nil once it is confirmed.
func (r *Claims) claim(ctx context.Context, b Booking, expires *time.Time) error {
	err := r.store.Conn(ctx).Exec(`INSERT INTO court_claims (id, venue_id, court_id, kind, booking_id, during, expires_at)
		VALUES (?, ?, ?, 'BOOKING', ?, tstzrange(?, ?, '[)'), ?)`,
		uuid.Must(uuid.NewV7()), b.VenueID, b.CourtID, b.ID, b.StartsAt, b.EndsAt, expires).Error
	return taken(err, "claim booking")
}

// taken turns a violation of the no-overlap constraint into SLOT_UNAVAILABLE.
func taken(err error, doing string) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23P01" {
		return problem.New(problem.SlotUnavailable, "The court is already taken in this time range.")
	}
	if err != nil {
		return fmt.Errorf("booking: %s: %w", doing, err)
	}
	return nil
}

func (r *Claims) history(ctx context.Context, bookingID uuid.UUID, from, to Status, actor Actor, actorID *uuid.UUID, reason string) error {
	err := r.store.Conn(ctx).Exec(`INSERT INTO booking_history (id, booking_id, from_status, to_status, actor_type, actor_id, reason, created_at)
		VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, NULLIF(?, ''), ?)`,
		uuid.Must(uuid.NewV7()), bookingID, string(from), to, actor, actorID, reason, r.clock.Now()).Error
	if err != nil {
		return fmt.Errorf("booking: history: %w", err)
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
	return taken(err, "claim block")
}

// ReleaseBlock implements venue.SlotClaimer.
func (r *Claims) ReleaseBlock(ctx context.Context, blockID uuid.UUID) error {
	if err := r.store.Conn(ctx).Exec(`DELETE FROM court_claims WHERE block_id = ?`, blockID).Error; err != nil {
		return fmt.Errorf("booking: release block: %w", err)
	}
	return nil
}

func (r *Claims) insert(ctx context.Context, b Booking, confirmedAt *time.Time) error {
	err := r.store.Conn(ctx).Exec(`INSERT INTO bookings (id, venue_id, court_id, user_id, kind, status,
		starts_at, ends_at, hours, hourly_price_snapshot, total_amount, hold_expires_at, customer_name,
		customer_phone_enc, created_by, confirmed_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.VenueID, b.CourtID, b.UserID, b.Kind, b.Status, b.StartsAt, b.EndsAt, b.Hours, b.HourlyPrice,
		b.TotalAmount, b.HoldExpiresAt, b.CustomerName, b.CustomerPhone, b.CreatedBy, confirmedAt,
		b.CreatedAt, b.CreatedAt).Error
	if err != nil {
		return fmt.Errorf("booking: insert: %w", err)
	}
	return nil
}

const columns = `id, venue_id, court_id, user_id, kind, status, starts_at, ends_at, hours,
	hourly_price_snapshot, total_amount, hold_expires_at, customer_name, customer_phone_enc,
	created_by, cancelled_by, cancel_reason, created_at`

// find returns one booking, locked for the rest of the transaction if lock.
func (r *Claims) find(ctx context.Context, id uuid.UUID, lock bool) (Booking, bool, error) {
	q := "SELECT " + columns + " FROM bookings WHERE id = ?"
	if lock {
		q += " FOR UPDATE"
	}
	var rows []Booking
	if err := r.store.Conn(ctx).Raw(q, id).Scan(&rows).Error; err != nil {
		return Booking{}, false, fmt.Errorf("booking: find: %w", err)
	}
	if len(rows) == 0 {
		return Booking{}, false, nil
	}
	return rows[0], true, nil
}

// query selects bookings; zero values do not filter.
type query struct {
	venueID         uuid.UUID
	userID, courtID *uuid.UUID
	status          Status
	kind            Kind
	phase           Phase
	customer        string      // part of a walk-in name
	customerIDs     []uuid.UUID // or an online booking by one of these
	paymentStatus   string      // of the latest payment
	from, to        *time.Time  // starts_at in [from, to)
}

func (r *Claims) list(ctx context.Context, f query, limit, offset int) ([]Booking, int, error) {
	where, args := "venue_id = ?", []any{f.venueID}
	and := func(cond string, v ...any) { where, args = where+" AND "+cond, append(args, v...) }
	if f.userID != nil {
		and("user_id = ?", *f.userID)
	}
	if f.courtID != nil {
		and("court_id = ?", *f.courtID)
	}
	if f.status != "" {
		and("status = ?", f.status)
	}
	if f.kind != "" {
		and("kind = ?", f.kind)
	}
	now := r.clock.Now()
	switch f.phase {
	case Upcoming:
		and("status = 'CONFIRMED' AND starts_at > ?", now)
	case InProgress:
		and("status = 'CONFIRMED' AND starts_at <= ? AND ends_at >= ?", now, now)
	case Completed:
		and("status = 'CONFIRMED' AND ends_at < ?", now)
	}
	if f.customer != "" {
		// The ids go in one parameter, so any number of matches fits.
		ids := make([]string, len(f.customerIDs))
		for i, id := range f.customerIDs {
			ids[i] = id.String()
		}
		and("(position(lower(?) in lower(customer_name)) > 0 OR user_id = ANY(string_to_array(?, ',')::uuid[]))",
			f.customer, strings.Join(ids, ","))
	}
	if f.paymentStatus != "" {
		// "Latest" as in the payment summary of a booking view. The table is
		// read here because booking never imports payment.
		and(`(SELECT p.status FROM payments p WHERE p.booking_id = bookings.id
			ORDER BY p.created_at DESC, p.id DESC LIMIT 1) = ?`, f.paymentStatus)
	}
	if f.from != nil {
		and("starts_at >= ?", *f.from)
	}
	if f.to != nil {
		and("starts_at < ?", *f.to)
	}
	var total int
	if err := r.store.Conn(ctx).Raw("SELECT count(*) FROM bookings WHERE "+where, args...).Scan(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("booking: count: %w", err)
	}
	var rows []Booking
	err := r.store.Conn(ctx).Raw("SELECT "+columns+" FROM bookings WHERE "+where+
		" ORDER BY starts_at DESC, id DESC LIMIT ? OFFSET ?", append(args, limit, offset)...).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("booking: list: %w", err)
	}
	return rows, total, nil
}

func (r *Claims) byIDs(ctx context.Context, ids []uuid.UUID) ([]Booking, error) {
	var rows []Booking
	err := r.store.Conn(ctx).Raw("SELECT "+columns+" FROM bookings WHERE id IN ?", ids).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("booking: by ids: %w", err)
	}
	return rows, nil
}

func (r *Claims) unpaidHolds(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	err := r.store.Conn(ctx).Raw(`SELECT count(*) FROM bookings
		WHERE user_id = ? AND status = 'PENDING_PAYMENT' AND hold_expires_at > ?`, userID, r.clock.Now()).Scan(&n).Error
	if err != nil {
		return 0, fmt.Errorf("booking: count holds: %w", err)
	}
	return n, nil
}

func (r *Claims) setCancelled(ctx context.Context, id, by uuid.UUID, reason string) error {
	now := r.clock.Now()
	err := r.store.Conn(ctx).Exec(`UPDATE bookings SET status = 'CANCELLED', hold_expires_at = NULL,
		cancelled_at = ?, cancelled_by = ?, cancel_reason = NULLIF(?, ''), updated_at = ? WHERE id = ?`,
		now, by, reason, now, id).Error
	if err != nil {
		return fmt.Errorf("booking: cancel: %w", err)
	}
	return nil
}

// setConfirmed makes the booking and its claim permanent.
func (r *Claims) setConfirmed(ctx context.Context, id uuid.UUID) error {
	now := r.clock.Now()
	err := r.store.Conn(ctx).Exec(`UPDATE bookings SET status = 'CONFIRMED', hold_expires_at = NULL,
		confirmed_at = ?, updated_at = ? WHERE id = ?`, now, now, id).Error
	if err == nil {
		err = r.store.Conn(ctx).Exec(`UPDATE court_claims SET expires_at = NULL WHERE booking_id = ?`, id).Error
	}
	if err != nil {
		return fmt.Errorf("booking: confirm: %w", err)
	}
	return nil
}

// dueReminders lists confirmed online bookings that start within the window
// and were made longer than the window before the start.
func (r *Claims) dueReminders(ctx context.Context, window time.Duration) ([]struct{ ID, UserID uuid.UUID }, error) {
	now := r.clock.Now()
	var out []struct{ ID, UserID uuid.UUID }
	err := r.store.Conn(ctx).Raw(`SELECT id, user_id FROM bookings
		WHERE status = 'CONFIRMED' AND kind = 'ONLINE' AND starts_at > ? AND starts_at <= ?
		AND created_at <= starts_at - make_interval(secs => ?)`,
		now, now.Add(window), window.Seconds()).Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("booking: reminders: %w", err)
	}
	return out, nil
}

// reserveKey claims an idempotency key inside the booking transaction. When it
// is taken, the stored request is returned instead. A concurrent holder of the
// key makes this wait for its commit or rollback.
func (r *Claims) reserveKey(ctx context.Context, userID, key uuid.UUID, hash []byte) (fresh bool, prior storedRequest, err error) {
	res := r.store.Conn(ctx).Exec(`INSERT INTO idempotency_keys (user_id, key, request_hash, status, created_at)
		VALUES (?, ?, ?, 'IN_PROGRESS', ?) ON CONFLICT (user_id, key) DO NOTHING`, userID, key, hash, r.clock.Now())
	if res.Error != nil {
		return false, prior, fmt.Errorf("booking: reserve key: %w", res.Error)
	}
	if res.RowsAffected == 1 {
		return true, prior, nil
	}
	err = r.store.Conn(ctx).Raw(`SELECT request_hash, status, response_body::text AS body FROM idempotency_keys
		WHERE user_id = ? AND key = ?`, userID, key).Scan(&prior).Error
	if err != nil {
		return false, prior, fmt.Errorf("booking: read key: %w", err)
	}
	return false, prior, nil
}

type storedRequest struct {
	RequestHash []byte
	Status      string
	Body        string
}

func (r *Claims) finishKey(ctx context.Context, userID, key uuid.UUID, status int, body []byte) error {
	err := r.store.Conn(ctx).Exec(`UPDATE idempotency_keys SET status = 'DONE', response_status = ?, response_body = ?::jsonb
		WHERE user_id = ? AND key = ?`, status, string(body), userID, key).Error
	if err != nil {
		return fmt.Errorf("booking: finish key: %w", err)
	}
	return nil
}
