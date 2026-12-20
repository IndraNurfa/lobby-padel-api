# 08. Security and observability design

## 1. PII classification

| Data | Where | Class | Protection |
|---|---|---|---|
| Email | `users.email` | Personal, needed for login and email | Plain text (needed for lookup), TLS, not in logs or traces (hashed id only), not in `system_events.details` |
| Full name | `users.full_name`, `bookings.customer_name` | Personal | Plain text, shown only to the owner and admins |
| Phone (optional) | `users.phone_enc`, `bookings.customer_phone_enc` | Personal, more sensitive, rarely searched | **AES-256-GCM** at the application layer [D-044]. Masked in API responses |
| Password | `users.password_hash` | Secret | Argon2id hash only |
| Access and refresh tokens | `sessions`, `refresh_tokens` | Secret | HMAC-SHA-256 only, never the raw value |
| Email tokens | Redis | Secret | Stored hashed, TTL |
| IP address, user agent | `sessions` | Personal (low) | Kept only while the session exists, deleted by `cleanup_sessions` |
| Booking, payment, ledger data | PostgreSQL | Business | Role-based access, append-only where stated |
| Raw webhooks | `payment_events` | Business, internal | Never shown to users. Contains no card data (cards are disabled) |
| Card data | none | | Never touches our servers (Snap hosted page) |

There is no account deletion (D-034). PII retention is a documented policy, not legal advice; the audit log and the ledger are kept indefinitely (D-035).

## 2. Phone encryption

Format of `phone_enc`: `key_id (1 byte) | nonce (12 bytes) | ciphertext+tag`. AES-256-GCM, a fresh random nonce per value, the user or booking id as additional authenticated data (so a ciphertext cannot be moved to another row). Keys come from `PHONE_ENC_KEYS` (map by key id) and the active key from `PHONE_ENC_ACTIVE_KID`. Rotation: add a key, switch the active id, and a `cli reencrypt-phones` command re-encrypts rows lazily or in a batch. The database never holds a key. Decryption happens only in the use cases that return the value to an admin or the owner.

## 3. HTTP and browser hardening

