# ADR 0006: Backend-authoritative auth; NextAuth only carries the session; every request checked against the sessions table

Status: Accepted (HLA approved 2026-12-20)

## Context
The user wants stolen tokens to be revocable immediately, not only by expiry.

## Decision
JWT carries `sub`, `role`, `sid`, `kid` but every request is checked against the `sessions` row (including an HMAC-SHA-256 of the token); the role is read from the database; fail closed. Refresh tokens are opaque, hashed, rotated, with reuse detection. Browser JavaScript never sees a token.

## Alternatives considered
Tokens in the browser; hand-built cookie sessions; signature-only JWT verification.

## Consequences
One indexed PostgreSQL lookup per request. JWT no longer saves a database call. HLA 9, D-036.
