# Phase 3: High-Level Architecture (HLA)

Status: **approved by the user on 2026-12-20** (D-043). ADRs are in `adr/`. Approval does not authorize implementation.
Inputs: `02-requirements-specification.md` and `decision-log.md` (D-001 to D-043). Last consistency audit: 2026-12-20 (see section 23).

Labels: **[Confirmed]** decided by the user. **[Verified]** checked against documentation or a public source during this phase. **[Recommendation]** my proposal, needs approval. **[To verify in LLD]** I could not confirm it yet.

## 1. Summary of the recommendation

| Area | Recommendation |
|---|---|
| Shape | Modular monolith in Go, delivered as one image that runs in four roles: `api`, `worker`, `scheduler`, `migrate`. No microservices. |
| HTTP framework | Gin |
| Database | PostgreSQL. Overlap prevention by an **exclusion constraint** on a reservation table. SQL migrations run by a one-off job. GORM for ordinary reads and writes only. |
| Redis | One instance, `noeviction`, AOF on. Used for the Asynq queue and rate limiting. Session validity is checked in PostgreSQL, not Redis. **No application cache at first.** |
| Async work | Asynq, fed from a PostgreSQL **transactional outbox** |
| Payments | Midtrans **Snap**, signed webhooks, a status-API reconciliation job, manual refund tracking |
| Auth | The backend is the only authority. NextAuth is kept as a server-side session carrier only. Tokens never reach browser JavaScript. |
| API | REST, contract-first OpenAPI, generated server and client types, `problem+json` errors |
| Frontend | Next.js App Router. Server-side data access through a thin backend-for-frontend layer. Rebuild the data and auth layers; port the visual design. |
| Data stores | PostgreSQL is the only database in the first release. MongoDB is a documented possible later addition if a concrete need appears [D-042, section 22]. |
| Observability | OpenTelemetry in the app. Self-hosted Prometheus, Loki, Tempo, Grafana and Alertmanager, kept outside the application compose file. |
| Platform | One Docker image per repo. Helm charts and manifests validated in CI. No cluster deployment. |

Not recommended: Kafka, gRPC, Consul, a service mesh, an application cache for availability, a separate analytics store, a separate error-tracking server, MongoDB in the first release (possible later, section 22).

## 2. Context and constraints

Single venue, tenant-ready [Confirmed D-009]; GMT+7, IDR [D-008]; Midtrans sandbox only [D-007]; 24-hour configurable hold [D-027]; manual refunds, recorded in the system [D-022, D-024]; two fixed roles; admins not created through the API [D-030]; PostgreSQL, Redis and observability outside the application's compose [master prompt]. Targets: 99.5% availability, p95 under 300 ms, RPO 15 min, RTO 4 h [D-021].

The assessment showed three failure classes the design must remove: invariants enforced only in application code (C1), time handling by string parsing (C2), and per-process state that breaks correctness under more than one instance (H5, H6, M1).

## 3. System context (C4 level 1)

```mermaid
flowchart LR
  player([Player])
  admin([Admin])
  sys[Lobby Padel<br/>booking and payment system]
  midtrans[(Midtrans<br/>sandbox)]
  smtp[(Google SMTP)]
  obs[(Self-hosted<br/>observability)]
  player -->|check availability, book, pay| sys
  admin -->|manage courts, bookings, refunds| sys
  sys -->|create payment, query status| midtrans
  midtrans -->|signed webhooks| sys
  sys -->|transactional email| smtp
  sys -.->|logs, metrics, traces| obs
```

## 4. Containers (C4 level 2)

```mermaid
flowchart TB
  browser([Browser])
  subgraph web[lobby-padel-web]
    next[Next.js server<br/>pages, NextAuth session, API proxy]
  end
  subgraph api_repo[lobby-padel-api - one image, four roles]
    api[api<br/>REST /v1, webhook]
    worker[worker<br/>Asynq handlers]
    sched[scheduler<br/>periodic jobs]
    mig[migrate<br/>one-off job]
  end
  pg[(PostgreSQL)]
  redis[(Redis)]
  mid[(Midtrans)]
  smtp[(Google SMTP)]
  browser -->|same-origin cookie| next
  next -->|Bearer access token, server side only| api
  api --> pg
  api --> redis
  worker --> pg
  worker --> redis
  worker --> smtp
  worker --> mid
  sched --> redis
  mig --> pg
  api -->|create transaction| mid
  mid -->|webhook| api
```

The browser never calls the API directly. This makes CORS unnecessary for the browser, removes tokens from client JavaScript and gives one place for CSRF defence. Public pages that only read availability still go through the Next.js server.

## 5. Backend architecture

### 5.1 Style
Modular monolith with explicit module boundaries and ports to the outside world. Each module exposes a small service interface. Modules do not read each other's tables.

| Module | Responsibility |
|---|---|
| `identity` | Registration, verification, login, password reset, sessions, tokens, roles, user status and suspension |
| `venue` | Venue settings (including the hold window), weekday/weekend hours, court types, courts, prices, maintenance blocks |
| `booking` | Availability, holds, booking state machine, walk-ins, cancellation rules |
| `payment` | Midtrans client, payment attempts (online and offline), payment history, webhook ingestion, reconciliation |
| `refund` | Manual refund records and resolution, and the financial ledger with cash-flow reporting |
| `notification` | Email templates, sending jobs and delivery records |
| `analytics` | Read-only reporting queries |
| `audit` | Append-only audit log (admin actions) and system event log (important operational and security events) |
| `platform` | Config, logging, tracing, HTTP middleware, DB and Redis wiring, outbox relay |

