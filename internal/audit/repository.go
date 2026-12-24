// Package audit writes the append-only audit log.
package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/logging"
)

// Entry is one administrative action. Details hold old and new values, never
// secrets or personal data.
type Entry struct {
	VenueID    uuid.UUID
	ActorID    uuid.UUID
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
	err = r.store.Conn(ctx).Exec(`INSERT INTO audit_log
		(id, venue_id, actor_id, actor_label, action, target_type, target_id, details, request_id)
		VALUES (?, ?, ?, 'ADMIN', ?, ?, ?, ?::jsonb, NULLIF(?, ''))`,
		id, e.VenueID, e.ActorID, e.Action, e.TargetType, e.TargetID, string(details), logging.RequestID(ctx)).Error
	if err != nil {
		return fmt.Errorf("audit: record %s: %w", e.Action, err)
	}
	return nil
}
