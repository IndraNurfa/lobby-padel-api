package notification

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/outbox"
)

// EventEmailRequested is the outbox event of a requested email.
const EventEmailRequested = "email.requested"

// Loader fetches fresh data for a delivery when it is sent. The module that
// requests a template provides its loader.
type Loader func(ctx context.Context, d Delivery) (to string, data Data, err error)

// Config wires a Service. Recipient is needed only for secret emails and is
// supplied by the identity module (M5).
type Config struct {
	Store     *db.Store
	Outbox    *outbox.Writer
	Events    *audit.SystemEvents
	Mailer    Mailer
	Clock     clock.Clock
	Queue     *asynq.Client
	WebURL    string
	Recipient func(ctx context.Context, userID uuid.UUID) (email, name string, err error)
}

// Service requests and sends email.
type Service struct {
	c       Config
	repo    repository
	loaders map[string]Loader
}

// NewService returns a Service.
func NewService(c Config) *Service {
	return &Service{c, repository{c.Store}, map[string]Loader{}}
}

// RegisterLoader sets how a template gets its data.
func (s *Service) RegisterLoader(template string, l Loader) { s.loaders[template] = l }

// Request queues an email. Call it inside the transaction of the change it
// announces. A repeated dedupe key does nothing.
func (s *Service) Request(ctx context.Context, userID uuid.UUID, template, dedupeKey string) error {
	if _, ok := subjects[template]; !ok {
		return fmt.Errorf("notification: unknown template %q", template)
	}
	return s.c.Store.WithTx(ctx, func(ctx context.Context) error {
		d := Delivery{ID: uuid.Must(uuid.NewV7()), UserID: &userID, Template: template, DedupeKey: dedupeKey}
		added, err := s.repo.insert(ctx, d, s.c.Clock.Now())
		if err != nil || !added {
			return err
		}
		return s.c.Outbox.Add(ctx, EventEmailRequested, "email_delivery", d.ID, emailPayload{d.ID})
	})
}

var secretPages = map[string]struct{ path, expires string }{
	"verify_email":   {"/verify-email", "24 hours"},
	"reset_password": {"/reset-password", "1 hour"},
}

// RequestSecret queues a verify or reset link. The token goes straight to the
// queue and is never written to PostgreSQL. Do not call it in a transaction.
func (s *Service) RequestSecret(ctx context.Context, userID uuid.UUID, template, token string) error {
	if _, ok := secretPages[template]; !ok {
		return fmt.Errorf("notification: %q is not a secret template", template)
	}
	if db.InTx(ctx) {
		return errors.New("notification: RequestSecret must not run in a transaction")
	}
	id := uuid.Must(uuid.NewV7())
	d := Delivery{ID: id, UserID: &userID, Template: template, DedupeKey: "secret:" + id.String()}
	if _, err := s.repo.insert(ctx, d, s.c.Clock.Now()); err != nil {
		return err
	}
	task, opts := secretTask(secretPayload{id, template, userID, token})
	if _, err := s.c.Queue.EnqueueContext(ctx, task, opts...); err != nil {
		return fmt.Errorf("notification: enqueue secret email: %w", err)
	}
	return nil
}

func (s *Service) secretMessage(ctx context.Context, p secretPayload) (string, Data, error) {
	page, ok := secretPages[p.Template]
	if !ok || s.c.Recipient == nil {
		return "", nil, fmt.Errorf("%w: no recipient source", ErrPermanent)
	}
	to, name, err := s.c.Recipient(ctx, p.UserID)
	if err != nil {
		return "", nil, errors.New("notification: could not load the recipient")
	}
	link := s.c.WebURL + page.path + "?token=" + url.QueryEscape(p.Token)
	if p.Template == "verify_email" {
		return to, VerifyEmail{Name: name, Link: link, ExpiresIn: page.expires}, nil
	}
	return to, ResetPassword{Name: name, Link: link, ExpiresIn: page.expires}, nil
}

// quotaWarning is 80% of Gmail's 500 messages per rolling day.
const quotaWarning = 400

// CheckQuota records EMAIL_QUOTA_HIGH when more than 400 messages went out in
// the last 24 hours.
func (s *Service) CheckQuota(ctx context.Context) error {
	n, err := s.repo.sentSince(ctx, s.c.Clock.Now().Add(-24*time.Hour))
	if err != nil || n <= quotaWarning {
		return err
	}
	return s.c.Events.Record(ctx, audit.Warn, audit.EmailQuotaHigh, map[string]any{"sent_last_24h": n})
}
