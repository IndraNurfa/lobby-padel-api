# ADR 0010: Three separate records: audit_log, system_events, telemetry

Status: Accepted (HLA approved 2026-12-20)

## Context
Telemetry expires and is sampled, but some events must stay queryable with the business data.

## Decision
`audit_log` (admin actions) is kept forever. `system_events` holds a fixed catalogue of important operational and security events and is purged after 180 days. OpenTelemetry, Loki, Tempo and Prometheus are self-hosted outside the app compose.

## Alternatives considered
Everything in Loki only; one combined table.

## Consequences
The purge job is the only scheduled deletion. No secrets or raw PII in event details. HLA 14, D-035.
