# 03. State machines and core flows

## 1. State machines

### 1.1 Booking

```mermaid
stateDiagram-v2
  [*] --> PENDING_PAYMENT: online booking created (hold)
  [*] --> CONFIRMED: walk-in created by admin
  PENDING_PAYMENT --> CONFIRMED: payment PAID in time
  PENDING_PAYMENT --> EXPIRED: hold passed (sweeper or booking transaction)
  PENDING_PAYMENT --> CANCELLED: player cancels hold, or admin cancels
  CONFIRMED --> CANCELLED: player (before start) or admin cancels, online only
  CANCELLED --> [*]
  EXPIRED --> [*]
```

`COMPLETED` is not stored [D-044]. A booking is "completed" when `status = CONFIRMED` and `ends_at < now()`. APIs return a derived `phase` field (`UPCOMING`, `IN_PROGRESS`, `COMPLETED`) for confirmed bookings.

| From | To | Allowed by | Condition | Side effects (same transaction) |
|---|---|---|---|---|
| (new) | `PENDING_PAYMENT` | Player | all booking rules (section 3.1) | claim inserted, history row |
| (new) | `CONFIRMED` | Admin (walk-in) | rules apply except the lead-time rule | claim, offline payment, ledger, audit, history |
| `PENDING_PAYMENT` | `CONFIRMED` | Webhook or reconciliation | payment `PAID` and `now() <= hold_expires_at` | `hold_expires_at` cleared (a table check requires it only while pending), claim `expires_at = NULL`, ledger, history, outbox `booking.confirmed` (email) |
| `PENDING_PAYMENT` | `EXPIRED` | System | `hold_expires_at <= now()` | claim deleted, history, outbox `booking.expired` (email) |
| `PENDING_PAYMENT` | `CANCELLED` | Player or Admin | own booking, or any online booking | claim deleted, history, outbox `booking.cancelled` (cancels the Midtrans transaction) |
| `CONFIRMED` | `CANCELLED` | Player | own online booking, `starts_at > now()` | claim deleted, refund record and ledger (section 3.4), history, outbox email |
| `CONFIRMED` | `CANCELLED` | Admin | online booking, `starts_at > now()` | same, always a full refund owed |

Not allowed: cancelling a walk-in (`409 BOOKING_NOT_CANCELLABLE`), cancelling a started booking (`409 BOOKING_STARTED`), any transition out of `CANCELLED` or `EXPIRED`. Every transition goes through one function in `booking` that checks the table above, so the rules exist in one place and are table-tested.

### 1.2 Payment

```mermaid
stateDiagram-v2
  [*] --> PENDING: payment initiated (Snap transaction created)
  PENDING --> PAID: settlement (capture for cards is disabled)
  PENDING --> FAILED: deny or failure
  PENDING --> CANCELLED: cancel
  PENDING --> EXPIRED: expire (Midtrans) or no transaction used past deadline
  PAID --> [*]
  FAILED --> [*]
  CANCELLED --> [*]
  EXPIRED --> [*]
```

Walk-in payments are created directly as `PAID` with provider `OFFLINE`. Midtrans statuses map as follows. A notification that does not change the state (a repeated or stale one) is stored and ignored.

| Midtrans `transaction_status` | Our status | Notes |
|---|---|---|
| `pending` | `PENDING` | no change |
| `settlement` | `PAID` | ignored if `fraud_status` is present and not `accept` |
| `capture` | `PAID` only if `fraud_status = accept` | cards are disabled, kept for safety |
| `deny`, `failure` | `FAILED` | |
| `cancel` | `CANCELLED` | |
| `expire` | `EXPIRED` | |
| `refund`, `partial_refund`, `chargeback` | no state change | stored in `payment_events`, `system_events` INFO. Refunds are marked by an admin (D-022) |

`PAID` is terminal. Refund tracking lives in `refunds`, not in the payment status. A payment becomes `PAID` normally only from `PENDING`. The one exception is a settlement notification for a payment already `FAILED`, `CANCELLED` or `EXPIRED`: because real money arrived, the payment is moved to `PAID` and handled as a late payment (section 2, reason `PAYMENT_NOT_PENDING`). Every other backward or repeated transition is ignored.

### 1.3 Refund

