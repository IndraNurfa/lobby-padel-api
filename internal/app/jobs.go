package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/IndraNurfa/lobby-padel-api/db/migrations"
	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/booking"
	"github.com/IndraNurfa/lobby-padel-api/internal/identity"
	"github.com/IndraNurfa/lobby-padel-api/internal/notification"
	"github.com/IndraNurfa/lobby-padel-api/internal/payment"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/housekeeping"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/migrate"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/outbox"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/queue"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/redisx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/scheduler"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
)

// jobDeps is what the worker and scheduler roles share.
type jobDeps struct {
	store  *db.Store
	redis  asynq.RedisConnOpt
	client *asynq.Client
	events *audit.SystemEvents
	mail   *notification.Service
	clock  clock.Clock
	// recipient addresses the verification and reset emails.
	recipient func(ctx context.Context, userID uuid.UUID) (email, name string, err error)
	bookings  *booking.Service
	payments  *payment.Service
}

func (d *jobDeps) close() {
	_ = d.client.Close()
	_ = d.store.Close()
}

// newJobDeps refuses to start without PostgreSQL, Redis and a current schema.
func newJobDeps(ctx context.Context, cfg *config.Config, name string) (*jobDeps, error) {
	store, err := db.Open(ctx, cfg.DatabaseURL.Reveal(), db.Options{ApplicationName: name})
	if err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}
	fail := func(err error) (*jobDeps, error) {
		_ = store.Close()
		return nil, fmt.Errorf("start: %w", err)
	}
	if err := migrate.CheckVersion(ctx, store.SQL(), migrations.FS); err != nil {
		return fail(err)
	}
	rdb, err := redisx.Open(ctx, cfg.RedisURL.Reveal())
	if err != nil {
		return fail(err)
	}
	_ = rdb.Close()
	opt, err := asynq.ParseRedisURI(cfg.RedisURL.Reveal())
	if err != nil {
		return fail(fmt.Errorf("redis: invalid URL"))
	}

	clk := clock.System{}
	d := &jobDeps{store: store, redis: opt, client: asynq.NewClient(opt), events: audit.NewSystemEvents(store, clk), clock: clk}
	accounts := identity.New(identity.Config{Store: store})
	d.recipient = accounts.Recipient
	smtp := notification.NewSMTP(notification.SMTPOptions{
		Host: cfg.SMTPHost, Port: cfg.SMTPPort, Username: cfg.SMTPUser,
		Password: cfg.SMTPPass.Reveal(), From: cfg.SMTPFrom,
	})
	d.mail = notification.NewService(notification.Config{
		Store: store, Outbox: outbox.NewWriter(store, clk), Events: d.events, Clock: clk, Queue: d.client,
		Mailer: notification.Guard(smtp, cfg.Env == config.EnvProduction, cfg.EmailDevAllowlist),
		WebURL: cfg.WebBaseURL, Recipient: d.recipient,
	})
	// Each feature that requests an email provides its data.
	_, _, d.bookings = newBooking(bookingDeps{store: store, clock: clk, emails: d.mail})
	d.payments = newPayment(cfg, store, clk, d.mail, d.bookings, nil)
	bookingEmails(d.mail, d.bookings, d.payments, accounts, newRefunds(store, clk, d.mail), cfg.WebBaseURL)
	d.mail.RegisterLoader("already_registered", func(ctx context.Context, n notification.Delivery) (string, notification.Data, error) {
		if n.UserID == nil {
			return "", nil, notification.ErrPermanent
		}
		email, name, err := accounts.Recipient(ctx, *n.UserID)
		if err != nil {
			return "", nil, err
		}
		return email, notification.AlreadyRegistered{Name: name,
			LoginLink: cfg.WebBaseURL + "/login", ResetLink: cfg.WebBaseURL + "/forgot-password"}, nil
	})
	return d, nil
}

// checkLedger raises an event when the ledger and the pending refunds differ.
func (d *jobDeps) checkLedger(ctx context.Context) error {
	liability, pending, err := refund.CheckInvariant(ctx, d.store)
	if err != nil || liability == pending {
		return err
	}
	return d.events.Record(ctx, audit.Error, audit.LedgerInvariantBroken,
		map[string]any{"liability": liability, "pending_refunds": pending})
}

