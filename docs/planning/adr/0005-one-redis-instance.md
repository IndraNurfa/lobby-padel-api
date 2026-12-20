# ADR 0005: One Redis instance, noeviction, no application cache at first

Status: Accepted (HLA approved 2026-12-20)

## Context
The legacy stale-cache bugs (H5, M1) came from caching availability and prices.

## Decision
Redis holds the Asynq queue, rate-limit counters and short-lived email tokens only. AOF everysec, `noeviction`.

## Alternatives considered
A second Redis for caching; caching availability.

## Consequences
A cache is added only after a load test shows a need. Redis down means jobs and email links wait, sessions still work. HLA 7.
