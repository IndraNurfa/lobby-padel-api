# 04. API design

REST over HTTPS, base path `/v1`, JSON. The OpenAPI file `api/openapi.yaml` is the source of truth. This document defines its content; the generated server and client types follow it (ADR 0008).

## 1. Conventions

- **Auth:** `Authorization: Bearer <access token>` for protected endpoints. Browsers never call the API directly; the Next.js server does (HLA section 4).
- **Time:** instants are ISO 8601 with offset, for example `2026-12-24T19:00:00+07:00`. Dates are `YYYY-MM-DD` in venue local time. Money is an integer in IDR (`"amount": 250000`), never a float.
- **IDs:** UUIDs.
- **Pagination (lists):** `?page=1&page_size=20` (max 100). Response: `{ "items": [...], "page": 1, "page_size": 20, "total": 134 }`.
- **Sorting and filters:** documented per endpoint, whitelisted (no arbitrary column names).
- **Request id:** every response carries `X-Request-Id` (generated, or the client's value if it is a valid UUID). It also appears in errors, logs, traces and jobs.
- **Idempotency:** `Idempotency-Key` header (UUID) on `POST /v1/bookings`.
- **Success bodies** are plain resources, with no wrapper.
- **Errors:** RFC 9457 `application/problem+json`:

```json
{
  "type": "https://lobbypadel.example/problems/slot-unavailable",
  "title": "Slot unavailable",
  "status": 409,
  "code": "SLOT_UNAVAILABLE",
  "detail": "Court 3 is not available for the requested time.",
  "request_id": "1d6c0a4e-...",
  "errors": [ { "field": "starts_at", "code": "OVERLAP", "message": "..." } ]
}
```

`errors` is present only for validation failures (`422 VALIDATION_FAILED`). Messages never contain internal details or SQL.

## 2. Endpoint catalogue

Roles: **P** public, **U** any logged-in user (limited access allowed for `PENDING_VERIFICATION` where noted), **PL** active player, **AD** admin.

### 2.1 Public and venue

| Method and path | Who | Purpose |
|---|---|---|
| `GET /v1/venue` | P | Venue name, timezone, hours (weekday and weekend), booking rules (max hours, advance days, lead time, refund cutoff) |
| `GET /v1/courts` | P | Active courts with type name and hourly price |
| `GET /v1/availability?date=&court_id=` | P | Slots for a date for one or all courts: `{ court_id, hour, starts_at, available }`. Expired holds are not blocking. Held and booked are both `available: false` (no leaking of who) |

### 2.2 Auth and account

| Method and path | Who | Purpose |
|---|---|---|
| `POST /v1/auth/register` | P | `email`, `full_name`, `password`, optional `phone`. Always creates a Player. Returns `202`. Sends the verification email. Does not reveal whether the email already exists (an existing account gets an "already registered" email instead) |
| `POST /v1/auth/verify-email` | P | `token`. Marks the email verified and the user `ACTIVE` |
| `POST /v1/auth/resend-verification` | U (pending) | New link, previous links invalidated |
| `POST /v1/auth/login` | P | `email`, `password`. Returns access token, refresh token, expiries and the user summary |
| `POST /v1/auth/refresh` | P | `refresh_token`. Rotation. `409 REFRESH_IN_PROGRESS` inside the 10-second grace window (see `05-auth.md`) |
| `POST /v1/auth/logout` | U | Revokes the current session |
| `POST /v1/auth/logout-all` | U | Revokes all the user's sessions |
| `POST /v1/auth/password/forgot` | P | `email`. Always `202` |
| `POST /v1/auth/password/reset` | P | `token`, `new_password`. Revokes all sessions |
| `GET /v1/me` | U | Profile (name, email, masked phone, role, status) |
| `PATCH /v1/me` | PL, AD | `full_name`, `phone`. Email change is out of scope |
| `POST /v1/me/password` | U | `current_password`, `new_password`. Revokes other sessions |
| `GET /v1/me/sessions` | U | List own active sessions (created, last used, user agent, current flag) |
| `DELETE /v1/me/sessions/{id}` | U | Revoke one of own sessions |

### 2.3 Booking and payment (player)

| Method and path | Who | Purpose |
|---|---|---|
| `POST /v1/bookings` | PL | `court_id`, `starts_at`, `hours`. Idempotent. `201` with the held booking |
| `GET /v1/bookings` | PL | Own bookings. Filters: `status`, `phase` (`UPCOMING`, `COMPLETED`), `from`, `to` |
| `GET /v1/bookings/{id}` | PL | Own booking only (`404` for others, not `403`, to avoid probing) |
| `POST /v1/bookings/{id}/payment` | PL | Start or resume payment. Returns `snap_token`, `redirect_url`, `expires_at` |
| `POST /v1/bookings/{id}/cancel` | PL | Cancel an own unpaid hold; a paid booking answers 409 (D-056) |
| `GET /v1/payments` | PL | Own payment history |

Booking resource:

```json
{
  "id": "…", "court": { "id": "…", "name": "Court 3", "type": "Indoor" },
  "kind": "ONLINE", "status": "PENDING_PAYMENT", "phase": null,
  "starts_at": "2026-12-24T19:00:00+07:00", "ends_at": "2026-12-24T21:00:00+07:00", "hours": 2,
  "hourly_price": 350000, "total_amount": 700000,
  "hold_expires_at": "2026-12-23T19:00:00+07:00",
  "payment": { "id": "…", "status": "PENDING", "method": null },
  "refund": null,
  "created_at": "…"
}
```

### 2.4 Webhook

| Method and path | Who | Purpose |
|---|---|---|
| `POST /v1/payments/midtrans/notification` | Midtrans | Signed notification (HLA 11.3, flow 3.3). Not part of the generated client |

### 2.5 Admin (`/v1/admin/...`, role AD, every call also writes audit where it mutates)

| Area | Endpoints |
|---|---|
| Venue | `GET /venue`, `PATCH /venue` (hold window, hold end, refund cutoff, limits), `PUT /venue/hours/{WEEKDAY or WEEKEND}` |
| Court types | `GET /court-types`, `POST /court-types`, `PATCH /court-types/{id}` (name, price, active) |
| Courts | `GET /courts`, `POST /courts`, `PATCH /courts/{id}` (name, type, active) |
| Blocks | `GET /courts/{id}/blocks`, `POST /courts/{id}/blocks`, `DELETE /blocks/{id}` |
| Bookings | `GET /bookings` (filters: `status`, `kind`, `court_id`, `user_id`, `from`, `to`, `payment_status`, `q` for the customer's name, or an online player's name or email), `GET /bookings/{id}`, `POST /bookings/walk-in`, `POST /bookings/{id}/cancel` (`reason` required) |
| Payments | `GET /payments` (filters: `status`, `provider`, `review_status`, `from`, `to`), `GET /payments/{id}` (with history), `POST /payments/{id}/review` (`action`: `REFUND_OWED` or `NO_REFUND`, `note` required) |
| Refunds | `GET /refunds` (default: `REFUND_PENDING`), `POST /refunds/{id}/resolve` (`reference` required, `note`), `POST /refunds/{id}/reverse` (`reason` required; D-054) |
| Ledger | `GET /ledger` (filters: `from`, `to`, `entry_type`, `method`), `GET /ledger/summary` (cash in, refunds paid, net cash, outstanding refunds, by day or method), `GET /ledger/export.csv` |
| Users | `GET /users` (filters: `status`, `role`, `q`), `GET /users/{id}`, `POST /users/{id}/suspend` (`reason`), `POST /users/{id}/reactivate`, `POST /users/{id}/revoke-sessions` |
| Analytics | `GET /analytics/summary`, `/analytics/bookings`, `/analytics/revenue`, `/analytics/utilization`, `/analytics/cancellations`, `/analytics/peak-hours` (all take `from`, `to`, `granularity` day or week or month) |
| Audit | `GET /audit-log` (filters: `action`, `actor_id`, `target_type`, `from`, `to`) |
| System events | `GET /system-events` (filters: `severity`, `type`, `from`, `to`) |

Admins cannot create admins through the API (D-030), cannot cancel walk-ins, cannot edit ledger or audit data, and cannot decrypt anything (the deferred decrypt endpoint is not part of this release, D-037).

### 2.6 Operations

`GET /healthz`, `GET /readyz` (public, unauthenticated, no data), `/metrics` on the internal port. Swagger UI at `/docs` only when `SWAGGER_ENABLED` is true and never in production.

## 3. Validation rules

| Field | Rule |
|---|---|
| `email` | RFC 5322 address, at most 254 characters, stored lower-cased (`citext`) |
| `password` | 8 to 128 characters, not in the common-password list (embedded list of about 10,000 entries), not equal to the email. Error code `PASSWORD_TOO_COMMON`, `PASSWORD_TOO_SHORT` |
| `full_name` | 1 to 100 characters after trimming, no control characters |
| `phone` | optional, `+?` followed by 8 to 15 digits, stored encrypted, returned masked (`+62••••••890`) except to admins viewing a walk-in or user detail |
| `starts_at` | on the hour (minutes and seconds zero), offset accepted but converted to venue time |
| `hours` | integer 1 to `max_booking_hours` |
| `date` | `YYYY-MM-DD`, within today minus 1 day and today plus `max_advance_days` |
| `reason`, `note` | 1 to 500 characters |
| `reference` | 1 to 100 characters |
| JSON body | at most 1 MB (64 KB for the webhook), unknown fields rejected, `Content-Type: application/json` required |

Validation errors return all failing fields at once (`422`). Business-rule failures use specific codes (below), not generic 400.

## 4. Error catalogue

| HTTP | `code` | When |
|---|---|---|
| 400 | `BAD_REQUEST` | Malformed JSON or missing header |
| 401 | `UNAUTHENTICATED` | Missing, invalid, expired or revoked token, or token not matching the session |
| 401 | `INVALID_CREDENTIALS` | Wrong email or password (same message for both) |
| 403 | `FORBIDDEN` | Role not allowed |
| 403 | `EMAIL_NOT_VERIFIED` | Action needs an `ACTIVE` user |
| 403 | `ACCOUNT_SUSPENDED` | Suspended user |
| 404 | `NOT_FOUND` | Missing resource, or someone else's booking |
| 409 | `SLOT_UNAVAILABLE` | Overlap (exclusion constraint) |
| 409 | `REQUEST_IN_PROGRESS` | Same idempotency key still running |
| 409 | `REFRESH_IN_PROGRESS` | Refresh inside the grace window |
| 409 | `BOOKING_NOT_CANCELLABLE` | Walk-in, or already cancelled or expired |
| 409 | `BOOKING_STARTED` | Cancel after start |
| 409 | `BOOKING_NOT_PAYABLE` | Not `PENDING_PAYMENT`, or hold passed |
| 409 | `HOLD_LIMIT_REACHED` | Already at the unpaid hold limit |
| 409 | `REFUND_ALREADY_RESOLVED` | Refund not pending |
| 409 | `REFUND_NOT_RESOLVED` | Reversal of a refund that is not marked paid (D-054) |
| 409 | `PAYMENT_ALREADY_REVIEWED` | Review action on a non-flagged payment |
| 410 | `TOKEN_INVALID_OR_EXPIRED` | Email verification or reset link (also covers used) |
| 422 | `VALIDATION_FAILED` | Field errors in `errors[]` |
| 422 | `IDEMPOTENCY_KEY_REUSED` | Same key, different body |
| 422 | `OUTSIDE_OPENING_HOURS`, `TOO_SOON`, `TOO_FAR`, `IN_THE_PAST` | Booking time rules |
| 429 | `RATE_LIMITED` | With `Retry-After` |
| 502 | `PAYMENT_PROVIDER_ERROR` | Midtrans failed or timed out |
| 503 | `SERVICE_UNAVAILABLE` | Dependency down (fail closed), including login when Redis is down |
| 500 | `INTERNAL` | Anything unexpected |

Authentication errors never reveal whether an email exists or whether the token or the user was the problem.

## 5. Rate limits

Fixed-window counters in Redis, keyed `lp:{env}:rl:{scope}:{subject}:{window}` [D-044: failure mode in the last column].

| Scope | Limit | Subject | If Redis is down |
|---|---|---|---|
| Login | 5 failures per 15 minutes | email and IP together; plus 30 attempts per 15 minutes per IP | Refuse (`503`) |
| Register | 5 per hour | IP | Refuse |
| Forgot password | 3 per hour per email, 10 per hour per IP | email, IP | Refuse |
| Resend verification | 3 per hour | user | Refuse |
| Verify email | 20 per 15 minutes | IP | Refuse |
| Reset password | 10 per 15 minutes | IP | Refuse |
| Create booking | 10 per minute | user | Allow (the hold limit and the database still protect) |
| Payment initiation | 10 per minute | user | Allow |
| General API | 300 per minute | user, or IP when anonymous | Allow |
| Webhook | 600 per minute | IP | Allow |

A rate-limit lockout writes a `system_events` WARN `RATE_LIMIT_LOCKOUT` (no repeated events within the same window). Client IP comes from `X-Forwarded-For` only when the request arrives from a trusted proxy (`TRUSTED_PROXIES`).
