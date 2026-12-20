# ADR 0008: Contract-first OpenAPI with generated server and client types

Status: Accepted (HLA approved 2026-12-20)

## Context
Two repositories can drift on the contract (assessment section 10).

## Decision
The OpenAPI spec is the source of truth; `oapi-codegen` and `openapi-typescript` generate code; CI fails on stale generated code. Errors use RFC 9457 problem+json.

## Alternatives considered
Code-first generation; hand-written clients.

## Consequences
Contract changes are explicit and reviewable. HLA 10.
