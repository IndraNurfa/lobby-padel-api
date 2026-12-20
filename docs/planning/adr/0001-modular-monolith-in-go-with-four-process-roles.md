# ADR 0001: Modular monolith in Go with four process roles

Status: Accepted (HLA approved 2026-12-20)

## Context
The system is one venue with one booking and payment path that must stay transactional.

## Decision
One image runs as `api`, `worker`, `scheduler`, `migrate` (plus a one-off `create-admin`). Modules do not read each other's tables.

## Alternatives considered
Microservices (no independent scaling need, adds distributed transactions).

## Consequences
Simple to run and test; one codebase. Module boundaries must be enforced by review and lint. HLA 5.