Ports and adapters apply to the integrations (Midtrans, SMTP, clock) so they can be faked in tests. They are not applied to every layer by habit. This is the opposite of the old interface-per-class pattern [assessment, debt table].

### 5.2 Process roles from one image
`api` serves HTTP. `worker` runs queue handlers. `scheduler` enqueues periodic jobs (hold expiry sweep, payment reconciliation, 24-hour reminders, outbox relay), as one replica so jobs are not duplicated. `migrate` applies SQL migrations and exits. A fifth one-off entry point, `create-admin`, creates the first admin account from the command line (password supplied through an environment variable or prompt, never through the API) [Recommendation, D-030, section 21 item 12]. Rationale: independent scaling and failure isolation without a second codebase.

### 5.3 Framework: Gin vs Echo [Recommendation: Gin]
Both are mature and actively released [Verified from GitHub: Gin v1.12.0, last push 2026-12-19; Echo v5.5.0 published 2026-12-12].

| | Gin | Echo |
|---|---|---|
| Ecosystem and recognition | Largest | Smaller, healthy |
| Error handling | Handlers return nothing, errors set by middleware | Handlers return `error`, centralized handler is natural |
| OpenAPI generator (`oapi-codegen`) | Supported | Supported |
| OpenTelemetry middleware | Available | Available |
| Risk | Slightly more error-handling boilerplate | Echo v5 is a recent major version, so some tutorials are for v4 |

The choice is low stakes because the HTTP layer is thin and generated from the contract. I recommend Gin for ecosystem and recognizability.

### 5.4 Persistence approach
GORM for ordinary reads and writes inside repository packages. GORM structs stay inside repositories and are mapped to domain types, so ORM tags never leak into business logic. **Schema is owned by SQL migrations, not GORM `AutoMigrate`**, because `AutoMigrate` cannot express exclusion constraints, partial indexes or check constraints reliably. Raw SQL or GORM `Clauses` is used where correctness needs it (locking, `SKIP LOCKED`, constraint-violation handling). Migration tool: goose (SQL files) [Recommendation]; alternatives golang-migrate or Atlas. Migrations run only through the `migrate` role, never at app start.

## 6. Database architecture

### 6.1 Preventing double booking [Recommendation]
Fixes assessment C1. The rule lives in PostgreSQL:

```sql
CREATE EXTENSION IF NOT EXISTS btree_gist;
-- one row per active claim on a court (booking hold, confirmed booking, or maintenance block)
EXCLUDE USING gist (court_id WITH =, during WITH &&)
```

PostgreSQL exclusion constraints with `btree_gist` reject two rows for the same resource whose time ranges overlap [Verified: PostgreSQL documentation pattern, as described in the range-type and constraint docs].

Design details:
- A separate **`court_claims`** table holds the constraint, with `kind` (`BOOKING` or `BLOCK`) and a reference to the owning booking or block. One table means bookings and maintenance blocks exclude each other, which two tables with separate constraints could not do. Releasing a hold, cancelling or expiring deletes the claim row. History is kept in the booking tables.
- `during` is a `tstzrange` over whole hours, `[start, end)`, with a check that start and end fall on the hour.
- A constraint cannot use `now()`. An expired hold therefore keeps its claim until released. Expired holds are released by the sweeper job **and** by the booking transaction itself, which deletes expired claims overlapping the requested range before inserting. Availability queries ignore expired holds. A leftover expired hold can never block a new booking.
- A violation (`SQLSTATE 23P01`) becomes a `409 Conflict` for the client. No explicit locking is needed for this rule.
- Multi-hour bookings are one range, so they are atomic.

### 6.2 Time
`timestamptz` columns, database and session timezone `Asia/Jakarta`, ISO 8601 with `+07:00` in the API [Confirmed D-008]. Opening hours are stored as local times of day per weekday/weekend. The booking transaction validates a requested range against the venue hours using one tested time library function, never string parsing.

### 6.3 Main tables (detail in the LLD)
`venues`, `venue_hours`, `court_types` (with the current price; LLD L1 dropped `court_prices`), `courts`, `users` (with a `status` column: pending verification, active, suspended), `sessions` (current access token hash), `refresh_tokens` (refresh token hashes, rotation history; LLD L2), `bookings`, `booking_history`, `court_claims`, `court_blocks`, `payments`, `payment_history` (append-only status changes, shown to players and admins), `payment_events` (raw webhooks, internal only), `refunds`, `ledger_entries` (append-only money movements for audit and cash flow), `email_deliveries` (send records, no bodies), `outbox_events`, `audit_log`, `system_events`.
`payments` has a provider (`MIDTRANS` or `OFFLINE`) so walk-in payments live in the same history and ledger. `venues` holds the settings, including the hold window. Every venue-owned table carries `venue_id` (tenant-ready). Prices are copied onto the booking as an immutable snapshot. Money is integer IDR.

### 6.4 Other database points
- Soft delete only where required. There is no account deletion [D-034], so tables use status columns, not `deleted_at`.
- Indexes follow the queries (availability by court and range, bookings by user and by status and date, outbox by status). The exclusion constraint's GiST index serves the availability query.
- Connection pooling in the app (pgx via GORM). A pooler such as PgBouncer is a later option, not a requirement now.
- Backups: PostgreSQL runs independently of the app, so backup is the operator's responsibility. The design requires point-in-time recovery with WAL archiving to meet RPO 15 min, and a documented, tested restore [D-021].

