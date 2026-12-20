# Phase 4: Low-Level Design (LLD)

Status: **approved by the user on 2026-12-20** (D-045), including R1 (75-minute lead time) and English UI with Indonesian addable later. Approval does not authorize implementation. The roadmap (Phase 5) comes next and needs its own approval.

Inputs: the approved HLA (`../03-high-level-architecture.md`, D-043), the requirements (`../02-requirements-specification.md`), ADRs 0001 to 0012, and decisions D-001 to D-044.

Labels: **[Confirmed]** decided by you. **[Verified]** checked against documentation. **[Proposal]** my design choice, covered by the HLA approval unless it appears in section "Changes to the HLA and spec" below. **[To verify]** needs a sandbox check during implementation.

## Documents

| File | Content |
|---|---|
| [01-backend.md](01-backend.md) | Repository layout, module boundaries and dependency rules, transactions, time handling, configuration reference |
| [02-database.md](02-database.md) | ERD, every table, constraints, indexes, database roles, analytics queries |
| [03-flows.md](03-flows.md) | State machines (booking, payment, refund, user), booking, payment, webhook, cancellation, reconciliation and refund flows with sequence diagrams |
| [04-api.md](04-api.md) | Endpoint catalogue, schemas, validation, errors, pagination, rate limits |
| [05-auth.md](05-auth.md) | Login, tokens, per-request check, refresh and reuse handling, email tokens, Next.js integration, admin creation |
| [06-jobs-redis-email.md](06-jobs-redis-email.md) | Outbox, Asynq tasks, scheduler, Redis keys, email templates |
| [07-frontend.md](07-frontend.md) | Routes, structure, data layer, payment UI, performance budgets |
| [08-security-observability.md](08-security-observability.md) | PII classification, encryption, headers, logging, metrics, alerts, event catalogue |
| [09-testing-migration.md](09-testing-migration.md) | Test design, migration plan, seed data, coverage of the assessment findings |

## Changes to the HLA and spec (please review)

Small refinements the detailed design needed. They keep the HLA's intent.

| # | Change | Why |
|---|---|---|
| L1 | `court_prices` is dropped. The price lives in `court_types.hourly_price`. Changes are recorded in `audit_log` with old and new values, and every booking keeps its own snapshot. | A price history table adds a join to every price lookup for no requirement. |
| L2 | A `refresh_tokens` table holds the refresh-token history (one row per issued token). The session id (`sid`) is the family. `sessions.family_id` is dropped. | Reuse detection needs old tokens to be remembered. |
| L3 | The `payments` row and the Snap transaction are created by a separate call (`POST /v1/bookings/{id}/payment`) after the booking transaction commits. | No external call inside a database transaction. A Midtrans outage then never blocks holding a slot, and the call is idempotent and retryable. |
| L4 | Emails that carry a secret link (verify, reset) are enqueued directly to Asynq, not through the outbox. All other emails use the outbox. | The raw token must never be written to a PostgreSQL table, and the token already lives only in Redis. |
| L5 | `ledger_entries` has two signed columns, `cash_delta` and `refund_liability_delta`, instead of one signed amount. | Cash received and refunds owed are different things. Two columns make cash flow and outstanding refunds each a simple sum. |
| L6 | `idempotency_keys` is a PostgreSQL table, not Redis. | Idempotency is correctness-critical. Redis stays off the correctness path. |
| L7 | The scheduler takes a PostgreSQL advisory lock, so it is safe even if two replicas start. | One replica is a deployment setting, the lock makes it a guarantee. |
| L8 | The one-off entry point for `create-admin` is a general `cli` command, which also runs `seed`. | One small binary entry point instead of several. |
| L9 | A new email template `already_registered` is sent when someone registers with an existing email. | Registration must not reveal which emails have accounts (fixes M2). Adds one trigger to the list in the requirements (marked as an LLD proposal there). |
| L10 | The hold window is bounded between 15 minutes and 72 hours in the admin settings (default 24 hours). | A bound is needed to avoid nonsense values. 72 hours is my choice. |
| L11 | A settlement for a payment already in a final non-paid state is recorded and flagged as a late payment (`PAYMENT_NOT_PENDING`). | Money that arrived must never be dropped silently. Extends D-041, consistent with its alert-only rule. |
| **R1** | **Online bookings require the start time to be at least 75 minutes away (HLA/FR-B3a said 60).** | The hold must end 60 minutes before the start and last at least 15 minutes to be useful. At exactly 60 minutes the hold would be zero. **This changes a rule you approved, so I need your OK.** |

## Questions for you

1. **R1** above: accept 75 minutes?
2. **Language:** should the web UI and the emails be in English, Indonesian, or English with Indonesian ready to add later? (No document decided this yet.)

## Requirement coverage check

Every functional requirement group in the specification has a design home in this LLD. Nothing in the LLD lacks a requirement or decision behind it.

| Requirements | Designed in |
|---|---|
| FR-A1 to FR-A8 (accounts, sessions, status) | `05-auth.md`, `02-database.md` (users, sessions, refresh_tokens), `04-api.md` section 2.2 |
| FR-C1 to FR-C6 (courts, prices, hours, blocks) | `02-database.md` 2.1, `03-flows.md` 3.9 and 3.10, `04-api.md` 2.5 |
| FR-B1 to FR-B9 (availability, booking, holds, walk-in, history) | `03-flows.md` 1.1 and 3.1 and 3.8, `02-database.md` 2.3 and 5, `01-backend.md` 4 |
| FR-P1 to FR-P10 (payment, webhook, reconciliation, history, late payment) | `03-flows.md` 1.2, 2, 3.2, 3.3, 3.6, `02-database.md` 2.4 |
| FR-R1 to FR-R8 (cancellation, refunds, ledger) | `03-flows.md` 1.3, 3.4, 3.7, `02-database.md` 2.4 |
| Notifications and templates | `06-jobs-redis-email.md` section 5 |
| Admin dashboard, analytics, audit, system events | `04-api.md` 2.5, `02-database.md` 5 and 2.6, `07-frontend.md`, `08-security-observability.md` |
| Non-functional (availability, latency, RPO and RTO) | `08-security-observability.md` 8, `09-testing-migration.md` (load tests, restore drill) |
| Security requirements | `05-auth.md`, `08-security-observability.md`, `04-api.md` 5 |
| Operational requirements (logs, health, migrations, environments, runbooks) | `01-backend.md` 7 and 8, `08-security-observability.md`, `09-testing-migration.md` 5 and 7 |
| Seed and test data | `09-testing-migration.md` 6 |

Items still **[To verify]** in the sandbox during implementation: Midtrans `enabled_payments` identifiers, per-method minimum and maximum expiry, order id character rules, whether any enabled method needs `customer_details`, and the Argon2id timing on the target host.
