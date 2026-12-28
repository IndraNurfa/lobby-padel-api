# Phase 2: Requirements Specification

Status: approved by the user, then amended by later decisions (D-035 to D-042) and by the consistency audit of 2026-12-20. Changes since approval are marked [added by user] or [audit].
Sources: the user's master prompt, the Phase 0 and Phase 1 findings, and the decisions in `decision-log.md`.

Labels used below:
- **[Confirmed]** decided by the user.
- **[Assumption]** proposed by me, needs confirmation.
- **[Phase 3]** a design question deferred to the architecture phase.

## 1. Product summary

Lobby Padel is a booking and payment system for **one padel venue**, built **tenant-ready** [Confirmed D-009]. Players check availability, pay online (Midtrans sandbox) and receive confirmation by email. Admins manage courts, prices, opening hours, bookings, refunds and see business analytics.

Guiding goal: shippable to a real venue, not a display piece [Confirmed D-006]. Deployment is out of scope. Multi-venue ("B-lite") is a stretch milestone after the core is complete, and marketplace features are out of scope.

## 2. Users and roles [Confirmed D-012]

Two fixed roles defined in code: **Player** and **Admin**. Visitors (not logged in) can see availability and prices only.

### Permission matrix

| Capability | Visitor | Player | Admin |
|---|---|---|---|
| View courts, prices, availability | Yes | Yes | Yes |
| Register, verify email, log in, reset password | Yes | Yes | n/a |
| Create a booking (hold, then pay) | No | Yes (verified account) | No (uses walk-in) |
| View own bookings; cancel own unpaid hold [D-056] | No | Yes | n/a |
| Edit own profile | No | Yes | Own profile only |
| Create walk-in bookings | No | No | Yes |
| View all bookings with filters, payment status | No | No | Yes |
| Cancel any booking except walk-ins (see FR-R7) | No | No | Yes |
| Manage courts, court types, prices | No | No | Yes |
| Set weekday and weekend opening hours | No | No | Yes |
| Create maintenance/event blocks | No | No | Yes |
| View and resolve pending refunds | No | No | Yes |
| View business analytics | No | No | Yes |
| View audit log | No | No | Yes |
| View own payment history | No | Yes | n/a |
| List and filter all payments, view one payment's history | No | No | Yes |
| View cash flow (ledger) and export CSV | No | No | Yes |
| View system event log | No | No | Yes |
| Suspend and reactivate users | No | No | Yes |
| View and resolve late payments (needs-review list, FR-P10) | No | No | Yes |
| List and revoke own sessions | No | Yes | Yes |
| Revoke any user's sessions | No | No | Yes |
| Set the hold window | No | No | Yes |

Rules:
- Object-level authorization: a player can only read and act on their own bookings (fixes assessment H1).
- Admin accounts are never created through the public API [Confirmed D-030]. Public registration only ever creates Players. Admins are created outside the API (a development seed, and a documented command-line step for other environments). The mechanism proposed in the HLA is a `create-admin` command (HLA section 21, item 12).

## 3. Functional requirements

### 3.1 Accounts and authentication [Confirmed D-016]
- FR-A1 Register with email, full name, password, optional phone.
- FR-A2 Email verification before a player can book.
- FR-A3 Login, logout, token refresh, password reset by email.
- FR-A4 Passwords: at least 8 characters, checked against a short common-password list.
- FR-A5 Server-side session revocation. Logout, "log out everywhere", password change or reset, suspension and refresh-token reuse revoke sessions. A revoked session is rejected on its very next request (the token is checked against the server on every request, D-036).
- FR-A6 Profile view and edit. There is no account deletion feature [Confirmed D-034].
- FR-A7 **User status [added by user].** Every user has a status: `PENDING_VERIFICATION` (registered, email not yet verified), `ACTIVE`, or `SUSPENDED` (blocked by an admin, with a reason). There is no deleted status (D-034). A suspended user cannot log in or book, all their sessions are revoked at once, and their existing bookings and payments stay as they are (an admin can still cancel them). An admin can suspend and reactivate a user, and each change is written to `audit_log`.
- FR-A8 **[audit, proposal, please confirm]** A `PENDING_VERIFICATION` user can log in with limited access: view their profile, request a new verification email and see availability, but cannot book. Without this, an unverified user could not even request a new verification link.
- Not in scope: social login, 2FA.
- The responsibility split between the backend and NextAuth is **[Phase 3]**.

