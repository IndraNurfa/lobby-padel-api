# 09. Testing design, migration plan and seed data

## 1. Principles

Tests protect critical business behavior, not a coverage percentage. The first tests written are the ones for the invariants the assessment found broken: booking concurrency, timezone, price snapshot, authorization, state transitions. Time is injected (`clock`), Midtrans and SMTP are faked behind their ports, and randomness for tokens is injectable.

## 2. Test environments (no extra infrastructure)

- **Unit tests:** pure Go, no network. State machines, calendar, price math, validation, signature check, template rendering.
- **Integration tests (backend):** run against an **externally provided** PostgreSQL and Redis, given by `TEST_DATABASE_URL` and `TEST_REDIS_URL`. Each test run creates a unique database (or schema) and removes it afterwards, so tests are isolated and parallel-safe. This respects the rule that PostgreSQL and Redis live outside the application compose file. In GitHub Actions, throwaway service containers provide the same two services (HLA 15).
- **Fakes:** an `httptest` server imitates Midtrans (create transaction, status, cancel) and can send signed notifications. A fake `Mailer` records messages.
- **Frontend:** Vitest and Testing Library for components. Playwright for end-to-end against a running backend plus the fake Midtrans.

## 3. Critical test cases

### Booking and concurrency
| Test | Expectation |
|---|---|
| 20 goroutines book the same court and hour | exactly one `201`, the rest `409 SLOT_UNAVAILABLE`, exactly one claim row |
| Overlapping ranges: 18:00 to 20:00 against 19:00 to 21:00 | second is rejected |
| Adjacent ranges 18:00 to 19:00 and 19:00 to 20:00 | both succeed (half-open ranges) |
| A block and a booking on the same hour | whichever is second fails, in both orders |
| Expired hold left in place | a new booking for the same slot succeeds and the old booking becomes `EXPIRED` |
| Availability ignores expired holds | slot shown as available after `expires_at` |
| Two simultaneous holds by one player at the limit | at most 2 unpaid holds exist |
| Idempotency: same key and body twice | one booking, same response. Same key, different body: `422`. Concurrent duplicate: `409` or the same result |
| Hold expiry `min(now + window, start - 1 h)` | table test including a start 75 minutes away |
| Lead time, 30-day horizon, closed hours, past start, midnight, weekend hours | each returns its specific error |
| Hours changed after a booking exists | existing booking untouched |
| Price changed after a booking | booking keeps its snapshot, new bookings use the new price |

### Payment and webhook
| Test | Expectation |
|---|---|
| Valid settlement | payment `PAID`, booking `CONFIRMED`, ledger `PAYMENT_RECEIVED`, one confirmation email delivery |
| Same notification twice, and concurrently | one state change, one email (unique `event_key`, row lock) |
| Wrong signature, wrong amount, unknown order | rejected as specified, events recorded |
| `pending` after `settlement` (out of order) | ignored |
| Settlement after hold expiry, after admin cancellation, with a different amount, or for a payment already `EXPIRED` or `FAILED` | payment `PAID`, `is_late`, `NEEDS_REVIEW`, booking untouched, `PAYMENT_LATE` event, `payment_late` email |
| Admin review `REFUND_OWED` and `NO_REFUND`, twice | refund and ledger created once, second call `409` |
| Reconciliation repairs a missed webhook | same final state as the webhook path |
| Midtrans `404` for a never-used order | stays `PENDING`, `EXPIRED` after the deadline plus 1 hour |
| Snap request carries `start_time` and the right duration | asserted on the fake Midtrans |

### Cancellation, refund, ledger
| Test | Expectation |
|---|---|
| Player cancels at 24h 01m and at 23h 59m before start | `REFUND_PENDING` and `NOT_ELIGIBLE` respectively |
| Admin cancels | always `REFUND_PENDING` for the full amount |
| Walk-in cancel attempt (player and admin) | `409 BOOKING_NOT_CANCELLABLE` |
| Cancel after start | `409 BOOKING_STARTED` |
| Mark refunded without a reference | rejected. Twice: `409` |
| Ledger invariants | `SUM(refund_liability_delta)` equals the sum of pending refunds after every scenario. Cash sum matches the payments and refunds paid |
| Append-only | `UPDATE` and `DELETE` on `ledger_entries`, `audit_log`, `payment_history`, `booking_history` fail, even as the app role |

### Auth and sessions
| Test | Expectation |
|---|---|
| Revoked session | the very next request returns `401`, even though the JWT is still valid |
| Token with a valid signature but different value than stored | `401` |
| Old access token after a refresh | `401` |
| Refresh reuse after the grace window | session revoked, event recorded. Inside 10 seconds: `409`, nothing revoked |
| Suspend a user | sessions revoked at once, login refused, existing bookings intact |
| Pending user | can reach only the limited endpoints, cannot book |
| Role claim tampered or stale | ignored, the database role wins |
| Login timing and messages | identical for unknown email and wrong password |
| Rate limits and Redis down | login refused with `503`, reads work |
| Reset password | revokes all sessions, token single-use, new request invalidates the old token |
| Missing secrets at startup | the process refuses to start |

