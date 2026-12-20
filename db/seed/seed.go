// Package seed holds the seed definitions (LLD 09 section 6). The init
// profile is safe in every environment: it creates the single venue with its
// default hours, court types and courts, adds no users, and does nothing when
// a venue already exists, so admin edits are never overwritten.
package seed

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/google/uuid"
)

// Default venue content. Prices and hours are illustrative and admin-editable
// (D-028).
const (
	VenueName          = "Lobby Padel"
	WeekdayOpen        = "07:00"
	WeekdayClose       = "22:00"
	WeekendOpen        = "07:00"
	WeekendClose       = "23:00"
	OutdoorHourlyPrice = 250000
	IndoorHourlyPrice  = 350000
)

// Result reports what Init did.
type Result struct {
	Created bool      // false when a venue already existed and nothing was written
	VenueID uuid.UUID // the new venue when Created
}

// advisoryLockKey serialises concurrent seed runs.
const advisoryLockKey = 727002

// Init seeds the init profile in one transaction. db must connect as a role
// that may insert into venues, venue_hours, court_types, courts and audit_log
// (the app role can).
func Init(ctx context.Context, db *sql.DB) (Result, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, fmt.Errorf("seed: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLockKey); err != nil {
		return Result{}, fmt.Errorf("seed: lock: %w", err)
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM venues`).Scan(&n); err != nil {
		return Result{}, fmt.Errorf("seed: count venues: %w", err)
	}
	if n > 0 {
		return Result{}, nil
	}

	venueID, err := newID()
	if err != nil {
		return Result{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO venues (id, name) VALUES ($1, $2)`, venueID, VenueName); err != nil {
		return Result{}, fmt.Errorf("seed: venue: %w", err)
	}
	for _, h := range []struct{ day, open, close string }{
		{"WEEKDAY", WeekdayOpen, WeekdayClose},
		{"WEEKEND", WeekendOpen, WeekendClose},
	} {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO venue_hours (venue_id, day_type, open_time, close_time) VALUES ($1, $2, $3, $4)`,
			venueID, h.day, h.open, h.close); err != nil {
			return Result{}, fmt.Errorf("seed: hours: %w", err)
		}
	}

	types := []struct {
		name  string
		price int64
		count int
	}{
		{"Outdoor", OutdoorHourlyPrice, 2},
		{"Indoor", IndoorHourlyPrice, 2},
	}
	court := 1
	for _, ct := range types {
		typeID, err := newID()
		if err != nil {
			return Result{}, err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO court_types (id, venue_id, name, hourly_price) VALUES ($1, $2, $3, $4)`,
			typeID, venueID, ct.name, ct.price); err != nil {
			return Result{}, fmt.Errorf("seed: court type: %w", err)
		}
		for i := 0; i < ct.count; i++ {
			courtID, err := newID()
			if err != nil {
				return Result{}, err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO courts (id, venue_id, court_type_id, name) VALUES ($1, $2, $3, $4)`,
				courtID, venueID, typeID, fmt.Sprintf("Court %d", court)); err != nil {
				return Result{}, fmt.Errorf("seed: court: %w", err)
			}
			court++
		}
	}

	auditID, err := newID()
	if err != nil {
		return Result{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO audit_log (id, venue_id, actor_label, action, target_type, target_id, details)
		 VALUES ($1, $2, 'CLI', 'SEED_INIT', 'venue', $2, '{"profile":"init"}')`,
		auditID, venueID); err != nil {
		return Result{}, fmt.Errorf("seed: audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Result{}, fmt.Errorf("seed: commit: %w", err)
	}
	return Result{Created: true, VenueID: venueID}, nil
}

func newID() (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("seed: id: %w", err)
	}
	return id, nil
}