### 3.2 Courts, prices, hours
- FR-C1 Admin creates, edits and deactivates courts; creates and edits court types [Confirmed D-018].
- FR-C2 Price is per court type per hour in whole IDR; changes apply only to new bookings; each booking keeps an immutable price snapshot [Confirmed D-013].
- FR-C3 Admin sets one opening and closing time for weekdays and one for weekends. Changes never cancel existing bookings [Confirmed D-023].
- FR-C4 Slots are fixed 1-hour blocks [Confirmed D-014].
- FR-C5 Admin creates maintenance/event blocks on a court and time range. A block makes slots unavailable and cannot overlap an existing active booking (the admin must cancel it first) [Assumption].
- FR-C6 Deactivating a court does not affect existing future bookings. It stops new ones [Assumption].

### 3.3 Availability and booking
- FR-B1 Public availability per court and date, computed in the venue timezone `Asia/Jakarta` (GMT+7) [Confirmed D-008].
- FR-B2 A player may book 1 to 3 consecutive hours on one court, up to 30 days ahead, never in the past, within opening hours for that weekday or weekend [Confirmed D-014].
- FR-B3 Creating a booking places a hold in `PENDING_PAYMENT`. The slot is unavailable to others during the hold. The hold window is admin-configurable with a default of 24 hours, and it always ends at least 1 hour before the slot starts, so it is `min(created + window, start - 1 hour)` [Confirmed D-010 as amended by D-027, cap is a proposal].
- FR-B3a Online booking is refused for slots starting less than **75 minutes** from now, so the hold (which ends 60 minutes before the start) lasts at least 15 minutes [Confirmed D-045, changed from 1 hour].
- FR-B4 A verified payment confirms the booking automatically. An unpaid hold expires and releases the slot.
- FR-B5 The database must make double booking impossible, independent of application code (fixes assessment C1). Mechanism **[Phase 3]**.
- FR-B6 No rescheduling. A player asks the venue to cancel a paid booking, then books again [Confirmed D-015, D-056].
- FR-B7 Admin creates walk-in bookings for a customer name and optional phone. They are confirmed immediately, marked admin-created and offline-paid, with the admin recording the payment method [Confirmed D-025].
- FR-B8 Limit on concurrent unpaid holds per player (proposed: 2) to prevent slot hoarding [Assumption].
- FR-B9 Every status change is recorded in a booking history with the actor (fixes assessment M5).

### 3.4 Payment [Confirmed D-007, D-010]
- FR-P1 Midtrans **sandbox** only. Production keys are a documented configuration switch.
- FR-P2 Payment initiation produces a transaction reference tied to one booking.
- FR-P3 Webhook handling verifies the Midtrans signature, is idempotent, and tolerates duplicates and delayed or out-of-order notifications.
- FR-P4 The backend is the only source of truth for payment state. The frontend result page only reads state from the backend.
- FR-P5 The payment window equals the hold (default 24 hours, so slow methods such as bank-transfer virtual accounts fit) [Assumption]. A successful payment that arrives after the hold expired is handled by FR-P10 [Confirmed D-041].
- FR-P6 Reconciliation: a scheduled job compares open payments with Midtrans' status API to repair missed webhooks.
- FR-P7 Integration method: Snap (HLA recommendation). Enabled payment methods are **[LLD]**.
- FR-P8 **Payment history [added by user].** Every payment status change is recorded as an append-only history entry (from status, to status, source: webhook, reconciliation, system or admin, and time). A player can see their own payment history (booking, amount, method, status, dates). An admin can list and filter all payments and see the history of one payment. Walk-in offline payments appear with their recorded payment method.
- FR-P10 **Late payment [Confirmed D-041].** If a payment succeeds after the hold has expired, the system takes no automatic action on the booking: it does not confirm it and does not create a refund. It (1) records the payment truthfully in payment history and the ledger, flagged `LATE_PAYMENT`, (2) raises an alert (a `system_events` WARN and an entry in an admin "needs review" list), and (3) emails the player that the payment arrived after the hold expired and the booking was not confirmed. An admin resolves it manually. The admin resolution tools are an LLD item.
- FR-P9 **[audit]** A payment has a provider: `MIDTRANS` (online) or `OFFLINE` (walk-in, with the recorded method). Both appear in payment history and in the ledger.

