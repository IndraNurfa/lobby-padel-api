// Package outbox saves side effects in the same transaction as the change
// that needs them, and relays them to the queue (LLD 06 section 1).
package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// Event is one pending side effect. Payloads hold ids only.
type Event struct {
	ID      uuid.UUID
	Type    string
	Payload []byte
}

// Publisher hands an event to the queue. Publishing the same event id twice
// must be harmless.
type Publisher interface {
	Publish(ctx context.Context, e Event) error
}

// Writer adds events.
type Writer struct {
	store *db.Store
	clock clock.Clock
}

// NewWriter returns a Writer.
func NewWriter(store *db.Store, clk clock.Clock) *Writer { return &Writer{store, clk} }

// Add stores an event. Call it inside the transaction making the change.
func (w *Writer) Add(ctx context.Context, eventType, aggregateType string, aggregateID uuid.UUID, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("outbox: payload: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("outbox: id: %w", err)
	}
	now := w.clock.Now()
	err = w.store.Conn(ctx).Exec(`INSERT INTO outbox_events
		(id, event_type, aggregate_type, aggregate_id, payload, available_at, created_at)
		VALUES (?, ?, ?, ?, ?::jsonb, ?, ?)`, id, eventType, aggregateType, aggregateID, string(raw), now, now).Error
	if err != nil {
		return fmt.Errorf("outbox: add %s: %w", eventType, err)
	}
	return nil
}

const (
	batch      = 50
	stuckAfter = 5 * time.Minute
	maxBackoff = 5 * time.Minute
	keepSent   = 30 * 24 * time.Hour
)

// Relay moves pending events to the queue.
type Relay struct {
	store     *db.Store
	publisher Publisher
	events    *audit.SystemEvents
	clock     clock.Clock
	alerted   time.Time
}

// NewRelay returns a Relay. Run it from one goroutine at a time.
func NewRelay(store *db.Store, p Publisher, events *audit.SystemEvents, clk clock.Clock) *Relay {
	return &Relay{store: store, publisher: p, events: events, clock: clk}
}

func backoff(attempts int) time.Duration {
	if attempts > 8 {
		return maxBackoff
	}
	return min(time.Second<<attempts, maxBackoff)
}

// Run publishes one batch and returns how many were sent. A row is marked
// only after it is queued, so a crash re-publishes it under the same id.
func (r *Relay) Run(ctx context.Context) (int, error) {
	sent := 0
	err := r.store.WithTx(ctx, func(ctx context.Context) error {
		var rows []struct {
			ID        uuid.UUID
			EventType string
			Payload   string
			Attempts  int
		}
		now := r.clock.Now()
		err := r.store.Conn(ctx).Raw(`SELECT id, event_type, payload::text AS payload, attempts FROM outbox_events
			WHERE status = 'PENDING' AND available_at <= ? ORDER BY created_at, id LIMIT ?
			FOR UPDATE SKIP LOCKED`, now, batch).Scan(&rows).Error
		if err != nil {
			return err
		}
		for _, row := range rows {
			perr := r.publisher.Publish(ctx, Event{ID: row.ID, Type: row.EventType, Payload: []byte(row.Payload)})
			if perr == nil {
				sent++
				err = r.store.Conn(ctx).Exec(`UPDATE outbox_events SET status = 'SENT', sent_at = ? WHERE id = ?`, now, row.ID).Error
			} else {
				err = r.store.Conn(ctx).Exec(`UPDATE outbox_events SET attempts = attempts + 1, available_at = ? WHERE id = ?`,
					now.Add(backoff(row.Attempts+1)), row.ID).Error
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("outbox: relay: %w", err)
	}
	return sent, r.reportStuck(ctx)
}

// reportStuck raises OUTBOX_STUCK at most once per stuckAfter.
func (r *Relay) reportStuck(ctx context.Context) error {
	now := r.clock.Now()
	if now.Sub(r.alerted) < stuckAfter {
		return nil
	}
	var n int
	err := r.store.Conn(ctx).Raw(`SELECT count(*) FROM outbox_events WHERE status = 'PENDING' AND created_at < ?`,
		now.Add(-stuckAfter)).Scan(&n).Error
	if err != nil || n == 0 {
		return err
	}
	r.alerted = now
	return r.events.Record(ctx, audit.Error, audit.OutboxStuck, map[string]any{"count": n})
}

// Purge deletes events sent more than 30 days ago.
func (r *Relay) Purge(ctx context.Context) (int64, error) {
	res := r.store.Conn(ctx).Exec(`DELETE FROM outbox_events WHERE status = 'SENT' AND sent_at < ?`,
		r.clock.Now().Add(-keepSent))
	return res.RowsAffected, res.Error
}
