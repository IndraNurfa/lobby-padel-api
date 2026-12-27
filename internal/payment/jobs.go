package payment

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/queue"
)

// The outbox event and the tasks of this module (LLD 06 section 2).
const (
	EventBookingCancelled = "booking.cancelled"
	TaskCancel            = "payment:cancel_midtrans"
	TaskReconcile         = "payment:reconcile"
)

type taskPayload struct {
	PaymentID uuid.UUID `json:"payment_id"`
}

// CancelTask turns the outbox payload into the cancel task.
func CancelTask(payload []byte) (*asynq.Task, []asynq.Option) {
	return asynq.NewTask(TaskCancel, payload),
		[]asynq.Option{asynq.Queue(queue.Critical), asynq.MaxRetry(5), asynq.Timeout(15 * time.Second)}
}

// ReconcileTask asks about one payment. It is not queued again while one for
// the same payment is waiting.
func ReconcileTask(paymentID uuid.UUID) (*asynq.Task, []asynq.Option) {
	raw, _ := json.Marshal(taskPayload{paymentID}) // an id only: cannot fail
	return asynq.NewTask(TaskReconcile, raw),
		[]asynq.Option{asynq.Queue(queue.Default), asynq.MaxRetry(3), asynq.Timeout(20 * time.Second),
			asynq.Unique(4 * time.Minute)}
}

// Register adds the payment handlers to the worker.
func (s *Service) Register(mux *asynq.ServeMux) {
	handle := func(typ string, run func(context.Context, uuid.UUID) error) {
		mux.HandleFunc(typ, func(ctx context.Context, t *asynq.Task) error {
			var p taskPayload
			if err := json.Unmarshal(t.Payload(), &p); err != nil {
				return fmt.Errorf("payment: bad payload: %w", asynq.SkipRetry)
			}
			return run(ctx, p.PaymentID)
		})
	}
	handle(TaskCancel, s.CancelProvider)
	handle(TaskReconcile, s.Reconcile)
}
