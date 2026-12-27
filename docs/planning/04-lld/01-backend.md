# 01. Backend design

## 1. Repository layout (`lobby-padel-api`)

```
cmd/
  api/            HTTP server (role: api)
  worker/         Asynq worker (role: worker)
  scheduler/      periodic loops and outbox relay (role: scheduler)
  migrate/        goose runner (role: migrate)
  cli/            one-off commands: create-admin, seed (init | dev)
api/
  openapi.yaml    the contract (source of truth)
internal/
  identity/       users, sessions, tokens, auth handlers
  venue/          venue settings, hours, court types, courts, blocks, calendar
  booking/        availability, holds, state machine, walk-ins, cancellation
  payment/        Midtrans client, payments, webhook, reconciliation, payment history
  refund/         refunds, ledger, cash-flow reports
  notification/   templates, mailer port, email deliveries
  analytics/      read-only reporting
  audit/          audit_log and system_events
  platform/       config, logger, tracing, metrics, http middleware, db and tx, redis, outbox, clock, crypto, ratelimit
db/
  migrations/     goose SQL files
  seed/           init and dev seed definitions
deploy/
  observability/  collector, Prometheus rules, Grafana dashboards, Loki and Tempo config
  helm/           chart (validated, never deployed)
docs/             README, architecture, ADRs, runbooks, environment reference
```

Each module has the same internal files: `domain.go` (types, rules, errors), `service.go` (use cases), `repository.go` (GORM inside, domain types outside), `http.go` (handlers implementing the generated interface), `jobs.go` (Asynq handlers, if any). Nothing outside a module imports its `repository.go` or GORM models.

## 2. Dependency rules

```mermaid
flowchart LR
  booking --> venue
  booking --> refund
  booking --> audit
  payment --> booking
  payment --> refund
  payment --> audit
  refund --> audit
  identity --> audit
  venue --> audit
  analytics -.reads.-> db[(views)]
  notification -.event consumers.-> booking
  all[all modules] --> platform
```

- An arrow means "calls the other module's exported service interface". The graph has **no cycles**. A lint rule (`depguard` or `go-arch-lint`) enforces it in CI.
- `booking` never calls `payment`. A cancelled booking emits a `booking.cancelled` outbox event, and a payment job cancels the Midtrans transaction. This is what avoids the booking to payment to booking cycle.
- `payment` calls `booking.Confirm(...)` through a small interface defined in the `payment` package (the consumer owns the interface).
- Modules never read another module's tables. The one exception is `analytics`, which reads through SQL views owned by its migrations.

## 3. Transactions

`platform/db` provides `WithTx(ctx, func(ctx) error)`. The transaction is stored in the context, and every repository takes its `*gorm.DB` from the context (falling back to the pool). A use case that must be atomic across modules (cancel booking creates a refund and a ledger entry, webhook confirms a booking and writes history and ledger) runs in a single `WithTx`.

Rules:
- No network call (Midtrans, SMTP, Redis) inside a transaction. Side effects are outbox rows written in the transaction.
- Default isolation `READ COMMITTED`. Correctness comes from constraints and explicit row locks (`SELECT ... FOR UPDATE`), not from a higher isolation level.
- Unique and exclusion violations are translated in the repository to domain errors (`ErrSlotUnavailable`, `ErrDuplicate`), never leaked as SQL errors.

## 4. Time

- `platform/clock` exposes `Now()` so tests can freeze it. Production uses the system clock.
- `time/tzdata` is imported so `Asia/Jakarta` loads on minimal images.
- `venue.Calendar` is the only place that does local-time math: `LocalDate(t)`, `DayType(date)` (Saturday and Sunday are `WEEKEND`), `OpeningRange(date)`, `WithinHours(start, end)`, and `HoursBetween`. It has table tests for midnight, weekends and the closing hour. No code parses date strings by hand.
- Instants are `time.Time` in UTC internally and are serialized with the `+07:00` offset at the API edge. PostgreSQL columns are `timestamptz` with the database and session timezone set to `Asia/Jakarta` [Confirmed D-008].

## 5. Errors

Domain errors are typed values with a stable code. The HTTP layer maps them once, in a central error handler, to RFC 9457 `application/problem+json` (catalogue in `04-api.md`). Unexpected errors become a generic 500 with the request id, and the details go to logs and traces only.

## 6. Idempotency

`POST /v1/bookings` requires an `Idempotency-Key` header (UUID). The `idempotency_keys` table stores `(user_id, key, request_hash, status, response_status, response_body)`. A repeat with the same key and body returns the stored response. The same key with a different body returns `422 IDEMPOTENCY_KEY_REUSED`. A repeat while the first is still running returns `409 REQUEST_IN_PROGRESS`. Keys are purged after 24 hours.

## 7. Configuration reference (backend)

The application reads configuration from environment variables and **refuses to start** when a required one is missing or malformed (fixes assessment H2). No secret has a default.

| Variable | Required | Meaning |
|---|---|---|
| `APP_ENV` | yes | `development`, `test`, `staging`, `production` |
| `HTTP_ADDR` | no | listen address, default `:8080` |
| `DATABASE_URL` | yes | PostgreSQL URL for the app role (no DDL) |
| `MIGRATE_DATABASE_URL` | migrate only | PostgreSQL URL for the migrate role |
| `REDIS_URL` | yes | Redis URL |
| `JWT_KEYS` | yes | JSON map `kid` to base64 secret (at least 32 bytes each) |
| `JWT_ACTIVE_KID` | yes | key id used to sign |
| `TOKEN_HMAC_KEY` / `TOKEN_HMAC_KID` | yes | key for hashing tokens at rest |
| `PHONE_ENC_KEYS` / `PHONE_ENC_ACTIVE_KID` | yes | AES-256 keys for phone encryption |
| `MIDTRANS_SERVER_KEY`, `MIDTRANS_CLIENT_KEY`, `MIDTRANS_SIGNATURE_KEY` (optional, defaults to the server key) | yes | sandbox keys (local env files only, never committed) |
| `MIDTRANS_BASE_URL` | no | default `https://app.sandbox.midtrans.com` |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM` | yes | Google SMTP, App Password |
| `WEB_BASE_URL` | yes | used to build email links and the Midtrans finish URL |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | no | collector address |
| `LOG_LEVEL` | no | default `info` |
| `SWAGGER_ENABLED` | no | forced off in production |
| `TRUSTED_PROXIES` | no | CIDR list for client IP extraction |

## 8. Health and operations

- `/healthz`: process is alive, no dependencies. `/readyz`: PostgreSQL ping and Redis ping, with a 1-second timeout. `/metrics`: Prometheus, served on a separate internal port so it is never exposed through the ingress.
- Graceful shutdown on `SIGTERM`: stop accepting, drain in-flight requests (up to 25 seconds), stop the Asynq server (finish active tasks), flush traces, close pools.
- Outbound calls: Midtrans 5-second timeout, SMTP 15 seconds, bounded retries with jitter only for idempotent calls.