- Next.js sets: `Content-Security-Policy` (default `self`, `script-src` includes the Midtrans Snap origin and a per-request nonce, `frame-src` the Midtrans origin, no inline scripts without a nonce), `Strict-Transport-Security`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin` (and `no-referrer` on token pages), `Permissions-Policy` minimal, `frame-ancestors 'none'` (the Midtrans payment opens in its own popup or page).
- The API sets `Cache-Control: no-store` on authenticated responses and `X-Content-Type-Options: nosniff`. It sends no CORS headers because browsers never call it (HLA section 4).
- Request body limits, a read header timeout, and a write timeout are set on the HTTP server. Unknown JSON fields are rejected.
- SQL: GORM with bound parameters only. Raw SQL is parameterized and reviewed. Sort and filter fields come from allow-lists.
- Output encoding: React escapes by default. Emails use `html/template`. No `dangerouslySetInnerHTML`.
- Secrets: loaded from the environment, refuse to start if missing, never logged, never in client bundles, `.env` files git-ignored, gitleaks in CI and in a pre-commit hook.
- Webhook: signature verification, amount and order check, body size limit, rate limit, optional source-IP allow-list (Midtrans publishes ranges; kept configurable, off by default).
- Dependencies: pinned, Dependabot enabled, `govulncheck`, `npm audit`, Trivy on images, minimal non-root images.
- Account abuse: rate limits (section 5 of `04-api.md`), email verification before booking, a limit of 2 unpaid holds, generic error messages.

## 4. Logging

`log/slog` JSON to stdout. Standard fields on every line: `time`, `level`, `msg`, `service` (role), `version`, `request_id`, `trace_id`, `span_id`. Added when relevant: `user_id`, `booking_id`, `payment_id`, `route`, `status`, `duration_ms`. Never logged: passwords, tokens, secrets, full emails (a short hash is allowed), phone numbers, request or response bodies, the Midtrans server key or webhook bodies. A redaction test checks the logger against a list of sensitive keys. Request logs are one line per request at `info` for non-2xx and at `debug` for health checks.

## 5. Metrics (Prometheus, `/metrics` on the internal port)

| Metric | Type | Labels |
|---|---|---|
| `http_requests_total`, `http_request_duration_seconds` | counter, histogram | `route` (template, not raw path), `method`, `status_class` |
| `db_pool_in_use`, `db_pool_wait_seconds` | gauge, histogram | |
| `bookings_created_total`, `bookings_conflict_total`, `holds_expired_total` | counter | |
| `payments_webhook_total` | counter | `outcome` (`ok`, `duplicate`, `invalid_signature`, `unknown_order`, `error`) |
| `payments_late_total`, `payments_needs_review` | counter, gauge | |
| `refunds_pending`, `refunds_pending_oldest_age_seconds` | gauge | |
| `ledger_invariant_ok` | gauge (1 or 0) | |
| `outbox_pending`, `outbox_oldest_pending_age_seconds` | gauge | |
| `asynq_*` (queue size, latency, processed, failed, archived) | from Asynq metrics | `queue`, `task` |
| `emails_sent_total`, `emails_failed_total`, `emails_last_24h` | counter, gauge | `template` |
| `auth_failures_total`, `auth_lockouts_total`, `refresh_reuse_total` | counter | |
| `system_events_total` | counter | `type`, `severity` |
| `scheduler_leader` | gauge | |

Redis and PostgreSQL are covered by `redis_exporter` and `postgres_exporter` (self-hosted, outside the app).

## 6. Tracing

OpenTelemetry SDK, OTLP to the collector. One server span per request (route template as the name), child spans for each database call (GORM plugin), each Redis call, each outbound Midtrans and SMTP call, and each Asynq task (the trace context travels in the task headers and the outbox payload `traceparent`, so an email sent later links back to the request that caused it). Sampling: parent-based, 100% in development, 10% in production, with errors always kept. Span attributes never include personal data.

## 7. System event catalogue (`system_events.type`)

| Type | Severity | When |
|---|---|---|
| `LOGIN_FAILURES_SPIKE`, `RATE_LIMIT_LOCKOUT` | WARN | See `05-auth.md` |
| `REFRESH_REUSE_DETECTED` | ERROR | Rotated refresh token reused after the grace window |
| `PASSWORD_RESET_REQUESTED`, `PASSWORD_RESET_COMPLETED` | INFO | |
| `USER_SUSPENDED`, `USER_REACTIVATED` | INFO | Also in `audit_log` |
| `WEBHOOK_RECEIVED` | INFO | With outcome in `details` |
| `WEBHOOK_SIGNATURE_INVALID`, `WEBHOOK_UNKNOWN_ORDER` | WARN | |
| `PAYMENT_AMOUNT_MISMATCH` | ERROR | |
| `PAYMENT_LATE` | WARN | Payment after hold expiry [D-041] |
| `RECONCILIATION_FIXED` | WARN | Reconciliation changed a payment the webhook had missed |
| `MIDTRANS_REFUND_NOTIFICATION` | INFO | A refund notification was received (no state change) |
| `LEDGER_INVARIANT_BROKEN` | ERROR | |
| `HOLD_EXPIRED` | INFO | One event per sweep batch, with the count |
| `BOOKING_CONFLICT` | INFO | A 409 `SLOT_UNAVAILABLE` (count only, no personal data) |
| `JOB_DEAD_LETTER` | ERROR | Asynq retries exhausted |
| `OUTBOX_STUCK` | ERROR | Pending more than 5 minutes |
| `EMAIL_FAILED` | ERROR | Permanent failure |
| `EMAIL_QUOTA_HIGH` | WARN | Over 400 messages in 24 hours |
| `MIGRATION_APPLIED` | INFO | |
| `SCHEDULER_LOOP_FAILED` | ERROR | A loop iteration failed |
| `SYSTEM_EVENTS_PURGED` | INFO | Purge job result |

Events that describe a business change are written in that change's transaction. Failure events are best-effort and never fail a user request.

## 8. Alerts (Prometheus rules, delivered as files under `deploy/observability/`)

| Alert | Condition | Severity |
|---|---|---|
| API availability | error ratio above 0.5% over 30 min (monthly target 99.5%) | page |
| API latency | p95 above 300 ms for 15 min per route group | warn |
| Webhook failures | `invalid_signature` or `error` outcomes above a small threshold in 10 min | warn |
| Late payments | `payments_needs_review` above 0 for more than 1 hour | warn |
| Pending refunds | oldest pending refund older than 3 days | warn (business) |
| Ledger invariant | `ledger_invariant_ok == 0` | page |
| Outbox | oldest pending older than 5 min | page |
| Queue | oldest task age above 5 min, or archived tasks increasing | warn |
| Email | failure rate above 5% in 1 hour, or quota above 400 | warn |
| Scheduler | no leader for 2 min | page |
| Database | pool saturation, replication or WAL archive lag | page |
| Redis | memory above 70%, AOF errors | warn |
| Refresh reuse | any `refresh_reuse_total` increase | warn (security) |

Alert routing (Alertmanager receivers) is operator configuration and is not part of the application.

## 9. Health

`/healthz`: always 200 while the process runs. `/readyz`: 200 only when PostgreSQL and Redis answer within 1 second; used for rolling updates and by Kubernetes readiness probes. A startup probe waits for migrations to be at the expected version (the `api` checks `goose` version at start and refuses to serve if the schema is older).
