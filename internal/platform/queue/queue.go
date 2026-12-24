// Package queue is the Asynq adapter: publishing outbox events as tasks and
// configuring the worker (LLD 06 section 2).
package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/hibiken/asynq"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/outbox"
)

// Queue names; the weights give critical work most of the attention.
const (
	Critical = "critical"
	Default  = "default"
	Low      = "low"
)

// Route turns an event payload into a task.
type Route func(payload []byte) (*asynq.Task, []asynq.Option)

// Publisher implements outbox.Publisher.
type Publisher struct {
	client *asynq.Client
	routes map[string]Route
}

var _ outbox.Publisher = (*Publisher)(nil)

// NewPublisher returns a Publisher.
func NewPublisher(client *asynq.Client) *Publisher {
	return &Publisher{client, map[string]Route{}}
}

// Route registers the task of an event type.
func (p *Publisher) Route(eventType string, r Route) { p.routes[eventType] = r }

// Publish enqueues the event under its own id, so a repeat is rejected by
// Asynq and treated as done.
func (p *Publisher) Publish(ctx context.Context, e outbox.Event) error {
	route, ok := p.routes[e.Type]
	if !ok {
		return fmt.Errorf("queue: no task for event %q", e.Type)
	}
	task, opts := route(e.Payload)
	_, err := p.client.EnqueueContext(ctx, task, append(opts, asynq.TaskID(e.ID.String()))...)
	if errors.Is(err, asynq.ErrTaskIDConflict) {
		return nil
	}
	return err
}

// ServerOptions configures the worker. The zero values suit production.
type ServerOptions struct {
	Events     *audit.SystemEvents
	Log        *slog.Logger
	RetryDelay func(retried int) time.Duration
	Poll       time.Duration // how often due retries are picked up
}

// backoff doubles from 30 seconds to at most an hour, with jitter.
func backoff(retried int) time.Duration {
	d := time.Hour
	if retried < 7 {
		d = 30 * time.Second << retried
	}
	return d - rand.N(d/5) //nolint:gosec // jitter needs no secure randomness
}

// NewServer builds the Asynq server. When a task runs out of retries it is
// archived and JOB_DEAD_LETTER is recorded.
func NewServer(redis asynq.RedisConnOpt, o ServerOptions) *asynq.Server {
	if o.RetryDelay == nil {
		o.RetryDelay = backoff
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return asynq.NewServer(redis, asynq.Config{
		Queues:                   map[string]int{Critical: 6, Default: 3, Low: 1},
		RetryDelayFunc:           func(n int, _ error, _ *asynq.Task) time.Duration { return o.RetryDelay(n) },
		DelayedTaskCheckInterval: o.Poll,
		ShutdownTimeout:          25 * time.Second,
		Logger:                   logger{o.Log},
		ErrorHandler: asynq.ErrorHandlerFunc(func(ctx context.Context, t *asynq.Task, err error) {
			retried, _ := asynq.GetRetryCount(ctx)
			maximum, _ := asynq.GetMaxRetry(ctx)
			o.Log.Warn("task failed", "task", t.Type(), "retried", retried, "error", err.Error())
			if retried < maximum && !errors.Is(err, asynq.SkipRetry) {
				return
			}
			// The task context may already be over its deadline.
			rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if rerr := o.Events.Record(rctx, audit.Error, audit.JobDeadLetter, map[string]any{"task": t.Type()}); rerr != nil {
				o.Log.Error("could not record dead letter", "error", rerr.Error())
			}
		}),
	})
}

// logger adapts slog to Asynq.
type logger struct{ l *slog.Logger }

func (l logger) Debug(a ...any) { l.l.Debug(fmt.Sprint(a...)) }
func (l logger) Info(a ...any)  { l.l.Info(fmt.Sprint(a...)) }
func (l logger) Warn(a ...any)  { l.l.Warn(fmt.Sprint(a...)) }
func (l logger) Error(a ...any) { l.l.Error(fmt.Sprint(a...)) }
func (l logger) Fatal(a ...any) { l.l.Error(fmt.Sprint(a...)) }