### 3.5 Cancellation and refunds [Confirmed D-011, D-022, D-024]
- FR-R1 A player can cancel only a booking that is not paid yet. For a paid booking the player contacts the venue (for example by WhatsApp) and an admin cancels it (FR-R2) [D-056].
- FR-R2 An admin can cancel any online booking, and a full refund is owed. Walk-in bookings cannot be cancelled (FR-R7).
- FR-R3 Cancelling an unpaid hold releases the slot and creates no refund record.
- FR-R4 A refund record is created when a paid booking is cancelled with a refund owed: amount from the price snapshot, reason, status `REFUND_PENDING` → `REFUNDED`, or `NOT_ELIGIBLE`.
- FR-R5 Refunds are paid by an admin outside the system, by any means (bank transfer, cash, or the Midtrans dashboard where the method allows it) [D-055]. The admin marks the record `REFUNDED` with a reference and note, for bookkeeping. The system disburses nothing and collects no bank details.
- FR-R6 The admin dashboard lists pending refunds.
- FR-R7 Offline-paid walk-in bookings cannot be cancelled by anyone [Confirmed D-032]. Consequence to design for: an admin mistake on a walk-in cannot be undone, so the walk-in form needs a confirmation step. The slot stays occupied. Whether to offer a corrective path is an open question.
- FR-R8 **Financial ledger [added by user, for audit and cash-flow checks].** Every money movement is recorded as an append-only ledger entry: online payment received, offline (walk-in) payment recorded, refund owed, refund paid. Each entry has a signed amount in IDR, type, payment method, links to the booking, payment and refund, who recorded it, and when. Entries are never edited or deleted. A correction is a new reversing entry. Admins can view cash flow by date range, payment method and type, see the balance of refunds owed versus paid, and export to CSV. The totals can be compared with the Midtrans dashboard. Midtrans fees and payout timing are not modelled: the ledger records gross transaction amounts, so it will not equal a bank payout exactly.

### 3.6 Notifications [Confirmed D-017]
Email via Google SMTP, sent as background jobs:

| Trigger | Recipient |
|---|---|
| Verify email | Player |
| Reset password | Player |
| Booking confirmed after payment | Player |
| Payment expired, slot released | Player |
| Booking cancelled, with refund status | Player |
| Refund marked refunded | Player |
| Reminder 24 hours before start | Player |
| Payment received after the hold expired, booking not confirmed (FR-P10) | Player |
| Someone tries to register with an email that already has an account (so registration does not reveal which emails exist) **[LLD proposal]** | The existing account's owner |

Each trigger has its own **template** (HTML plus a plain-text version) built on one shared layout (header, footer, venue name). Templates are versioned files in the repository, use named placeholders (player name, booking details, amounts, links), are previewable in development, and are covered by tests that render every template with sample data. Every send is recorded (template, recipient user, status, attempts, time) without storing the full email body.

No admin-facing emails. Delivery failures are retried with backoff and visible in monitoring.

### 3.7 Admin dashboard and analytics [Confirmed D-018, D-019]
- Bookings and revenue over time.
- Court utilization (booked hours vs available hours).
- Cancellation and expiry rates.
- Peak hours.
- All-bookings table with filters and payment status.
- Pending refunds list.
- Payments list and per-payment history (FR-P8).
- Cash flow from the ledger, refunds owed versus paid, CSV export (FR-R8).
- Users list with status, suspend and reactivate (FR-A7).
- Late-payment needs-review list (FR-P10).
- System event log view, filterable by type, severity and date (D-035).
- Audit log view.

### 3.8 Audit log [Confirmed D-018]
Sensitive admin actions are recorded with actor, time, action and target: cancellation, price change, court deactivation, hours change, refund resolution, maintenance block, walk-in booking, user suspension and reactivation, session revocation by an admin, hold window change, resolution of a late payment.

### 3.9 Out of scope for now
Account deletion, MongoDB or any second database in the first release (a possible later addition, D-042), rescheduling, peak pricing, promotions, memberships, social login, 2FA, staff role, multi-venue, marketplace and commissions, automatic refunds, object storage, push notifications, SMS and WhatsApp, deployment to production or Kubernetes.