// reconcile checks the ledger and queues a status check for each payment still
// pending. One failing does not stop the other.
func (d *jobDeps) reconcile(ctx context.Context) error {
	return errors.Join(d.checkLedger(ctx), d.queueStatusChecks(ctx))
}

func (d *jobDeps) queueStatusChecks(ctx context.Context) error {
	ids, err := d.payments.Due(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		task, opts := payment.ReconcileTask(id)
		if _, err := d.client.EnqueueContext(ctx, task, opts...); err != nil && !errors.Is(err, asynq.ErrDuplicateTask) {
			return fmt.Errorf("reconcile: %w", err)
		}
	}
	return nil
}

// Worker is the queue consumer role.
type Worker struct {
	deps *jobDeps
	log  *slog.Logger
}

// NewWorker connects the worker.
func NewWorker(ctx context.Context, cfg *config.Config, log *slog.Logger) (*Worker, error) {
	d, err := newJobDeps(ctx, cfg, "lobby-padel-worker")
	if err != nil {
		return nil, err
	}
	return &Worker{d, log}, nil
}

// Run processes tasks until ctx is cancelled, then finishes the active ones.
func (w *Worker) Run(ctx context.Context) error {
	defer w.deps.close()
	srv := queue.NewServer(w.deps.redis, queue.ServerOptions{DeadLetter: w.deps.events.DeadLetter, Log: w.log})
	mux := asynq.NewServeMux()
	w.deps.mail.Register(mux)
	w.deps.payments.Register(mux)
	if err := srv.Start(mux); err != nil {
		return fmt.Errorf("worker: %w", err)
	}
	<-ctx.Done()
	srv.Shutdown()
	w.log.Info("shutdown complete")
	return nil
}

// Scheduler is the periodic-loop role.
type Scheduler struct {
	deps *jobDeps
	s    *scheduler.Scheduler
}

// NewScheduler connects the scheduler and registers its loops.
func NewScheduler(ctx context.Context, cfg *config.Config, log *slog.Logger) (*Scheduler, error) {
	d, err := newJobDeps(ctx, cfg, "lobby-padel-scheduler")
	if err != nil {
		return nil, err
	}
	clk := clock.System{}
	publisher := queue.NewPublisher(d.client)
	publisher.Route(notification.EventEmailRequested, notification.EmailTask)
	publisher.Route(payment.EventBookingCancelled, payment.CancelTask)
	relay := outbox.NewRelay(d.store, publisher, d.events.StuckOutbox, clk)
	clean := housekeeping.New(d.store, clk)

	s := scheduler.New(d.store.SQL(), log, func(ctx context.Context, loop string) {
		if err := d.events.Record(ctx, audit.Error, audit.SchedulerLoopFailed, map[string]any{"loop": loop}); err != nil {
			log.Error("could not record loop failure", "error", err.Error())
		}
	})
	s.Add(scheduler.Every("reconcile_payments", 5*time.Minute, d.reconcile))
	s.Add(scheduler.Every("expire_holds", time.Minute, func(ctx context.Context) error {
		_, err := d.bookings.ExpireHolds(ctx)
		return err
	}))
	s.Add(scheduler.Every("send_reminders", 15*time.Minute, d.bookings.SendReminders))
	s.Add(scheduler.Every("relay_outbox", 2*time.Second, func(ctx context.Context) error {
		_, err := relay.Run(ctx)
		return err
	}))
	s.Add(scheduler.Every("email_quota_check", time.Hour, d.mail.CheckQuota))
	s.Add(scheduler.Daily("cleanup_sessions", 3, 0, clean.Sessions))
	s.Add(scheduler.Daily("purge_system_events", 3, 10, d.events.Purge))
	s.Add(scheduler.Daily("purge_idempotency_keys", 3, 20, clean.IdempotencyKeys))
	s.Add(scheduler.Daily("purge_outbox", 3, 30, func(ctx context.Context) error {
		_, err := relay.Purge(ctx)
		return err
	}))
	return &Scheduler{d, s}, nil
}

// Run runs the loops while this replica holds the scheduler lock.
func (s *Scheduler) Run(ctx context.Context) error {
	defer s.deps.close()
	return s.s.Run(ctx)
}
