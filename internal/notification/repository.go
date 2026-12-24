package notification

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// Delivery is the record of one email. Bodies are never stored.
type Delivery struct {
	ID        uuid.UUID
	UserID    *uuid.UUID
	Template  string
	DedupeKey string
	Status    string
}

type repository struct{ store *db.Store }

// insert adds a QUEUED delivery and reports false when the key already exists.
func (r repository) insert(ctx context.Context, d Delivery, now time.Time) (bool, error) {
	res := r.store.Conn(ctx).Exec(`INSERT INTO email_deliveries (id, user_id, template, dedupe_key, status, created_at)
		VALUES (?, ?, ?, ?, 'QUEUED', ?) ON CONFLICT (dedupe_key) DO NOTHING`,
		d.ID, d.UserID, d.Template, d.DedupeKey, now)
	if res.Error != nil {
		return false, fmt.Errorf("notification: insert delivery: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

func (r repository) get(ctx context.Context, id uuid.UUID) (Delivery, bool, error) {
	var rows []Delivery
	err := r.store.Conn(ctx).Raw(`SELECT id, user_id, template, dedupe_key, status FROM email_deliveries WHERE id = ?`, id).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return Delivery{}, false, err
	}
	return rows[0], true, nil
}

// attempted counts one try. An empty status leaves the delivery queued.
func (r repository) attempted(ctx context.Context, id uuid.UUID, status, lastError string, now time.Time) error {
	if status == "" {
		status = "QUEUED"
	}
	err := r.store.Conn(ctx).Exec(`UPDATE email_deliveries SET attempts = attempts + 1, status = ?,
		last_error = NULLIF(?, ''), sent_at = CASE WHEN ? = 'SENT' THEN ?::timestamptz END WHERE id = ?`,
		status, lastError, status, now, id).Error
	if err != nil {
		return fmt.Errorf("notification: update delivery: %w", err)
	}
	return nil
}

func (r repository) sentSince(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := r.store.Conn(ctx).Raw(`SELECT count(*) FROM email_deliveries WHERE status = 'SENT' AND sent_at > ?`, since).Scan(&n).Error
	return n, err
}
