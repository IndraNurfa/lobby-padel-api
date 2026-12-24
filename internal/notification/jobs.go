package notification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/queue"
)

// Task types.
const (
	TaskSend       = "email:send"
	TaskSendSecret = "email:send_secret" //nolint:gosec // a task name, not a credential
)

const sendTimeout = 30 * time.Second

type emailPayload struct {
	DeliveryID uuid.UUID `json:"delivery_id"`
}

type secretPayload struct {
	DeliveryID uuid.UUID `json:"delivery_id"`
	Template   string    `json:"template"`
	UserID     uuid.UUID `json:"to_user_id"`
	Token      string    `json:"token"`
}

// EmailTask is the queue route of EventEmailRequested.
func EmailTask(payload []byte) (*asynq.Task, []asynq.Option) {
	return asynq.NewTask(TaskSend, payload),
		[]asynq.Option{asynq.Queue(queue.Critical), asynq.MaxRetry(8), asynq.Timeout(sendTimeout)}
}

func secretTask(p secretPayload) (*asynq.Task, []asynq.Option) {
	raw, _ := json.Marshal(p) // strings and ids only: cannot fail
	return asynq.NewTask(TaskSendSecret, raw),
		[]asynq.Option{asynq.Queue(queue.Critical), asynq.MaxRetry(5), asynq.Timeout(sendTimeout), asynq.Retention(0)}
}

// Register adds the email handlers to the worker.
func (s *Service) Register(mux *asynq.ServeMux) {
	mux.HandleFunc(TaskSend, func(ctx context.Context, t *asynq.Task) error {
		var p emailPayload
		if err := json.Unmarshal(t.Payload(), &p); err != nil {
			return fmt.Errorf("notification: bad payload: %w", asynq.SkipRetry)
		}
		return s.deliver(ctx, p.DeliveryID, func(ctx context.Context, d Delivery) (string, Data, error) {
			load, ok := s.loaders[d.Template]
			if !ok {
				return "", nil, fmt.Errorf("%w: no data source for this template", ErrPermanent)
			}
			return load(ctx, d)
		})
	})
	mux.HandleFunc(TaskSendSecret, func(ctx context.Context, t *asynq.Task) error {
		var p secretPayload
		if err := json.Unmarshal(t.Payload(), &p); err != nil {
			return fmt.Errorf("notification: bad payload: %w", asynq.SkipRetry)
		}
		return s.deliver(ctx, p.DeliveryID, func(ctx context.Context, _ Delivery) (string, Data, error) {
			return s.secretMessage(ctx, p)
		})
	})
}

// deliver sends one delivery and records the outcome. It is idempotent: a
// finished delivery is skipped. A crash between the SMTP accept and the status
// update can still send twice, which SMTP cannot prevent.
func (s *Service) deliver(ctx context.Context, id uuid.UUID, load Loader) error {
	d, ok, err := s.repo.get(ctx, id)
	if err != nil || !ok || d.Status != "QUEUED" {
		return err
	}
	to, data, err := load(ctx, d)
	if err == nil {
		var m Message
		if m, err = Render(data); err == nil {
			m.To = to
			err = s.c.Mailer.Send(ctx, m)
		}
	}
	// Record the outcome even when the task deadline has passed.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err == nil {
		return s.repo.attempted(wctx, id, "SENT", "", s.c.Clock.Now())
	}

	retried, _ := asynq.GetRetryCount(ctx)
	maximum, _ := asynq.GetMaxRetry(ctx)
	permanent := errors.Is(err, ErrPermanent)
	status := ""
	if permanent || retried >= maximum {
		status = "FAILED"
	}
	uerr := s.c.Store.WithTx(wctx, func(ctx context.Context) error {
		if uerr := s.repo.attempted(ctx, id, status, reason(err), s.c.Clock.Now()); uerr != nil || status == "" {
			return uerr
		}
		return s.c.Events.Record(ctx, audit.Error, audit.EmailFailed,
			map[string]any{"delivery_id": id, "template": d.Template})
	})
	if permanent {
		return uerr // nothing to retry
	}
	return errors.Join(err, uerr)
}

// reason is a short description without personal data: errors from the mailer
// carry categories only, and anything else is not copied.
func reason(err error) string {
	switch {
	case errors.Is(err, ErrNotAllowed):
		return "recipient not in the development allow-list"
	case errors.Is(err, ErrPermanent):
		return "permanent failure"
	default:
		return "temporary failure"
	}
}
