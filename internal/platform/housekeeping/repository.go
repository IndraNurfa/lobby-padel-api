// Package housekeeping deletes rows that are past their use (LLD 06 section 3).
package housekeeping

import (
	"context"
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// Repository runs the purges.
type Repository struct {
	store *db.Store
	clock clock.Clock
}

// New returns a Repository.
func New(store *db.Store, clk clock.Clock) *Repository { return &Repository{store, clk} }

const day = 24 * time.Hour

// Sessions removes sessions 7 days past absolute expiry or revoked more than
// 30 days ago; their refresh tokens cascade.
func (r *Repository) Sessions(ctx context.Context) error {
	now := r.clock.Now()
	return r.store.Conn(ctx).Exec(`DELETE FROM sessions WHERE absolute_expires_at < ? OR revoked_at < ?`,
		now.Add(-7*day), now.Add(-30*day)).Error
}

// IdempotencyKeys removes keys older than 24 hours.
func (r *Repository) IdempotencyKeys(ctx context.Context) error {
	return r.store.Conn(ctx).Exec(`DELETE FROM idempotency_keys WHERE created_at < ?`, r.clock.Now().Add(-day)).Error
}