```mermaid
stateDiagram-v2
  [*] --> REFUND_PENDING: refund owed
  [*] --> NOT_ELIGIBLE: player cancelled less than 24h before start
  REFUND_PENDING --> REFUNDED: admin marks refunded (reference and note required)
```

### 1.4 User status

```mermaid
stateDiagram-v2
  [*] --> PENDING_VERIFICATION: registered
  PENDING_VERIFICATION --> ACTIVE: email verified
  ACTIVE --> SUSPENDED: admin suspends (reason)
  PENDING_VERIFICATION --> SUSPENDED: admin suspends (reason)
  SUSPENDED --> ACTIVE: admin reactivates (email already verified)
  SUSPENDED --> PENDING_VERIFICATION: admin reactivates (email not verified)
```

Access by status: `ACTIVE` everything for the role. `PENDING_VERIFICATION` can log in and use the limited set (profile, resend verification, read-only availability) but cannot book [FR-A8]. `SUSPENDED` cannot log in, and existing sessions are revoked.

## 2. Late payment (D-041)

A payment becomes `PAID` and is **late** when it is not true that `booking.status = PENDING_PAYMENT AND now() <= booking.hold_expires_at`. The reasons stored in `review_reason`:

| Reason | Meaning |
|---|---|
| `HOLD_EXPIRED` | the booking is `EXPIRED`, or still `PENDING_PAYMENT` but past `hold_expires_at` (the sweeper has not run yet) |
| `BOOKING_NOT_PENDING` | the booking was `CANCELLED` (for example the admin cancelled during payment) |
| `PAYMENT_NOT_PENDING` | a settlement arrived for a payment already in a final non-paid state (`FAILED`, `CANCELLED` or `EXPIRED`, for example after our own deadline cleanup). The money arrived, so it is recorded and flagged, never silently dropped |
| `AMOUNT_MISMATCH` | the notified `gross_amount` differs from the expected amount (also not confirmed) |

For a late payment the system does only this, in one transaction: the payment becomes `PAID` with `is_late = true`, `review_status = NEEDS_REVIEW` and the reason, a `payment_history` row, a ledger `PAYMENT_RECEIVED` entry (the money arrived, with the notified amount), a `system_events` WARN `PAYMENT_LATE`, and an outbox email `payment_late` to the player. The booking is not touched (if it was still `PENDING_PAYMENT`, the sweeper expires it normally).

Admin resolution (`POST /v1/admin/payments/{id}/review`, note required):
- `REFUND_OWED`: creates a `REFUND_PENDING` refund (amount = the amount received, reason `LATE_PAYMENT`) and a ledger `REFUND_OWED` entry, sets `review_status = RESOLVED_REFUND`, audit entry. The admin then refunds in the Midtrans dashboard and marks the refund `REFUNDED` as usual.
- `NO_REFUND`: sets `review_status = RESOLVED_NO_REFUND`, audit entry. No money records change.

## 3. Flows

### 3.1 Create a booking (hold)

`POST /v1/bookings` with `Idempotency-Key`. Request: `court_id`, `starts_at`, `hours` (1 to 3).

Validation, in this order (each failure has an error code, see `04-api.md`):

1. Idempotency key handling.
2. User is `ACTIVE` (`PENDING_VERIFICATION` gets `403 EMAIL_NOT_VERIFIED`).
3. Court exists and is active. `starts_at` is on the hour, `hours` 1 to 3.
4. `starts_at >= now() + min_online_lead_minutes` (75 by default, README R1) and `starts_at <= end of (today + 30 days)` in local time.
5. The whole range lies on one local date and within that day type's opening hours (`venue.Calendar`).
6. Player has fewer than `max_unpaid_holds` (2) unpaid holds (taken under a `FOR UPDATE` lock on the user row).

Then, in one transaction:

```mermaid
sequenceDiagram
  participant C as Client (via Next.js)
  participant A as API
  participant DB as PostgreSQL
  C->>A: POST /v1/bookings (Idempotency-Key)
  A->>DB: BEGIN
  A->>DB: insert idempotency key (IN_PROGRESS) / lock user row
  A->>DB: release expired claims in range (mark those bookings EXPIRED)
  A->>DB: insert booking (PENDING_PAYMENT, price snapshot, hold_expires_at)
  A->>DB: insert court_claims (exclusion constraint)
  alt overlap
    DB-->>A: SQLSTATE 23P01
    A->>DB: ROLLBACK
    A-->>C: 409 SLOT_UNAVAILABLE
  else free
    A->>DB: booking_history, idempotency DONE
    A->>DB: COMMIT
    A-->>C: 201 booking (hold_expires_at)
  end
```

