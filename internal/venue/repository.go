package venue

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// errDuplicate reports a unique violation (a name already in use).
var errDuplicate = errors.New("venue: duplicate")

// Repository reads and writes the venue tables.
type Repository struct{ store *db.Store }

// NewRepository returns a Repository.
func NewRepository(store *db.Store) *Repository { return &Repository{store} }

func translate(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return errDuplicate
	}
	if err != nil {
		return fmt.Errorf("venue: %w", err)
	}
	return nil
}

// lock appends FOR UPDATE so old values read for the audit log stay true.
func lock(q string, forUpdate bool, of string) string {
	if forUpdate {
		return q + " FOR UPDATE OF " + of
	}
	return q
}

func (r *Repository) settings(ctx context.Context, forUpdate bool) (Settings, bool, error) {
	var rows []Settings
	q := lock(`SELECT v.* FROM venues v ORDER BY v.created_at LIMIT 1`, forUpdate, "v")
	if err := r.store.Conn(ctx).Raw(q).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return Settings{}, false, translate(err)
	}
	return rows[0], true, nil
}

func (r *Repository) saveSettings(ctx context.Context, s Settings) error {
	return translate(r.store.Conn(ctx).Exec(`UPDATE venues SET hold_window_minutes=?,
		hold_end_before_start_minutes=?, min_online_lead_minutes=?, max_advance_days=?,
		max_booking_hours=?, max_unpaid_holds=?, refund_cutoff_hours=?, updated_at=now() WHERE id=?`,
		s.HoldWindowMinutes, s.HoldEndBeforeStartMinutes, s.MinOnlineLeadMinutes, s.MaxAdvanceDays,
		s.MaxBookingHours, s.MaxUnpaidHolds, s.RefundCutoffHours, s.ID).Error)
}

func (r *Repository) hours(ctx context.Context, venueID uuid.UUID) (map[DayType]Hours, error) {
	var rows []struct{ DayType, Open, Close string }
	err := r.store.Conn(ctx).Raw(`SELECT day_type, open_time::text AS open, close_time::text AS close
		FROM venue_hours WHERE venue_id=?`, venueID).Scan(&rows).Error
	if err != nil {
		return nil, translate(err)
	}
	out := map[DayType]Hours{}
	for _, h := range rows {
		open, err1 := strconv.Atoi(h.Open[:2])
		closing, err2 := strconv.Atoi(h.Close[:2])
		if err := errors.Join(err1, err2); err != nil {
			return nil, translate(err)
		}
		out[DayType(h.DayType)] = Hours{open, closing}
	}
	return out, nil
}

func (r *Repository) saveHours(ctx context.Context, venueID uuid.UUID, day DayType, h Hours) error {
	return translate(r.store.Conn(ctx).Exec(`INSERT INTO venue_hours (venue_id, day_type, open_time, close_time)
		VALUES (?, ?, ?::time, ?::time) ON CONFLICT (venue_id, day_type)
		DO UPDATE SET open_time=excluded.open_time, close_time=excluded.close_time`,
		venueID, day, fmt.Sprintf("%02d:00", h.Open), fmt.Sprintf("%02d:00", h.Close)).Error)
}

const courtTypeColumns = `SELECT t.id, t.name, t.hourly_price, t.is_active FROM court_types t`

func (r *Repository) courtTypes(ctx context.Context, venueID uuid.UUID, limit, offset int) ([]CourtType, int, error) {
	var out []CourtType
	var total int
	c := r.store.Conn(ctx)
	if err := c.Raw(`SELECT count(*) FROM court_types WHERE venue_id=?`, venueID).Scan(&total).Error; err != nil {
		return nil, 0, translate(err)
	}
	err := r.store.Conn(ctx).Raw(courtTypeColumns+` WHERE t.venue_id=? ORDER BY t.name, t.id LIMIT ? OFFSET ?`,
		venueID, limit, offset).Scan(&out).Error
	return out, total, translate(err)
}

func (r *Repository) courtType(ctx context.Context, venueID, id uuid.UUID, forUpdate bool) (CourtType, bool, error) {
	var rows []CourtType
	q := lock(courtTypeColumns+` WHERE t.venue_id=? AND t.id=?`, forUpdate, "t")
	if err := r.store.Conn(ctx).Raw(q, venueID, id).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return CourtType{}, false, translate(err)
	}
	return rows[0], true, nil
}

