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