## 7. Redis architecture

### 7.1 Decision: no application cache at first [Recommendation]
The old bugs M1 and H5 came from caching availability and court prices. For one venue, availability is a small indexed range query that PostgreSQL answers in milliseconds. A cache adds invalidation risk for no measured benefit. Cache only after a load test shows a need, and then only for data with simple invalidation (venue settings, court list).

### 7.2 What Redis is used for
| Use | Why Redis | Data loss impact |
|---|---|---|
| Asynq queue | Job transport | Jobs are recoverable from the PostgreSQL outbox and reconciliation |
| Rate limiting | Counters shared across instances | Resets limits only |
| Email verification and password reset tokens | Key = hash of the token, value = user id and purpose, with a TTL (verify 24 h, reset 1 h). Read and deleted in one atomic step (`GETDEL`), so each link works once. A per-user pointer key holds the latest token so a new request invalidates the older one. No PostgreSQL table [your decision, D-038] | If Redis is down, the link cannot be used and the player requests another. If Redis loses the last second of writes (AOF everysec), the player requests another link |
| ~~Session denylist~~ | Removed: session validity is checked in PostgreSQL on every request | n/a |

### 7.3 Isolation and operation
One Redis instance, `maxmemory-policy noeviction`, AOF with `everysec`, memory alert at 70%, keys namespaced `lp:{env}:{purpose}:`. Queue data must not be evicted, and one instance has one eviction policy. If a real cache is added later and needs eviction, run a **second Redis instance** for it instead of weakening queue durability. This is a decision for you (section 21).

## 8. Background jobs and the outbox

### 8.1 Why an outbox
A booking confirmation must reliably trigger an email even if the process crashes between the database commit and the enqueue. The service writes an `outbox_events` row **in the same transaction** as the state change. A relay (in the scheduler role) reads pending rows with `FOR UPDATE SKIP LOCKED` and enqueues Asynq tasks using the event id as a unique task id, then marks them sent. Handlers are idempotent, so a duplicate enqueue is harmless.