func (r *Repository) insertCourtType(ctx context.Context, venueID uuid.UUID, t CourtType) error {
	return translate(r.store.Conn(ctx).Exec(`INSERT INTO court_types (id, venue_id, name, hourly_price)
		VALUES (?, ?, ?, ?)`, t.ID, venueID, t.Name, t.HourlyPrice).Error)
}

func (r *Repository) saveCourtType(ctx context.Context, t CourtType) error {
	return translate(r.store.Conn(ctx).Exec(`UPDATE court_types SET name=?, hourly_price=?, is_active=?,
		updated_at=now() WHERE id=?`, t.Name, t.HourlyPrice, t.IsActive, t.ID).Error)
}

const courtColumns = `SELECT c.id, c.name, c.court_type_id, t.name AS type_name, t.hourly_price,
	c.is_active, t.is_active AS type_active FROM courts c JOIN court_types t ON t.id=c.court_type_id`

// courts lists courts by name; bookableOnly hides inactive courts and types.
func (r *Repository) courts(ctx context.Context, venueID uuid.UUID, bookableOnly bool, limit, offset int) ([]Court, int, error) {
	where := ` WHERE c.venue_id=?`
	if bookableOnly {
		where += ` AND c.is_active AND t.is_active`
	}
	var total int
	if err := r.store.Conn(ctx).Raw(`SELECT count(*) FROM courts c JOIN court_types t ON t.id=c.court_type_id`+where,
		venueID).Scan(&total).Error; err != nil {
		return nil, 0, translate(err)
	}
	var out []Court
	err := r.store.Conn(ctx).Raw(courtColumns+where+` ORDER BY c.name, c.id LIMIT ? OFFSET ?`,
		venueID, limit, offset).Scan(&out).Error
	return out, total, translate(err)
}

func (r *Repository) court(ctx context.Context, venueID, id uuid.UUID, forUpdate bool) (Court, bool, error) {
	var rows []Court
	q := lock(courtColumns+` WHERE c.venue_id=? AND c.id=?`, forUpdate, "c")
	if err := r.store.Conn(ctx).Raw(q, venueID, id).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return Court{}, false, translate(err)
	}
	return rows[0], true, nil
}

func (r *Repository) insertCourt(ctx context.Context, venueID uuid.UUID, c Court) error {
	return translate(r.store.Conn(ctx).Exec(`INSERT INTO courts (id, venue_id, court_type_id, name)
		VALUES (?, ?, ?, ?)`, c.ID, venueID, c.CourtTypeID, c.Name).Error)
}

func (r *Repository) saveCourt(ctx context.Context, c Court) error {
	return translate(r.store.Conn(ctx).Exec(`UPDATE courts SET name=?, court_type_id=?, is_active=?,
		updated_at=now() WHERE id=?`, c.Name, c.CourtTypeID, c.IsActive, c.ID).Error)
}

const blockColumns = `SELECT id, venue_id, court_id, starts_at, ends_at, reason FROM court_blocks`

// blocks lists the blocks of a court that are not removed and not over.
func (r *Repository) blocks(ctx context.Context, courtID uuid.UUID, now time.Time, limit, offset int) ([]Block, int, error) {
	const where = ` WHERE court_id=? AND cancelled_at IS NULL AND ends_at > ?`
	var total int
	if err := r.store.Conn(ctx).Raw(`SELECT count(*) FROM court_blocks`+where, courtID, now).Scan(&total).Error; err != nil {
		return nil, 0, translate(err)
	}
	var out []Block
	err := r.store.Conn(ctx).Raw(blockColumns+where+` ORDER BY starts_at, id LIMIT ? OFFSET ?`,
		courtID, now, limit, offset).Scan(&out).Error
	return out, total, translate(err)
}

func (r *Repository) insertBlock(ctx context.Context, b Block, createdBy uuid.UUID) error {
	return translate(r.store.Conn(ctx).Exec(`INSERT INTO court_blocks
		(id, venue_id, court_id, starts_at, ends_at, reason, created_by) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.VenueID, b.CourtID, b.StartsAt, b.EndsAt, b.Reason, createdBy).Error)
}

// cancelBlock marks an active block removed and returns it.
func (r *Repository) cancelBlock(ctx context.Context, venueID, id uuid.UUID, now time.Time) (Block, bool, error) {
	var rows []Block
	err := r.store.Conn(ctx).Raw(`UPDATE court_blocks SET cancelled_at=? WHERE id=? AND venue_id=?
		AND cancelled_at IS NULL RETURNING id, venue_id, court_id, starts_at, ends_at, reason`,
		now, id, venueID).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return Block{}, false, translate(err)
	}
	return rows[0], true, nil
}