### Other
| Area | Test |
|---|---|
| Time | calendar table tests (weekday or weekend, the closing hour, +07:00 round trip, the instant 17:00 UTC is 00:00 local) |
| Crypto | phone encryption round trip, wrong key id, tampered ciphertext, AAD mismatch |
| Logging | redaction test, no sensitive keys appear |
| Templates | every template renders HTML and text with sample data |
| Outbox | crash between commit and enqueue is recovered, duplicate enqueue is harmless |
| Scheduler | two instances, only one runs loops (advisory lock) |
| Contract | the running API is validated against `openapi.yaml` (request and response validation in tests), and a Schemathesis run in CI in a separate job. Generated code is checked for drift |
| Migrations | applying all migrations from empty to latest, then a schema-compare test that the exclusion constraint, checks and grants exist |
| Authorization | a table test calling every endpoint with each role and with another user's resource ids |

### Load tests (k6, against a non-production environment)
Scenarios: read-heavy availability browsing, booking contention on a few popular slots (verifies the exclusion constraint under load with no `5xx`), and mixed traffic. Pass criteria: p95 under 300 ms for reads (D-021), zero double bookings, error rate under 0.5%, no database pool exhaustion. Results are written to the repository as a report.

## 4. Coverage of the legacy assessment

Every assessment finding is mapped in HLA section 23.1. The tests above cover C1 (concurrency tests), C2 (calendar tests), H1 (authorization table), H2 (startup test), H3 (rate-limit tests), H4 (cancellation tests), H5 and M1 (price snapshot and no cache), H6 to H8 (auth tests), M2 (timing and messages), M4 (request id test), M5 and M6 (state machine and expiry tests), M7 (validation tests), M8 to M9 (pagination and migration tests), M11 (money tests).

## 5. Migration plan

- Tool: goose, SQL files in `db/migrations`, named `NNNN_description.sql`, forward-only in staging and production (a `-- +goose Down` section is written for development). The `migrate` role is the only one allowed to run DDL (ADR 0009). The `api` refuses to start when the schema version is behind.
- Execution: a one-off `migrate` run before deploying new application versions. In Kubernetes it is a Helm pre-upgrade hook Job (design only). It is never run from application pods.
- Compatibility: expand then contract. A migration that removes or renames a column ships only after the code stopped using it (two releases).
- Planned migration order:

| No. | Content |
|---|---|
| 0001 | extensions (`btree_gist`, `citext`), roles and default privileges |
| 0002 | `venues`, `venue_hours`, `court_types`, `courts` |
| 0003 | `users`, `sessions`, `refresh_tokens` |
| 0004 | `bookings`, `court_blocks`, `court_claims` (exclusion constraint), `booking_history` |
| 0005 | `payments`, `payment_history`, `payment_events` |
| 0006 | `refunds`, `ledger_entries` |
| 0007 | `email_deliveries`, `outbox_events`, `idempotency_keys` |
| 0008 | `audit_log`, `system_events` |
| 0009 | append-only triggers and grants (revoke `UPDATE` and `DELETE`) |
| 0010 | analytics views |

- Rollback strategy: take a database snapshot or rely on point-in-time recovery before a risky migration. Application rollback relies on expand and contract compatibility rather than down-migrations.
- Backup and restore: point-in-time recovery with WAL archiving is the operator's responsibility (RPO 15 minutes, RTO 4 hours [D-021]). The repository documents the procedure and a restore drill in a runbook.

## 6. Seed data

| Profile | Content | Where |
|---|---|---|
| `init` | The venue record (name, `Asia/Jakarta`, default settings), default hours (weekday 07:00 to 22:00, weekend 07:00 to 23:00), court types Outdoor (250,000) and Indoor (350,000), four courts | all environments, idempotent, no users |
| `dev` | `init` plus a dev admin and a dev player with documented passwords (printed in the dev README only), sample bookings in several states, a late payment sample | local development only, refuses to run when `APP_ENV` is `staging` or `production` |
| Test fixtures | built per test with helpers | test code only |

Seed prices and hours are illustrative and admin-editable (D-028).

## 7. Documentation deliverables derived from this design

README per repository, architecture overview with the C4 diagrams from the HLA, the ERD and sequence diagrams from this LLD, the environment variable reference (section 7 of `01-backend.md` and the frontend list), the API reference (generated from `openapi.yaml`), runbooks (webhook failures, stuck holds, late payments, queue backlog, email failures, Redis outage, restore drill), the ADRs, and a known-limitations page (no automatic refunds, Midtrans sandbox only, single venue, manual late-payment handling).