## 4. Business rules (summary)

1. All times are stored and exchanged in GMT+7 (`Asia/Jakarta`; Indonesia has no daylight saving). In PostgreSQL the columns are `timestamptz` with the session and database timezone set to `Asia/Jakarta`, and the API emits ISO 8601 with a `+07:00` offset. All amounts are whole IDR. See D-008.
2. A booking occupies one court for 1–3 consecutive whole hours on one date within that day's opening hours.
3. Only one active booking (held, confirmed, or blocked by an admin) may occupy a court-hour.
4. The price is `hours × court type hourly price at booking time`, frozen on the booking.
5. A hold lasts at most the configured window (default 24 hours) and never past 1 hour before the slot starts. Unpaid holds expire. Confirmed payment, not the frontend, confirms a booking.
6. Booking requires an `ACTIVE` player account, meaning verified and not suspended (walk-ins excepted).
7. Cancellation: a player cancels only an unpaid hold. A paid booking is cancelled by an admin, and a full refund is owed [D-056].
8. Refunds are recorded in the system and executed manually outside it.
9. Changing prices or opening hours never changes existing bookings.

### Booking status model (to be formalized in the LLD)
`PENDING_PAYMENT` → `CONFIRMED` → `COMPLETED` (after end time); `PENDING_PAYMENT` → `EXPIRED`; `PENDING_PAYMENT` or `CONFIRMED` → `CANCELLED`. Walk-ins start at `CONFIRMED`. Whether `COMPLETED` is a stored state or derived from the time is **[Phase 3/4]**.

## 5. Non-functional requirements

| Area | Requirement | Source |
|---|---|---|
| Availability | 99.5% monthly for the booking API (design target) | D-021 |
| Latency | p95 under 300 ms for normal reads | D-021 |
| Recovery | RPO 15 minutes (PostgreSQL point-in-time recovery), RTO 4 hours | D-021 |
| Consistency | Double booking impossible at the database level; payment state transitions idempotent | assessment C1 |
| Statelessness | The application holds no per-instance state that affects correctness (sessions, locks and caches are shared or in PostgreSQL/Redis) | assessment H5, H6 |
| Security | OWASP-oriented baseline; see section 8 | |
| Performance budget | Defined for the frontend in the LLD (target values) | **[Phase 4]** |
| Maintainability | Documented architecture, ADRs, meaningful tests over coverage percentage | master prompt |

## 6. Confirmed constraints

- Backend in Go with GORM, PostgreSQL, Redis (job queue, rate limiting and short-lived email tokens; no application cache at first), REST with OpenAPI. Frontend in Next.js, TypeScript, Tailwind, shadcn/ui. Framework choice Gin or Echo is **[Phase 3]**.
- Two new separate repositories; legacy repositories untouched; fresh database; no data migration [D-001 to D-004].
- PostgreSQL is the only database in the first release. MongoDB may be added in a later step if a concrete need appears, with the user's approval and an ADR; it would never hold booking, payment, refund, ledger, session or user data [D-042].
- PostgreSQL, Redis and observability (and MongoDB, if ever added) run independently of the application's Docker Compose. Docker covers the backend, frontend and justified one-off utilities only.
- Kubernetes appears in the target architecture only. Docker images are published only after verification and explicit approval.
- Kafka, gRPC, service mesh, Consul and object storage are excluded unless a concrete requirement appears.
- Midtrans sandbox only. Currency IDR [D-007, D-008].

## 7. Integration requirements

| Integration | Requirement | Open points |
|---|---|---|
| Midtrans (sandbox) | Payment initiation, signed webhooks, status API for reconciliation | Snap vs Core API; payment methods; sandbox account and keys must be provided by the user |
| Google SMTP | Transactional email with retries | App Password or OAuth depends on the account; sending limits; sender identity; SPF/DKIM/DMARC only if a custom domain is used. Credentials are not assumed to exist. |
| MongoDB | Not used in the first release. A possible later addition for high-volume or loosely structured data (D-042) | Needs a demonstrated need, approval and an ADR |
| Redis | Job queue, rate limiting, email verification and reset tokens (no application cache at first) | Isolation, namespaces, eviction and durability design **[Phase 3]** |