`hold_expires_at = min(now + hold_window, starts_at - 60 minutes)`. Because of the 75-minute lead time, the hold is always at least 15 minutes long. The price is `hourly_price` of the court's type at that moment, copied into `hourly_price_snapshot`, and `total_amount = hourly_price_snapshot * hours`.

### 3.2 Pay (initiate payment)

`POST /v1/bookings/{id}/payment`. Allowed only for the owner, with the booking `PENDING_PAYMENT` and `now() < hold_expires_at`. Idempotent: if a `PENDING` Midtrans payment already exists and its Snap token is still valid, return it.

```mermaid
sequenceDiagram
  participant C as Client
  participant A as API
  participant DB as PostgreSQL
  participant M as Midtrans
  C->>A: POST /v1/bookings/{id}/payment
  A->>DB: lock booking, find PENDING payment
  alt none
    A->>DB: insert payment (PENDING, order_id)
    A->>DB: COMMIT
    A->>M: POST /snap/v1/transactions (order_id, gross_amount, expiry.start_time, page_expiry, enabled_payments)
    M-->>A: token, redirect_url
    A->>DB: store snap_token, redirect_url, expires_at
  end
  A-->>C: 200 { snap_token, redirect_url, expires_at }
```

Midtrans request details:
- `order_id = "LP-" + booking id without dashes` for the first attempt, then `-2`, `-3` for new attempts after a `FAILED` payment (35 to 40 characters, within the 50-character limit) [To verify: character rules in sandbox].
- `gross_amount` is the integer `total_amount`.
- `expiry`: `start_time` = the booking's `created_at` formatted `YYYY-MM-DD HH:MM:SS +0700`, `unit` = `minutes`, `duration` = whole minutes from `start_time` to `hold_expires_at`. **`start_time` is always sent**: without it, Midtrans starts the clock only when the player picks a channel, and the deadline would drift from the hold [Verified]. `page_expiry` is sent with the same remaining duration.
- `enabled_payments`: bank-transfer virtual accounts, QRIS, GoPay, ShopeePay [D-044]. The exact identifiers and each method's minimum and maximum expiry are **[To verify in the sandbox]**; if a method cannot honor the remaining time, it is hidden for that booking.
- No `customer_details` or `item_details` containing personal data are sent (only the order id and amount), which keeps PII out of Midtrans. [To verify: whether any enabled method requires them.]
- If Midtrans fails or times out, the API returns `502 PAYMENT_PROVIDER_ERROR` and the client can simply call again. The booking hold continues.

### 3.3 Webhook handling

`POST /v1/payments/midtrans/notification` (public, signature protected).

```mermaid
sequenceDiagram
  participant M as Midtrans
  participant A as API
  participant DB as PostgreSQL
  M->>A: POST notification
  A->>A: read raw body (max 64 KB), parse, compute SHA512(order_id+status_code+gross_amount+SignatureSecretKey)
  alt signature invalid
    A->>DB: system_event WEBHOOK_SIGNATURE_INVALID (WARN)
    A-->>M: 401
  else valid
    A->>DB: BEGIN
    A->>DB: insert payment_events (unique event_key)
    alt duplicate event_key
      A->>DB: ROLLBACK
      A-->>M: 200 (duplicate ignored)
    else new
      A->>DB: lock payment by order_id, apply transition (section 1.2)
      A->>DB: if PAID: confirm booking, or late handling (section 2)
      A->>DB: payment_history, ledger, outbox, system_events
      A->>DB: mark event processed, COMMIT
      A-->>M: 200
    end
  end
```

- Signature comparison is constant-time. `gross_amount` is hashed exactly as received (for example `"154600.00"`), then parsed and compared with the expected integer amount.
- Unknown `order_id`: store the event with `signature_valid = true`, system event `WEBHOOK_UNKNOWN_ORDER` (WARN), answer `404` (Midtrans retries twice). It is not an error worth more retries.
- Return `2xx` only after the transaction commits. An internal error returns `500` (Midtrans retries once) and the reconciliation job repairs anything that still failed.
- Out-of-order or repeated notifications never move a payment backwards. The only transition out of a final state is the settlement exception in section 1.2, which is always flagged for review.

