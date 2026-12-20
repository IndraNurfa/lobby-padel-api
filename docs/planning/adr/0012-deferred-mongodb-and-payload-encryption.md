# ADR 0012: Deferred technologies: MongoDB and application-layer payload encryption

Status: Accepted (HLA approved 2026-12-20)

## Context
The user wants both as possible later steps.

## Decision
Neither is in the first release. MongoDB never holds booking, payment, refund, ledger, session or user data and needs approval and an ADR if added. Payload encryption is considered after a successful deployment.

## Alternatives considered
Adding either now.

## Consequences
The design keeps request and response handling centralised and data access behind repository ports. HLA 22, D-037, D-042.
