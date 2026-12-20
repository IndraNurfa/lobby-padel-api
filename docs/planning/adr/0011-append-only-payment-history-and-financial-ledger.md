# ADR 0011: Append-only payment history and financial ledger

Status: Accepted (HLA approved 2026-12-20)

## Context
Admin needs easy audit and cash-flow checks while refunds stay manual.

## Decision
`payment_history` and `ledger_entries` are written in the same transaction as the change; the app role has no UPDATE or DELETE on them; corrections are reversing entries.

## Alternatives considered
Computing cash flow from payment and refund rows only.

## Consequences
Midtrans fees are not modelled, so totals will not equal bank payouts exactly. HLA 11.5, D-039, D-040.
