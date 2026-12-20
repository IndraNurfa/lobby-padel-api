# Architecture Decision Records

Status of all records: **Accepted** with the approval of the HLA on 2026-12-20. Full context is in `../decision-log.md` and `../03-high-level-architecture.md`.

| ADR | Title |
|---|---|
| [0001](0001-modular-monolith-in-go-with-four-process-roles.md) | Modular monolith in Go with four process roles |
| [0002](0002-gin-as-the-http-framework.md) | Gin as the HTTP framework |
| [0003](0003-double-booking-is-prevented-by-a-postgresql-exclus.md) | Double booking is prevented by a PostgreSQL exclusion constraint |
| [0004](0004-asynq-queue-fed-by-a-transactional-outbox.md) | Asynq queue fed by a transactional outbox |
| [0005](0005-one-redis-instance.md) | One Redis instance, noeviction, no application cache at first |
| [0006](0006-backend-authoritative-auth.md) | Backend-authoritative auth; NextAuth only carries the session; every request checked against the sessions table |
| [0007](0007-midtrans-snap-with-signed-webhooks.md) | Midtrans Snap with signed webhooks, reconciliation, and alert-only late payments |
| [0008](0008-contract-first-openapi-with-generated-server-and-c.md) | Contract-first OpenAPI with generated server and client types |
| [0009](0009-sql-migrations-with-goose.md) | SQL migrations with goose, run by a one-off job |
| [0010](0010-audit-log-system-events-telemetry.md) | Three separate records: audit_log, system_events, telemetry |
| [0011](0011-append-only-payment-history-and-financial-ledger.md) | Append-only payment history and financial ledger |
| [0012](0012-deferred-mongodb-and-payload-encryption.md) | Deferred technologies: MongoDB and application-layer payload encryption |