### 3.4 Cancellation

```mermaid
flowchart TD
  A[Cancel request] --> B{Booking kind}
  B -->|WALK_IN| X[409 BOOKING_NOT_CANCELLABLE]
  B -->|ONLINE| C{Status}
  C -->|PENDING_PAYMENT| D[Delete claim, CANCELLED, history, outbox: cancel Midtrans transaction. No refund record]
  C -->|CONFIRMED| E{Started?}
  E -->|yes| Y[409 BOOKING_STARTED]
  E -->|no| F{Who cancels}
  F -->|Admin| G[Refund REFUND_PENDING full amount, ledger REFUND_OWED]
  F -->|Player| H{starts_at - now > 24h?}
  H -->|yes| G
  H -->|no| I[Refund record NOT_ELIGIBLE, no ledger entry]
  G --> J[Delete claim, CANCELLED, history, audit if admin, outbox email with refund status]
  I --> J
  C -->|CANCELLED or EXPIRED| Z[409 BOOKING_NOT_CANCELLABLE]
```

The 24-hour cutoff is `venues.refund_cutoff_hours`. "More than 24 hours" means strictly greater. All of it is one transaction. Cancelling the pending Midtrans transaction is a best-effort job (`payment:cancel_midtrans`); if it fails and the player still pays, the late-payment path catches it.

### 3.5 Hold expiry

The scheduler runs `expire_holds` every minute: it releases claims with `expires_at <= now()` in batches (statement in `02-database.md`), marks those bookings `EXPIRED`, writes history rows, and enqueues the `payment_expired` email through the outbox. A booking transaction does the same for its own range, so a leftover expired hold never blocks a new booking.

### 3.6 Reconciliation

The scheduler runs `reconcile_payments` every 5 minutes. For each Midtrans payment that is `PENDING` and older than 2 minutes, a worker calls `GET /v2/{order_id}/status` and feeds the result into the same transition function as the webhook with source `RECONCILIATION`. A `404` from Midtrans means the player never chose a channel (no transaction exists yet): the payment stays `PENDING` until `expires_at + 1 hour`, then becomes `EXPIRED` with source `SYSTEM`. The job also verifies the ledger invariant (outstanding refunds equal the sum of pending refunds) and emits a `LEDGER_INVARIANT_BROKEN` ERROR event if it fails.

### 3.7 Refund resolution (manual)

`POST /v1/admin/refunds/{id}/resolve` with `reference` and optional `note`. In one transaction: refund `REFUND_PENDING` to `REFUNDED` (`resolved_by`, `resolved_at`), ledger `REFUND_PAID` entry, audit entry `REFUND_MARKED_PAID`, outbox email `refund_completed` to the player. Resolving twice returns `409 REFUND_ALREADY_RESOLVED`.

### 3.8 Walk-in booking

`POST /v1/admin/bookings/walk-in` with `court_id`, `starts_at`, `hours`, `customer_name`, optional `customer_phone`, `payment_method` (`cash`, `transfer`, `card_terminal`, `other`), and `confirm: true` (the confirmation step [FR-R7]). Rules: opening hours apply, the hour already running can be booked but earlier hours are refused [D-053], the lead-time rule does not apply, the hold limit does not apply. One transaction: booking `CONFIRMED` (kind `WALK_IN`), claim (no expiry), `OFFLINE` payment `PAID`, ledger `OFFLINE_PAYMENT_RECORDED`, booking history, payment history, audit entry. A conflict returns `409 SLOT_UNAVAILABLE`.

### 3.9 Maintenance block

`POST /v1/admin/courts/{id}/blocks` with `starts_at`, `ends_at` (whole hours), `reason`. Inserts the block and a `BLOCK` claim in one transaction. An overlap with an active booking, hold or block returns `409 SLOT_UNAVAILABLE` (the admin cancels the booking first) [FR-C5]. Removing a block deletes its claim and sets `cancelled_at`. Both are audited.

### 3.10 Price and hours changes

A price change updates `court_types.hourly_price`, writes an audit entry with old and new values, and affects only bookings created afterwards. A change to hours or the hold window updates `venue_hours` or `venues`, writes an audit entry, and never changes existing bookings.
