# ADR 0003: Double booking is prevented by a PostgreSQL exclusion constraint

Status: Accepted (HLA approved 2026-12-20)

## Context
The legacy system checked then inserted with no constraint (assessment C1).

## Decision
A `court_claims` table with `EXCLUDE USING gist (court_id WITH =, during WITH &&)`, shared by bookings and maintenance blocks. Violation maps to HTTP 409. Expired holds are released by the sweeper and by the booking transaction.

## Alternatives considered
Application locks or serializable retries alone; Redis locks.

## Consequences
Correct under concurrency regardless of application code. Needs `btree_gist` and SQL migrations (ADR 0009). HLA 6.1.