## 8. Security requirements

- Passwords hashed with a modern adaptive algorithm; never reversibly encrypted.
- No default secrets: the application refuses to start without required secrets (fixes H2).
- Rate limiting enforced on login, register, verify, reset and booking endpoints (fixes H3).
- Object-level authorization on every booking, refund and profile access (fixes H1).
- Webhook signature verification and idempotency.
- CSRF and cookie handling, token lifetimes, rotation and revocation: decided in the auth architecture **[Phase 3]** (addresses H6, H7, H8).
- PII classified before any encryption decision; field-level encryption only where justified; TLS in transit.
- Input validation and parameterized queries; security headers; CORS configured per environment.
- Audit log for sensitive admin actions.
- Dependency and container image scanning in CI; secrets never committed to the public repositories; seed credentials are development fixtures only.

## 9. Operational requirements

- Structured logs with a request ID that is propagated to responses and jobs (fixes M4).
- Health, readiness and liveness endpoints.
- Metrics, tracing, logs and queue monitoring in a self-hosted stack (no separate error-tracking server at first); important events also stored in PostgreSQL (`system_events`); business analytics kept separate [HLA sections 14 and 14.1a].
- Controlled database migrations, not run by every application instance.
- Graceful shutdown and configuration through environment variables, documented in a reference.
- Environment separation: development, test, staging and production profiles, even though deployment is out of scope.
- Backup and restore procedure with a documented restore test (against the RPO/RTO).
- Runbooks for the main failure modes (webhook failures, stuck holds, queue backlog, email failures).

## 10. Seed and test data (separated, per the master prompt)

| Kind | Content | Where it may exist |
|---|---|---|
| Production initialization | Venue record, default opening hours, the initial court types; no users, no credentials | All environments |
| Development seed | Admin and player accounts with documented dev passwords, sample courts and bookings | Local development only |
| Test fixtures | Created per test; no shared mutable state | Test code only |

Development seed (decided, D-028; illustrative, admin-editable): two court types, **Outdoor** at 250,000 IDR/hour and **Indoor** at 350,000 IDR/hour, with four courts (Court 1 and 2 outdoor, Court 3 and 4 indoor). Default hours: weekdays 07:00-22:00, weekends 07:00-23:00. The legacy ALPHA/BETA prices are not reused.

## 11. Open questions and assumptions requiring confirmation

### Resolved questions
1. Court types and prices: two types, different prices, at least two courts (D-028).
2. Default opening hours: weekdays 07:00-22:00, weekends 07:00-23:00, admin-configurable (D-028).
3. Hold and payment window: default 24 hours, configurable (D-027).
4. Midtrans sandbox account and keys: available. Keys go into local environment files only, never into chat or the public repositories.
5. Google SMTP: available. Same handling for the App Password and sender settings.

### Open questions
1. First-admin creation mechanism (FR in section 2, D-030). HLA proposes a `create-admin` command in the same image. Pending your decision (HLA section 21, item 12).
2. FR-A8 (limited access for unverified users) is my proposal from the audit.

Resolved: mistaken walk-ins stay in place, with a confirmation step on the walk-in form (approved with the specification, D-032).

### Assumptions
- A1 Maintenance blocks cannot overlap existing active bookings (FR-C5).
- A2 Deactivating a court leaves existing bookings intact (FR-C6).
- A3 Max 2 concurrent unpaid holds per player (FR-B8). With 24-hour holds this limit matters more, and I recommend keeping it.
- A4 Payment window equals the hold; the 24-hour default is the user's suggestion and I proposed the 1-hour cap before the start. Late payment on an expired hold is handled per FR-P10.
- A6 Admins are created outside the public API (now confirmed, D-030).
- A7 `COMPLETED` handling is deferred to the LLD.
- A9 `audit_log` is kept indefinitely (no purge). `system_events` is purged after 180 days (a proposal, not legal advice).

## 12. Carried forward

Phase 3 proposed answers for framework, authentication, queue, Snap, double-booking mechanism, payment-after-expiry handling and the frontend approach (see the HLA). Still open for the LLD: enabled payment methods, whether `COMPLETED` is stored or derived, and table-level details. First-admin creation awaits your decision (HLA section 21, item 12).
