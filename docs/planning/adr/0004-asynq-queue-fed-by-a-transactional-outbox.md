# ADR 0004: Asynq queue fed by a transactional outbox

Status: Accepted (HLA approved 2026-12-20)

## Context
Emails and payment follow-ups must not be lost if a process crashes after commit.

## Decision
Write an `outbox_events` row in the same transaction; a relay enqueues Asynq tasks with the event id as task id; handlers are idempotent.

## Alternatives considered
River (PostgreSQL queue, a valid alternative); direct enqueue after commit; Kafka.

## Consequences
Asynq is pre-1.0 with public stuck-task reports, mitigated by timeouts, idempotency, alerts and reconciliation. River is the documented fallback. HLA 8.