### 8.2 Queue library: Asynq [Recommendation] vs River
| | Asynq | River |
|---|---|---|
| Backend | Redis (matches your preference) | PostgreSQL |
| Retries, backoff, scheduling, archived (dead) tasks | Yes | Yes |
| Transactional enqueue | No, needs the outbox | Yes, built in |
| Maturity [Verified] | v0.26.0 (Feb 2026), pre-1.0, active (last push Nov 2026), 297 open issues | v0.51.x, very active |
| Known concern | Public issues report tasks stuck in the active state (e.g. #907, #1051) | Adds queue load to PostgreSQL |

I recommend Asynq with the outbox, because Redis is your stated direction and the outbox is a recognized pattern worth demonstrating. Mitigation for the stuck-task reports: task timeouts, idempotent handlers, queue-depth and oldest-task-age alerts, and the reconciliation jobs that repair missed state. River would remove the outbox, at the cost of dropping Redis from the queue role. Say so if you prefer it.

### 8.3 Jobs
`send_email` (retry with exponential backoff, then archived), `expire_holds` (every minute), `reconcile_payments` (frequent for open payments), `send_reminders` (hourly scan for bookings starting in about 24 hours, deduplicated by a reminder-sent marker), `relay_outbox`, `cleanup_sessions` (remove long-expired session rows), `purge_system_events` (180 days, itself recorded). Email verification and reset tokens expire on their own in Redis, so they need no cleanup job.

## 9. Authentication architecture

### 9.1 Options considered
| Option | Description | Verdict |
|---|---|---|
| A. Keep legacy shape | NextAuth stores backend tokens and exposes the access token to the browser, the browser calls the API directly | Rejected: token readable by scripts (H7) |
| B. Backend sessions only, no NextAuth | Next.js route handlers manage cookies by hand | Works, but reimplements what NextAuth already does |
| C. **Backend is the authority, NextAuth is a server-side session carrier** | NextAuth verifies credentials by calling the backend, keeps backend tokens inside its encrypted httpOnly cookie, never exposes them to the browser, and a server-side proxy adds the Bearer header | **Recommended** |

### 9.2 Responsibilities in C
- **Backend (only source of truth):** password verification, email verification, token issuance, refresh with rotation, reuse detection, revocation, roles, authorization decisions.
- **NextAuth (Next.js server):** the login form flow, an encrypted httpOnly session cookie that holds the backend tokens, route protection for pages, and a server-side refresh when the access token is near expiry. The session callback exposes only non-sensitive fields (name, role) to the browser, not the access token.
- **Proxy layer in Next.js:** server components and route handlers call the API with the Bearer token. Mutating proxy routes require same-origin requests and a custom header, which together with `SameSite=Lax` cookies gives CSRF protection.
- **Authorization:** always enforced by the backend. Next.js middleware route protection is only a UX convenience.

### 9.3 Tokens and sessions [Recommendation]
- **Every request is checked against server state [Changed at your request].** A valid signature alone is never enough. The JWT is only the carrier of `sub`, `role`, `sid`, `kid`. On every authenticated request the backend looks up the session (`sid`) in PostgreSQL (primary-key lookup, about one millisecond) and requires: session not revoked and not expired, user not suspended (a `PENDING_VERIFICATION` user has limited access, FR-A8), and the role read from the database (the role claim is not trusted). A revoked session therefore stops working on its **next request**, not when the token expires.
- **The token itself must match the table, not only the `sid` [Added at your request].** The `sessions` row stores a protected form of the **current access token** and of the current refresh token. On each request the backend protects the presented token the same way and compares it (constant-time) with the stored value. A token with a valid signature and a valid `sid` but a different value is rejected. Each refresh replaces the stored access-token value, so only the newest access token of a session works and an older stolen one dies at the next refresh.
- **Hashed, not reversibly encrypted [Recommendation, differs from your wording, please confirm].** The protected form is `HMAC-SHA-256(token, server-side pepper)`. We only ever need to check that a presented token matches, never to read a stored one back, so a one-way value gives the same security property. With reversible encryption (for example AES-256-GCM), anyone who obtains the database and the encryption key gets live tokens. With a hash, a database leak alone yields nothing usable. This follows the same rule as passwords. If you have a reason to need the original token back, encryption is possible, and I would then require a key held outside the database with rotation.
- **Fail closed:** if the session lookup cannot be completed, the request is rejected (503), never allowed through on signature alone.
- Access token lifetime: short (proposal 5 minutes) as a second line of defence, so a stolen token is useless quickly even if revocation were missed. Signed with a key set that supports rotation (HS256 with `kid`, the backend being the only verifier).
- Refresh token: opaque random value (not a JWT), stored hashed in `sessions`, **rotated on every use**, with a family id. Reusing an already-rotated token revokes the whole family and records a `system_events` security event.
- **Ways a session gets revoked:** logout, "log out everywhere", password change or reset (all sessions), refresh-token reuse (whole family), an admin suspending a user (all their sessions), and an admin revoking a specific session. Players can list and revoke their own sessions. Admin-initiated revocation goes to `audit_log`.
- **Redis is not on this path.** Per-request checks read PostgreSQL directly, so there is no cache that could keep a revoked token alive and no extra failure mode. Redis is not needed for the denylist anymore. If load ever requires it, a short-lived cache can be added later with explicit invalidation (a separate decision).
- Honest trade-off: this makes the API stateful per request (one indexed query), so JWT no longer gives its usual "no database call" benefit. We keep JWT for the standard format and tooling, and the DB check is what provides the security you asked for.
- Passwords: Argon2id with documented parameters, minimum 8 characters, common-password check. Login responses do not reveal whether an email exists (fixes M2). Rate limits on login, register, verification and reset (fixes H3).
- Secrets: the application refuses to start if required secrets are missing (fixes H2).
- NextAuth version: the legacy app uses v4. Whether to stay on v4 or move to Auth.js v5 is a frontend decision for the LLD **[To verify in LLD]**.

## 10. API architecture

- REST over HTTPS, path-versioned `/v1`. gRPC is not used: there is no internal service boundary that needs it.
- **Contract-first OpenAPI.** The spec is the source of truth. `oapi-codegen` generates server interfaces and types for Gin, and `openapi-typescript` generates the frontend client types. CI fails if the generated code is out of date, which prevents contract drift (assessment section 10).
- Errors use RFC 9457 `application/problem+json` with a stable error code field. Success bodies are plain resources (no `{message, data}` wrapper).
- `Idempotency-Key` header on booking creation. Pagination returns items plus a total or next cursor. Request ID on every response, propagated to logs, traces and jobs (fixes M4).
- Webhook endpoint: `POST /v1/payments/midtrans/notification`, public, not versioned for clients, protected by signature verification.
- Swagger UI is served only outside production configuration.

## 11. Payment architecture

### 11.1 Snap vs Core API [Recommendation: Snap]
| | Snap | Core API |
|---|---|---|
| Who renders payment UI | Midtrans hosted popup or redirect | We build per-method UI |
| Payment methods | All enabled methods with one integration | One integration per method |
| Card data on our servers | None | None for redirect flows, more care for card tokenization |
| Custom expiry | Yes: duration plus unit (day, hour, minute), optional start time [Verified] | Per-method |
| Effort | Low | High |

Snap fits a single venue and keeps the payment surface small.

### 11.2 Lifecycle
1. The player creates a booking. In one transaction the system inserts the booking (`PENDING_PAYMENT`), the court claim, the price snapshot, a `payments` row with a unique `order_id`, and an outbox event.
**LLD note:** the LLD refines this step. The payment row and the Snap transaction are created by a separate payment-initiation call after the booking transaction commits, never inside it, and the Snap request always carries `start_time` so the Midtrans deadline matches the hold. See `04-lld/03-flows.md`.

2. The API (or the worker, via a job) creates the Snap transaction with `order_id`, `gross_amount` and an expiry equal to the hold's remaining time. The Snap token or redirect URL is stored and returned to the frontend.
3. The player pays at Midtrans. Midtrans sends a notification to the webhook.
4. The webhook handler verifies the signature, stores the raw event idempotently, applies the payment state machine in a transaction, confirms the booking and enqueues the confirmation email through the outbox, then returns `200`.
5. Reconciliation queries Midtrans' status API for open payments and repairs anything the webhook missed.

### 11.3 Webhook handling [Verified]
- Signature: `SHA512(order_id + status_code + gross_amount + SignatureSecretKey)`, compared in constant time with `signature_key`. `gross_amount` is a string such as `"154600.00"`, so it is hashed as received and then parsed against our integer IDR amount. A mismatch of order, amount or currency is rejected and alerted.
- Return `2xx` only after the event is durably stored. Midtrans does not retry on `2xx`, retries `500` once, `503` four times, `400/404` twice and other codes five times. Retries are limited, which is why reconciliation is required and not optional.
- Payment event ordering is not guaranteed and duplicates happen. The state machine ignores stale or repeated transitions, keyed by `(order_id, transaction_status)` plus Midtrans' timestamps.
- Only the backend decides state. The frontend result page reads the backend.
- Sandbox webhooks need a public URL for the API. During development this needs a tunnel or similar, because deployment is out of scope. This is a development-time dependency to plan for.

### 11.4 Edge cases to design in the LLD
Payment succeeds after the hold expired: **no automatic action** [D-041]. The payment is recorded and flagged `LATE_PAYMENT`, a `system_events` WARN and a Prometheus counter raise an alert, an admin "needs review" list shows it, and the player is emailed that the booking was not confirmed. An admin resolves it manually (resolution tools in the LLD). Payment methods whose minimum expiry is longer than the remaining hold **[To verify in LLD]**. Partial or `deny`/`cancel`/`expire` statuses. Amount mismatch.

### 11.5 Payment history and ledger [Added at your request]
Both are written **in the same transaction** as the state change they describe, so they cannot disagree with the payment or refund state.
- `payment_history`: one row per payment status change (from, to, source: webhook, reconciliation, system, admin).
- `ledger_entries`: append-only signed IDR amounts. Types: `PAYMENT_RECEIVED` (webhook settlement), `OFFLINE_PAYMENT_RECORDED` (walk-in), `REFUND_OWED` (refund record created), `REFUND_PAID` (admin marks refunded). Never updated or deleted, corrections are reversing entries. A late payment produces only `PAYMENT_RECEIVED` (flagged late). `REFUND_OWED` is added only when an admin decides to refund.
- The app database role has INSERT and SELECT only on these tables, no UPDATE or DELETE, which makes the append-only rule enforceable and demonstrable.
- Cash flow reports and the CSV export are read-only queries in the `refund` module. Midtrans fees are not modelled.

## 12. Email architecture

Google SMTP over STARTTLS with an App Password (requires 2-Step Verification on the Google account) **[To verify in LLD, including daily sending limits and sender display rules]**. Library: `wneessen/go-mail` (the standard `net/smtp` package is frozen) [Recommendation]. Templates are `html/template` files embedded in the binary: one per trigger (HTML plus plain text) on a shared layout, with tests rendering each one, and each send recorded in `email_deliveries`. A `Mailer` port allows a fake in tests and another provider later. All emails are queue jobs with exponential backoff and an archived state, and failures are visible in metrics. SPF, DKIM and DMARC apply only if a custom domain is used. Sender identity is the Gmail address unless you decide otherwise.

## 13. Frontend architecture

- Next.js App Router, TypeScript, Tailwind, shadcn/ui [Confirmed].
- Server components fetch data on the server through a typed API client generated from the OpenAPI spec. Client components handle interactive parts (slot picker, payment launch, admin tables). This removes the ad hoc client-side fetching and manual in-flight tracking seen in the legacy app.
- Server/client boundary: tokens, secrets and the API base URL stay on the server.
- Admin dashboard uses real analytics endpoints. Placeholder marketing content (fake testimonials, statistics) is removed.
- **Keep, refactor or rebuild [Recommendation: rebuild the data and auth layers, port the visual design].** It is a new repository anyway. I'd reuse the shadcn component set and the visual language of the existing pages, rebuild the data fetching and auth, and rewrite content so it describes only real features. This decision is yours (D-005).
- Testing: component tests, a small set of Playwright end-to-end flows (register, book, pay in sandbox, admin cancel).
- Performance budgets and accessibility practice are defined in the LLD. There is no WCAG target [D-033].

## 14. Observability architecture

### 14.1 In the application
OpenTelemetry SDK for traces and metrics over OTLP. Structured JSON logs (`log/slog`) with `request_id`, `trace_id`, `user_id` (not PII), `booking_id` where relevant. Health endpoints: `/healthz` (liveness, no dependencies), `/readyz` (PostgreSQL and Redis reachable). Business analytics stays in the product database and endpoints, separate from technical metrics.

### 14.1a Important events stored in PostgreSQL [Added at your request]
Telemetry (logs, traces, metrics) is sampled, expires, and lives in a separate system. Some events must survive that and be queryable with SQL next to the business data. They go to a `system_events` table, in addition to OpenTelemetry. There are three distinct records, to avoid mixing purposes:

| Record | Answers | Examples | Retention |
|---|---|---|---|
| `audit_log` | Who did what (admin actions) | Price change, hours change, manual cancel, refund marked refunded, walk-in created | Kept indefinitely. No purge job [your decision] |
| `system_events` | What important thing happened in the system | See list below | Shorter (proposal: 180 days, then purged by a scheduled job) |
| Telemetry (Loki, Tempo, Prometheus) | How the system behaves right now | Request logs, traces, metrics | Per observability config, short |

`system_events` content (a fixed catalogue of event types, not free-form logging):
- **Security:** repeated failed logins for an account, refresh-token reuse detected (family revoked), password reset requested and completed, rate-limit lockouts, webhook signature failures.
- **Payment:** webhook received and its outcome, reconciliation discrepancy found and fixed, payment amount mismatch.
- **Booking:** hold expired, claim conflict (409), booking confirmed or cancelled by system.
- **Jobs:** job moved to dead letter, outbox event stuck beyond threshold, email permanently failed.
- **Platform:** migration applied, scheduler job run failures.

Rules:
- **Severity** `INFO`, `WARN`, `ERROR`, **type**, `occurred_at`, optional `user_id`, `booking_id`, `payment_id`, `request_id`, `trace_id` (to jump to the trace), and a small JSON `details`.
- **No secrets, no tokens, no passwords, no raw emails or phone numbers, no full webhook bodies** in `details` (raw webhooks stay in `payment_events` as already designed).
- **Written in the same transaction** as the business change when the event describes that change (so it cannot be lost or invented). Events about failures that roll back a transaction are written afterwards on a best-effort basis, and failing to write one never fails the user request.
- **Not every log line.** Routine request and debug logs stay in Loki only. This keeps the table small, so no partitioning is needed at first (revisit if volume demands it).
- **Admin visibility:** a read-only, filterable view in the admin dashboard (type, severity, date) and a Prometheus counter per type for alerting. Players never see it.
- Retention purge applies to `system_events` only (180 days, daily scheduler job, itself recorded). `audit_log` is never purged.

### 14.2 Self-hosted stack (independent of the app's compose) [Recommendation]
| Concern | Tool | Note |
|---|---|---|
| Metrics | Prometheus, `postgres_exporter`, `redis_exporter` | Queue metrics from Asynq's metrics or inspector |
| Logs | Loki | Via the OpenTelemetry Collector or a log shipper |
| Traces | Tempo | |
| Dashboards and alerts | Grafana, Alertmanager | Dashboards and alert rules as code |
| Pipeline | OpenTelemetry Collector | Single ingest point |
| Error tracking | **Not added at first** | Errors are visible through logs, traces and alerts. A Sentry-compatible server is heavy to self-host. Add GlitchTip later if needed |

The observability stack is not part of the application's compose file. Its configuration (dashboards, alert rules, collector config) is delivered as files under a `deploy/observability/` directory in the backend repo, because a third repository would need your approval **[Decision for you, section 21]**.

### 14.3 Initial SLIs and alerts
Availability and p95 latency per route group (matching D-021), payment webhook success rate, hold-expiry lag, outbox oldest-pending age, queue depth and oldest task age, email failure rate, pending-refund count older than N days (a business alert), late payments awaiting review (FR-P10), database connections and replication or WAL archive health.

## 15. CI/CD architecture

GitHub Actions in both repositories. Preparation only, no deployment.

| Stage | Backend | Frontend |
|---|---|---|
| Static | `gofmt`, `go vet`, `golangci-lint`, OpenAPI lint, generated-code check | ESLint, TypeScript, Prettier, generated-client check |
| Tests | Unit; integration against PostgreSQL and Redis service containers in CI; concurrency and webhook tests | Component tests; Playwright against a stubbed or sandbox backend |
| Security | `govulncheck`, dependency review, secret scan (gitleaks, important because the repos are public), container image scan (Trivy) | `npm audit` equivalent, secret scan, image scan |
| Build | Docker build (not pushed), Helm lint and manifest validation | Next.js build, Docker build (not pushed) |
| Release | Conventional commits, version tags, release notes generated, image publish to GHCR only in a **manual, approved** stage | Same |

Service containers inside a CI job are acceptable: they are throwaway test dependencies, not the application's runtime infrastructure.
Future release strategies (rolling, blue-green, canary) are documented as evaluation notes only. Consul and service discovery are not needed because Kubernetes DNS already provides it.

## 16. Docker, Kubernetes and environments

### 16.1 Docker
- Backend: multi-stage build, static Go binary, non-root, minimal base image, one image with `api`, `worker`, `scheduler`, `migrate` entry points.
- Frontend: Next.js standalone output, non-root.
- An **application-only** compose file runs `api`, `worker`, `scheduler`, `web` and a `migrate` job against **externally provided** PostgreSQL and Redis through environment variables. It contains no PostgreSQL, Redis or observability services.
- Optional dev tool: a local SMTP catcher such as Mailpit would be an extra container, so it needs your approval (section 21). Without it, development sends real mail through Google SMTP.

### 16.2 Kubernetes target (design only)
| Concern | Design |
|---|---|
| Workloads | Deployments `api` (2+ replicas), `worker`, `scheduler` (1 replica), `web`; a `migrate` Job (Helm pre-upgrade hook) |
| Traffic | Ingress with TLS from cert-manager; the API is exposed only for the Next.js server, the webhook and Swagger when enabled |
| Config and secrets | ConfigMaps and Secrets; a secret manager integration (External Secrets or Sealed Secrets) evaluated, not mandated |
| Probes | `/healthz` liveness, `/readyz` readiness, startup probe for the API |
| Scaling | HPA on `api` and `web` by CPU and request rate; `worker` scaled by queue depth later |
| Safety | PodDisruptionBudgets, rolling updates, graceful shutdown (HTTP server drain, Asynq stop, termination grace period), resource requests and limits, NetworkPolicies (web to api, api and worker to PostgreSQL, Redis and egress to Midtrans and SMTP), minimal ServiceAccounts and RBAC |
| Storage | None in the app (stateless) |
| Packaging | Helm, one chart per repository. Validated in CI by `helm lint` and manifest schema checks. Nothing is deployed |

### 16.3 Environments
Profiles for `dev`, `test`, `staging`, `production`, each with its own database, Redis and Midtrans sandbox settings. Production Midtrans keys are out of scope [D-007]. Seeds follow the three kinds in the specification.

## 17. Security architecture

| Boundary | Control |
|---|---|
| Internet to Next.js | TLS at ingress, security headers, same-origin cookies, `SameSite=Lax`, httpOnly and `Secure` in production |
| Next.js to API | Bearer token on the server only, API not reachable by browsers directly except webhook |
| Midtrans to API | Signature verification, amount and order checks, optional source IP allowlisting (Midtrans publishes its IP ranges), rate limit |
| API to PostgreSQL and Redis | Credentials from secrets, TLS where the operator supports it, least-privilege database roles (the app role cannot run DDL, the migrate role can) |
| Admin actions | Role check on every handler plus audit log |
| Data | PII classified in the LLD. Passwords hashed, tokens hashed, no card data. Field-level encryption only for classified fields (candidate: optional phone numbers, with a key id for rotation). Email and name stay plaintext because login and operations need them. Whether the optional phone numbers justify encryption is a small decision for the LLD |
| Supply chain | Pinned dependencies, vulnerability and secret scanning, minimal non-root images |
| Abuse | Rate limiting, hold cap (2 unpaid per player), booking limits |

## 18. Reliability and scalability approach

- Stateless `api`, so it scales horizontally. PostgreSQL is a single primary. The database, not the app, is the first scaling limit, and for one venue it is far below it. Load tests (k6) with realistic booking contention verify this.
- Timeouts on every outbound call, bounded retries with jitter for Midtrans calls (safe because `order_id` is unique), no retries on non-idempotent operations without a key.
- Failure isolation: email or Midtrans outages do not stop booking reads. Jobs queue and retry. Readiness reflects only dependencies the API cannot work without: PostgreSQL (data and session checks) and Redis (rate limiting, queue, email tokens).
- If Redis is down: authenticated requests still work (sessions are in PostgreSQL), booking still works (the outbox keeps accumulating in PostgreSQL), emails and reconciliation wait, verification and reset links cannot be used until it returns, and rate limiting fails closed on login, register and reset and fails open on reads (to be confirmed in the LLD).
- If PostgreSQL is down: the API rejects authenticated requests (fail closed).
- Disaster recovery: documented backup, point-in-time restore and a restore drill against RPO and RTO.

## 19. Alternatives considered (summary)

| Decision | Chosen | Rejected and why |
|---|---|---|
| System shape | Modular monolith, multiple roles | Microservices: no independent scaling or team need; adds distributed transactions to the booking and payment path |
| Overlap prevention | Exclusion constraint | Application-level locks or serializable retries alone: weaker, easy to bypass, harder to test |
| Hold storage | PostgreSQL claim rows | Redis locks: lost on failure and a second source of truth |
| Async | Asynq plus outbox | Direct enqueue after commit (can lose events); Kafka (unneeded); River (valid alternative, drops Redis from queue role) |
| Cache | None at first | Redis cache of availability: reproduces legacy staleness for no measured gain |
| Payments | Snap | Core API: more work, no benefit here |
| Auth | Backend authority plus NextAuth carrier | Tokens in browser JS; hand-built cookie sessions |
| API style | REST plus OpenAPI | gRPC: no internal service boundary; GraphQL: unneeded |
| Document database | PostgreSQL only at first; MongoDB is a possible later addition if a concrete need appears (section 22) | Adding MongoDB now: a second database to run and back up with no current requirement; `jsonb` covers semi-structured data |
| Schema management | SQL migrations | GORM AutoMigrate: cannot express the core constraints |

## 20. Risks

| Risk | Mitigation |
|---|---|
| Asynq stuck-task reports and pre-1.0 status | Idempotent handlers, timeouts, alerts, reconciliation, River as fallback |
| Sandbox webhooks need a public URL while nothing is deployed | Tunnel in development, documented; reconciliation also covers missed events |
| Long holds block slots | Hold ends 1 hour before start, 2 holds per player, sweeper job |
| Gmail sending limits and policy | Verify in the LLD; the `Mailer` port allows another provider |
| Two repositories drift on the contract | Contract-first spec with generated clients checked in CI |
| Scope: many production-grade items for one developer | Roadmap orders core booking and payment first; Kubernetes, observability dashboards and multi-venue are late milestones |

## 21. Decisions requested from you

1. **Backend framework:** Gin (recommended) or Echo.
2. **Queue:** Asynq with outbox (recommended) or River.
3. **Redis:** one instance with `noeviction` and no application cache at first (recommended), or two instances now.
4. **Payment integration:** Snap (recommended).
5. **Auth architecture:** option C (recommended).
6. **Frontend:** rebuild data and auth layers, port the visual design (recommended).
7. **API workflow:** contract-first OpenAPI with generated code (recommended).
8. **Migrations:** SQL migrations with goose through a one-off job (recommended).
9. **Ops files:** keep deploy and observability configuration under `deploy/` in the backend repo (recommended), or approve a third repository.
10. **Dev email catcher:** approve Mailpit as a dev-only extra container, or send real mail through Google SMTP during development.
11. **Error tracking:** none at first (recommended), or add a self-hosted option now.
12. **First-admin creation [audit]:** a `create-admin` command in the same image, plus a development seed (recommended).
13. **Unverified users [audit]:** limited login access so they can request a new verification email (recommended, FR-A8).

**Added from your feedback:** important events are also stored in PostgreSQL (section 14.1a). Confirmed by you: `audit_log` is kept indefinitely with no purge, and `system_events` is purged after 180 days by the scheduler. You said you trust my recommendations on the other items, which I treat as agreement with the recommended option in each of the 11 decisions.

## 22. Items deferred to the LLD

**Deferred by your decision (later phase, after a successful deployment):** application-layer payload encryption (JWE or ECDH plus AES-GCM envelope) between browser and backend, with a frontend decrypt step and an admin-only manual decrypt endpoint. It is out of scope for the first release. The first release relies on TLS and field-level encryption of sensitive data at rest. The design must not make this addition hard later (for example, keep request and response handling in one place on both sides).

**Possible later addition, not in the first release [D-042]: MongoDB.** It may be added in a later step if a concrete need appears. The first release does not use it, and nothing in the design depends on it. Rules if it is ever added:
- Booking, payment, refund, ledger, session and user data stay in PostgreSQL. They need transactions, the exclusion constraint and append-only guarantees that MongoDB would not give as simply.
- Plausible candidates are high-volume or loosely structured data, for example a long-term store for `system_events` or email delivery records, raw webhook payload archives, or analytics event streams. PostgreSQL `jsonb` already covers semi-structured data at this scale, so a need must be shown first (measured volume or a query PostgreSQL cannot serve well).
- Like PostgreSQL and Redis, it would run independently of the application compose file, and it is an extra infrastructure component, so it needs your approval at that time and an ADR.
- Access goes behind a repository port in the owning module, so other modules do not see which store is used.

Table and column definitions and indexes, whether `COMPLETED` is a stored or derived booking state, the enabled Midtrans payment methods, state machine tables for booking and payment, API schemas, token and session details, Redis key list, job payloads and retry settings, validation rules, error code catalogue, PII classification and encryption decision, degraded modes, Midtrans minimum-expiry and refund-related details, Gmail limits, NextAuth version, frontend structure and performance budgets, test design, and the migration plan.

## 23. Traceability and consistency audit (2026-12-20)

### 23.1 Assessment findings to requirement to design
| Finding | Requirement | Design |
|---|---|---|
| C1 double booking | FR-B5 | 6.1 exclusion constraint on `court_claims` |
| C2 timezone corruption | Rule 1, D-008 | 6.2 `timestamptz`, one tested time function |
| C3 reschedule overlap | Moot: no rescheduling (FR-B6) | Not applicable |
| H1 object-level authorization | Section 2 rules | 9.3 per-request session check, role from the database |
| H2 default secrets | Section 8 | 9.3 refuse to start without secrets |
| H3 rate limiting | Section 8 | 7.2 Redis counters, 9.3 |
| H4 cancellation | FR-R1 to FR-R3 | State machine in the LLD |
| H5 and M1 stale caches | No cache at first | 7.1 |
| H6 revocation across instances | FR-A5 | 9.3 session state in PostgreSQL |
| H7 token exposed to JavaScript | Section 8 | 9.1 and 9.2 option C |
| H8 refresh rotation | FR-A5 | 9.3 rotation and reuse detection |
| M2 email enumeration | Section 8 | 9.3 |
| M3 and M13 error handling | | 10 `problem+json` |
| M4 request id | Section 9 | 10 and 14.1 |
| M5 and M6 state machine, expiring holds | FR-B3, FR-B9 | 6.1, 8.3 `expire_holds`, LLD state machine |
| M7 validation gaps | FR-B2 | 6.2, LLD validation rules |
| M8 pagination | | 10 |
| M9 indexes and actor FK | FR-B9 | 6.4, `booking_history` |
| M10 no venue concept | D-009 | `venue_id` on every venue-owned table |
| M11 money | D-008 | Integer IDR |
| M12 config | Section 9 | 16.3 and environment reference |
| Low: debug flags, role strings | | Fixed roles in code (D-012), no debug in production profile |

### 23.2 Requirement to design (new items)
| Requirement | Design |
|---|---|
| FR-A7, FR-A8 user status | 6.3 `users.status`, 9.3 |
| FR-P8, FR-P9 payment history, provider | 6.3, 11.5 |
| FR-R8 ledger | 6.3, 11.5 |
| Email templates and delivery record | 12 |
| Hold window configurable | `venues` settings, 6.3 |
| System event log (D-035) | 14.1a |
| First admin (D-030) | 5.2 and decision 12 |
| FR-P10 late payments (D-041) | 11.4, 11.5, 14.3 |
| MongoDB as a later option (D-042) | 1, 19, 22 |

### 23.3 Inconsistencies found and corrected in this audit
1. The requirements still said "Redis cache" while the HLA has no application cache. Corrected.
2. The HLA still described a Redis session denylist fallback in the degraded-mode section. Replaced (sessions are in PostgreSQL).
3. The jobs list had `cleanup_tokens`, but email tokens now expire in Redis. Replaced by `cleanup_sessions` and `purge_system_events`.
4. A user in `PENDING_VERIFICATION` could not have passed the "status active" check yet needs to request a new verification email. Resolved with FR-A8 (proposal).
5. The permission matrix, admin dashboard and audit action lists lacked the new capabilities (payments, ledger, system events, user suspension, session revocation, hold window). Added.
6. Walk-in payments had no home in the payment model. `payments` now has a provider column (FR-P9).
7. The ledger, payment history and email deliveries had no owning module or write rule. Added (5.1, 11.5).
8. The first-admin mechanism was carried to Phase 3 but never answered. Proposed (decision 12).
9. A late payment on an expired hold had no defined outcome. Decided by you (D-041): alert, tell the player, no automatic action.
10. Cross-references pointed to "section 17" for decisions. Corrected to section 21.
11. Requirement file numbering and status lines were out of order or stale. Corrected.
