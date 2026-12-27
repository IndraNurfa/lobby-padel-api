# ADR 0007: Midtrans Snap with signed webhooks, reconciliation, and alert-only late payments

Status: Accepted (HLA approved 2026-12-20)

## Context
One venue needs a small payment surface; webhooks are retried only a few times.

## Decision
Snap; verify `SHA512(order_id+status_code+gross_amount+SignatureSecretKey)`; a reconciliation job; a payment that succeeds after the hold expired is recorded and flagged, the player is told, no automatic action (D-041).

## Alternatives considered
Core API (more work, no benefit here); auto-confirm or auto-refund late payments.

## Consequences
Manual refunds are tracked in the ledger. Late payments need admin review. HLA 11.
