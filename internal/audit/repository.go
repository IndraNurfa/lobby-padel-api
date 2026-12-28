// Package audit writes the append-only audit log and system events.
package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/logging"
)

// Entry is one administrative action. Details hold old and new values, never
// secrets or personal data.
type Entry struct {
	VenueID    uuid.UUID
	ActorID    uuid.UUID // zero for the command line
	ActorLabel string    // defaults to ADMIN
	Action     string
	TargetType string
	TargetID   uuid.UUID
	Details    map[string]any
}

// Repository stores audit entries.
type Repository struct{ store *db.Store }

// NewRepository returns a Repository.
func NewRepository(store *db.Store) *Repository { return &Repository{store} }

// Record writes an admin action. Call it inside the transaction that makes
// the change, so both are saved or neither is.
func (r *Repository) Record(ctx context.Context, e Entry) error {
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	details, err := json.Marshal(e.Details)
	if err != nil {
		return fmt.Errorf("audit: details: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("audit: id: %w", err)
	}
	if e.ActorLabel == "" {
		e.ActorLabel = "ADMIN"
	}
	actor := uuid.NullUUID{UUID: e.ActorID, Valid: e.ActorID != uuid.Nil}
	err = r.store.Conn(ctx).Exec(`INSERT INTO audit_log
		(id, venue_id, actor_id, actor_label, action, target_type, target_id, details, request_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?::jsonb, NULLIF(?, ''))`,
		id, e.VenueID, actor, e.ActorLabel, e.Action, e.TargetType, e.TargetID, string(details), logging.RequestID(ctx)).Error
	if err != nil {
		return fmt.Errorf("audit: record %s: %w", e.Action, err)
	}
	return nil
}

// SystemEvents stores operational events.
type SystemEvents struct {
	store *db.Store
	clock clock.Clock
}

// NewSystemEvents returns a SystemEvents writer.
func NewSystemEvents(store *db.Store, clk clock.Clock) *SystemEvents {
	return &SystemEvents{store, clk}
}

// Record writes one event. Details hold ids and counts, never personal data.
// An event describing a business change belongs in that change's transaction;
// failure events are best effort, so their callers ignore the error.
func (s *SystemEvents) Record(ctx context.Context, sev Severity, typ string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("audit: details: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("audit: id: %w", err)
	}
	err = s.store.Conn(ctx).Exec(`INSERT INTO system_events (id, severity, type, occurred_at, request_id, details)
		VALUES (?, ?, ?, ?, NULLIF(?, ''), ?::jsonb)`,
		id, sev, typ, s.clock.Now(), logging.RequestID(ctx), string(raw)).Error
	if err != nil {
		return fmt.Errorf("audit: system event %s: %w", typ, err)
	}
	return nil
}

// retention of system events (LLD 06 section 3).
const retention = 180 * 24 * time.Hour

// Purge deletes old events in batches and records how many went.
func (s *SystemEvents) Purge(ctx context.Context) error {
	var total int64
	for {
		res := s.store.Conn(ctx).Exec(`DELETE FROM system_events WHERE id IN
			(SELECT id FROM system_events WHERE occurred_at < ? LIMIT 1000)`, s.clock.Now().Add(-retention))
		if res.Error != nil {
			return fmt.Errorf("audit: purge: %w", res.Error)
		}
		total += res.RowsAffected
		if res.RowsAffected < 1000 {
			break
		}
	}
	return s.Record(ctx, Info, SystemEventsPurged, map[string]any{"count": total})
}

// listQuery filters the audit log and system events; zero values do not filter.
type listQuery struct {
	venueID            uuid.UUID // audit log only: system events have no venue
	actorID            *uuid.UUID
	action, targetType string
	severity, typ      string
	from, to           *time.Time // [from, to)
}

// filter builds a WHERE clause from fixed column conditions and bound values.
type filter struct {
	where string
	args  []any
}

func (f *filter) and(cond string, v any) {
	f.where, f.args = f.where+" AND "+cond, append(f.args, v)
}

// between limits a time column to [from, to).
func (f *filter) between(column string, from, to *time.Time) {
	if from != nil {
		f.and(column+" >= ?", *from)
	}
	if to != nil {
		f.and(column+" < ?", *to)
	}
}

type entryRow struct {
	ID                          uuid.UUID
	ActorID, TargetID           *uuid.UUID
	ActorLabel, Action, Details string
	TargetType                  string
	RequestID                   *string
	CreatedAt                   time.Time
}

// page counts the rows of a table that match and reads one page of them into
// rows. Table, columns and order are constants of this file.
func page(ctx context.Context, store *db.Store, table, columns, order string, f filter, limit, offset int, rows any) (int, error) {
	var total int
	if err := store.Conn(ctx).Raw("SELECT count(*) FROM "+table+" WHERE "+f.where, f.args...).Scan(&total).Error; err != nil {
		return 0, fmt.Errorf("audit: count %s: %w", table, err)
	}
	err := store.Conn(ctx).Raw("SELECT "+columns+" FROM "+table+" WHERE "+f.where+" ORDER BY "+order+" LIMIT ? OFFSET ?",
		append(f.args, limit, offset)...).Scan(rows).Error
	if err != nil {
		return 0, fmt.Errorf("audit: list %s: %w", table, err)
	}
	return total, nil
}

// listEntries returns one venue's audit log, newest first.
func listEntries(ctx context.Context, store *db.Store, q listQuery, limit, offset int) ([]entryRow, int, error) {
	f := filter{where: "venue_id = ?", args: []any{q.venueID}}
	if q.actorID != nil {
		f.and("actor_id = ?", *q.actorID)
	}
	if q.action != "" {
		f.and("action = ?", q.action)
	}
	if q.targetType != "" {
		f.and("target_type = ?", q.targetType)
	}
	f.between("created_at", q.from, q.to)
	var rows []entryRow
	total, err := page(ctx, store, "audit_log", `id, actor_id, actor_label, action, target_type, target_id,
		details::text AS details, request_id, created_at`, "created_at DESC, id DESC", f, limit, offset, &rows)
	return rows, total, err
}

type eventRow struct {
	ID                           uuid.UUID
	Severity, Type, Details      string
	OccurredAt                   time.Time
	UserID, BookingID, PaymentID *uuid.UUID
	RequestID                    *string
}

// listEvents returns system events, newest first.
func listEvents(ctx context.Context, store *db.Store, q listQuery, limit, offset int) ([]eventRow, int, error) {
	f := filter{where: "TRUE"}
	if q.severity != "" {
		f.and("severity = ?", q.severity)
	}
	if q.typ != "" {
		f.and("type = ?", q.typ)
	}
	f.between("occurred_at", q.from, q.to)
	var rows []eventRow
	total, err := page(ctx, store, "system_events", `id, severity, type, occurred_at, user_id, booking_id, payment_id,
		request_id, details::text AS details`, "occurred_at DESC, id DESC", f, limit, offset, &rows)
	return rows, total, err
}
