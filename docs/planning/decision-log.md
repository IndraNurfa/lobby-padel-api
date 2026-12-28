# Decision Log

Each entry records the decision, context, alternatives, recommendation, final decision, rationale and consequences. Significant architectural decisions will also get an ADR.

| ID | Decision | Status |
|---|---|---|
| D-001 | Rewrite the backend in Go; the NestJS code is a behavior reference only | Decided |
| D-002 | Legacy repositories stay untouched | Decided |
| D-003 | New, separate backend and frontend repositories | Decided |
| D-004 | New repositories are created at the start of Phase 6 | Decided |
| D-005 | Frontend starting point is decided after the assessment | Decided |
| D-006 | Project goal is a shippable, impactful product, not a display piece | Decided |
| D-007 | Midtrans sandbox only | Decided |
| D-008 | Currency is IDR; venue timezone is Asia/Jakarta | Decided |
| D-009 | Product direction is a single venue, built tenant-ready | Decided |
| D-010 | Booking and payment flow | Decided |
| D-011 | Cancellation and refund policy | Decided |
| D-012 | Roles | Decided |
| D-013 | Pricing model | Decided |
| D-014 | Slots and operating hours | Decided |
| D-015 | No rescheduling in the first release | Decided |
| D-016 | Accounts and authentication features | Decided |
| D-017 | Email notifications | Decided |
| D-018 | Admin capabilities and audit log | Decided |
| D-019 | Business analytics | Decided |
| D-020 | Data and privacy | Decided |
| D-021 | Operational targets | Decided |
| D-022 | Refunds are handled manually, outside the system, but recorded in it | Decided |
| D-023 | Operating hours configuration | Decided |
| D-024 | Manual refund tracking | Decided |
| D-025 | Walk-in customers | Decided |
| D-026 | A verified account is required to book | Decided |
| D-027 | Hold window is 24 hours by default and configurable | Decided |
| D-028 | Seed prices and default hours | Decided |
| D-029 | External accounts available | Decided |
| D-030 | Admins are never created through the public API | Decided |
| D-031 | Account deletion is soft delete only (superseded by D-034) | Superseded by D-034 |
| D-032 | Offline-paid walk-in bookings cannot be cancelled | Decided |
| D-033 | WCAG goal removed | Decided |
| D-034 | No account deletion feature | Decided |
| D-035 | Important events stored in PostgreSQL | Decided |
| D-036 | Token validity checked against server state, token value stored | Decided |
| D-037 | Application-layer payload encryption deferred | Decided |
| D-038 | Email verification and reset tokens live in Redis only | Decided |
| D-039 | Payment history | Decided |
| D-040 | Email templates, financial ledger, user status | Decided |
| D-041 | Late payments: alert and tell the player, no automatic action | Decided |
| D-042 | MongoDB is allowed as a later addition if needed | Decided (not in the first release) |
| D-044 | Phase 4 design choices (eight answers) | Decided |
| D-045 | LLD approved, 75-minute lead time, English UI | Decided |
| D-046 | Alone for planning, orchestration for development | Decided |
| D-047 | Roadmap approved | Decided |
| D-048 | PR per feature, small commits, nothing direct to main | Superseded in part by D-049 |
| D-049 | One PR per milestone (not per feature), small commits kept | Decided |
| D-050 | M3 availability, court visibility and minimum hold rules | Decided |
| D-053 | A walk-in may start in the hour already running | Decided |
| D-054 | An admin can reverse a refund wrongly marked paid | Decided |
| D-055 | Refunds are paid outside the system, which only records them | Decided |
| D-056 | A player cannot cancel a paid booking | Decided |
| D-043 | HLA approved with all 13 recommended decisions | Decided |

## D-001: Rewrite the backend in Go; the NestJS code is a behavior reference only

- **Context:** The existing backend is NestJS + Prisma (TypeScript). The target stack is Go + GORM.
- **Alternatives:** Port incrementally; keep NestJS and improve it; clean rewrite in Go.
- **Recommendation:** Clean rewrite, using the old code only to extract behavior (booking, session and pricing rules).
- **Final decision:** Clean rewrite in Go.
- **Rationale:** The target stack differs, and the old code has structural problems (see the Phase 1 assessment) that a port would carry over.
- **Consequences:** No code is reused. Business rules must be re-derived and confirmed in Phase 2. No data migration (fresh database).

## D-002: Legacy repositories stay untouched

- **Context:** The two existing GitHub repositories carry bootcamp history.
- **Alternatives:** Rebuild in place on `main` after tagging `legacy-v0`; new repositories.
- **Recommendation (first proposed):** Tag `legacy-v0` and rebuild in place.
- **Final decision (user):** Keep the legacy repositories exactly as they are: no tags, no branches, no changes. They are read-only references.
- **Rationale:** Preserves the original work and keeps the new project independent.
- **Consequences:** The assessment clones them only into a scratch location.

## D-003: New, separate backend and frontend repositories

- **Context:** Backend and frontend must stay in separate repositories.
- **Final decision:** Two new repositories. Proposed names `lobby-padel-api` and `lobby-padel-web`, both public.
- **Consequences:** Public repositories mean no secrets and no real credentials may ever be committed. Seed passwords must be documented development fixtures.
- **Open:** Final names and visibility to be confirmed before creation.

## D-004: New repositories are created at the start of Phase 6

- **Context:** Phases 0–5 allow only reading and planning documents.
- **Final decision:** Create the repositories when implementation begins, after roadmap approval. Creating them is an outward-facing action and needs explicit approval at that time.
- **Consequences:** Planning documents live in `/Volumes/FD/Lobby-Padel/docs/planning/` until then and are copied into the new repositories later.

## D-005: Frontend starting point is decided after the assessment

- **Context:** The existing frontend already uses most of the target stack.
- **Final decision:** Do not decide yet. The Phase 1 assessment gives observations (section 9). The keep/refactor/rebuild decision is made after requirements are settled.
- **Consequences:** The frontend work scope stays open through Phase 2–3.

## D-006: Project goal is a shippable, impactful product, not a display piece

- **Context:** The user wants the project to be enhanced and made production-ready, with real impact rather than portfolio display only.
- **Final decision:** "Production-ready" means ready to ship to a real venue (correct bookings, real payment flow in sandbox, tests, observability, runbooks). Deployment itself stays out of scope.
- **Consequences:** Correctness and operability take priority over feature count.

## D-007: Midtrans sandbox only

- **Final decision (user):** Sandbox only for build and demo. Production keys are a documented configuration switch, not part of this scope.

## D-008: Currency is IDR; venue timezone is Asia/Jakarta

- **Final decision (user, amended):** IDR (whole rupiah, no decimals). Venue timezone `Asia/Jakarta`. The user wants times stored as GMT+7 because that is the timezone in use. Implementation: `timestamptz` columns with the database and session timezone set to `Asia/Jakarta`, and ISO 8601 with a `+07:00` offset in the API. PostgreSQL still keeps the absolute instant internally; the rule is that nothing is ever stored or sent without an explicit offset.
- **Caveat:** Indonesia has no daylight saving, so a fixed +07:00 is safe for WIB. If multi-venue is built, venues in WITA or WIT need a per-venue timezone.
- **Rationale:** The legacy `Asia/Bangkok` setting was inconsistent with the rest of the project and caused the availability bug (assessment C2).

## D-009: Product direction is a single venue, built tenant-ready

- **Alternatives:** Single venue; multi-venue SaaS ("B-lite", one shared Midtrans account, no commissions); marketplace.
- **Final decision (user):** Single venue, tenant-ready (`venue_id` and venue settings in the model). Multi-venue (B-lite) is a stretch milestone after the core is complete.
- **Consequences:** Marketplace is out of scope. Real settlement to separate venues is a documented limitation if B-lite is built.

## D-010: Booking and payment flow

- **Final decision (user, amended by D-027):** A player booking is held as `PENDING_PAYMENT` (window per D-027), confirmed automatically by a verified Midtrans webhook, and released if unpaid. Admins create walk-in bookings that are confirmed directly. The manual admin-confirm step for player bookings is removed.
- **Consequences:** Needs slot holds with expiry, webhook verification and idempotency, and a payment state machine.

## D-011: Cancellation and refund policy

- **Final decision (user):** Player cancel: full refund more than 24 hours before the start, none after. Admin cancel: any booking, full refund.
- **Open:** Refund mechanics per Midtrans payment method, to be verified in Phase 3.

## D-012: Roles

- **Final decision (user):** Two fixed roles, Player and Admin, defined in code (no roles table).

## D-013: Pricing model

- **Final decision (user, accepted):** Price per court type per hour, whole IDR. Immutable price snapshot per booking. A price change applies only to new bookings. Peak pricing, promo codes and memberships are out of scope; the pricing schema stays extensible.

## D-014: Slots and operating hours

- **Final decision (user, modified):** Fixed 1-hour slots, bookable as consecutive blocks. Operating hours are **configurable by an admin**, with **separate hours for weekdays and weekends**. Proposed limits (accepted): at most 3 consecutive hours per booking, bookings up to 30 days ahead, none in the past.
- **Open:** Exact shape of the hours configuration (see the round 3 questions).

## D-015: No rescheduling in the first release

- **Final decision (user, accepted):** A player cancels and rebooks. Rescheduling is a future improvement.

## D-016: Accounts and authentication features

- **Final decision (user, accepted):** Email verification and password reset by email. No social login, no 2FA. Passwords: at least 8 characters, checked against a short common-password list.

## D-017: Email notifications

- **Final decision (user, accepted):** Verify email, reset password, booking confirmed, payment expired, booking cancelled with refund status, and a reminder 24 hours before start. No admin-facing emails.

## D-018: Admin capabilities and audit log

- **Final decision (user, accepted):** Court and court-type CRUD and deactivation, price edits, all-bookings view with filters and payment status, walk-in bookings, cancel any booking, maintenance/event blocks. Sensitive admin actions go to an audit log (actor, time, action).

## D-019: Business analytics

- **Final decision (user, accepted):** Bookings and revenue over time, court utilization, cancellation and expiry rates, peak hours. Computed from PostgreSQL; no separate analytics store.

## D-020: Data and privacy

- **Final decision (user, accepted, deletion part superseded by D-031):** Minimal PII (email, name, optional phone). Account deletion originally anonymized personal fields and kept financial records. Retention placeholder of 5 years (not legal advice, to be revisited). Field-level encryption only for classified sensitive fields. No card data on our servers.

## D-021: Operational targets

- **Final decision (user, accepted):** Design targets: 99.5% monthly API availability, p95 under 300 ms for normal reads, RPO 15 minutes (PostgreSQL point-in-time recovery), RTO 4 hours. Targets, not promises.

## D-022: Refunds are handled manually, outside the system, but recorded in it

- **Context:** D-011 set the policy (player full refund more than 24 hours before start; admin cancel full refund).
- **Final decision (user):** The refund itself is performed manually by an admin outside the application. The system records that a refund is owed and its outcome. No automated Midtrans refund call.
- **Consequences:** Removes the refund-API dependency and the per-payment-method uncertainty. A refund-tracking record is still required (see round 3 questions).

## D-023: Operating hours configuration

- **Final decision (user, accepted):** One admin-set open/close time for weekdays and one for weekends, stored with the venue. One-off closures use maintenance blocks (no holiday calendar). Changing hours does not cancel existing bookings. Schema allows per-day hours later.

## D-024: Manual refund tracking

- **Final decision (user, accepted):** A refund record (amount from the price snapshot, reason, status `REFUND_PENDING` / `REFUNDED` / `NOT_ELIGIBLE`) is created when a paid booking is cancelled. The admin refunds in the Midtrans dashboard and marks it `REFUNDED` with a reference and note. Player emails at cancellation and at refund. The admin dashboard lists pending refunds. Cancelling an unpaid hold creates no record.

## D-025: Walk-in customers

- **Final decision (user, accepted):** Walk-in bookings store only a customer name and optional phone, with no account. They are marked admin-created and paid offline; the admin records the payment method.

## D-026: A verified account is required to book

- **Final decision (user, accepted):** No guest checkout. Availability and prices are public.

## D-027: Hold window is 24 hours by default and configurable

- **Context:** The 15-minute proposal does not fit slow payment methods such as bank-transfer virtual accounts.
- **Final decision (user):** Window measured in hours, default 24 hours.
- **Proposed safeguards (awaiting confirmation):** The hold ends no later than 1 hour before the slot starts. No online booking within 1 hour of the start. Keep the limit of 2 concurrent unpaid holds per player.
- **Consequences:** Slots can be blocked longer by unpaid holds, so the cap and the hold limit matter.

## D-028: Seed prices and default hours

- **Final decision (user delegated, accepted):** Two court types with different prices, at least two courts. Dev seed: Outdoor 250,000 and Indoor 350,000 IDR/hour, four courts. Default hours weekdays 07:00-22:00, weekends 07:00-23:00. Illustrative values, editable by the admin.

## D-029: External accounts available

- **Final decision (user):** A Midtrans sandbox account and a Google account for SMTP are available. Secrets are supplied through local environment files and never shared in chat or committed.

## D-030: Admins are never created through the public API

- **Final decision (user):** Public registration creates Players only. Admins are created outside the API (seed or documented command). Mechanism decided in Phase 3.

## D-031: Account deletion is soft delete only (superseded by D-034)

- **Final decision (user):** Deleting an account marks it deleted and blocks login. Nothing is hard-deleted.
- **Consequences:** Email uniqueness must apply to active accounts only. Personal data is kept indefinitely unless a scrub job is added (open question). Supersedes the anonymization part of D-020.

## D-032: Offline-paid walk-in bookings cannot be cancelled

- **Final decision (user):** No one can cancel a walk-in booking.
- **Consequences:** A mistaken walk-in stays in place. The walk-in form needs a confirmation step. Supersedes FR-R7's earlier assumption.

## D-033: WCAG goal removed

- **Final decision (user):** No WCAG target in the requirements. Sensible semantic HTML and keyboard use remain normal engineering practice but are not a stated requirement.

## D-034: No account deletion feature

- **Final decision (user):** Account deletion is dropped from scope. This supersedes D-031 and the deletion part of D-020.
- **Consequences:** No deletion flow, no scrub job, no email-reuse rule. PII retention stays a documented policy question only.

## D-035: Important events stored in PostgreSQL

- **Final decision (user):** Important events are stored in a `system_events` table in addition to OpenTelemetry. `audit_log` is kept indefinitely with no purge. `system_events` is purged after 180 days by the scheduler.
- **Consequences:** Three separate records (audit log, system events, telemetry). Event catalogue is fixed, with no secrets or raw PII in details.

## D-036: Token validity checked against server state, token value stored

- **Final decision (user):** Every request is checked against the `sessions` row (not signature alone), and the token value must match the stored protected form. Fail closed. Redis session denylist removed.
- **Rationale:** Immediate revocation if a token is stolen.
- **Consequences:** One indexed PostgreSQL lookup per request. Stored form is `HMAC-SHA-256` (hash), accepted by the user as a technical detail they do not mind.

## D-037: Application-layer payload encryption deferred

- **Final decision (user):** Payload encryption between browser and backend, with an admin decrypt endpoint, is deferred to after a successful deployment.
- **Consequences:** First release uses TLS plus field-level encryption at rest. Design keeps request and response handling centralised so it can be added later.

## D-038: Email verification and reset tokens live in Redis only

- **Final decision (user):** No `email_tokens` table. Tokens are stored in Redis with a TTL.
- **Consequences:** Single use through an atomic read-and-delete. The verified state itself (`email_verified_at`) is stored in `users`. A Redis outage or loss only means the player requests a new link. Redis is now also holding short-lived auth tokens, so its persistence settings (AOF) matter.

## D-039: Payment history

- **Final decision (user):** Payment status changes are kept as history and shown as a payment history view (player: own payments, admin: all payments with filters and per-payment history).
- **Interpretation:** I read "payment history" as both the stored status-change record and the screens that show it. Please correct me if you meant only one.
- **Consequences:** New `payment_history` table, separate from `payment_events` (raw webhook bodies, never shown to users). Added as FR-P8.

## D-040: Email templates, financial ledger, user status

- **Final decision (user):** (1) A template per email trigger. (2) Money movements are easy to audit and check for cash flow. (3) Users get a status, not just a deleted flag.
- **Interpretation (mine, please correct):** (1) Templates are versioned files in the repository (not editable by admins in the dashboard), plus a delivery record per send. (2) An append-only `ledger_entries` table with a cash-flow view and CSV export, while refunds stay manual. (3) `PENDING_VERIFICATION`, `ACTIVE`, `SUSPENDED`. There is no deleted status because D-034 dropped account deletion.
- **Consequences:** New requirements FR-A7 and FR-R8, new tables `ledger_entries` and `email_deliveries`, a `status` column on `users`.

## D-041: Late payments are only flagged, never acted on automatically

- **Context:** A Midtrans payment can succeed after our hold has expired (delayed settlement, webhook retries, our downtime, clock drift), and the slot may be gone.
- **Alternatives:** Auto-confirm if the slot is free and otherwise auto-create a refund; or only alert.
- **Recommendation (mine):** Auto-handle with a full refund and a safety margin on expiry.
- **Final decision (user):** Only alert and tell the player. No move that could do harm.
- **Consequences:** The payment is recorded truthfully (history, ledger, flagged `LATE_PAYMENT`). The booking is not changed. A `system_events` WARN, a metric and an admin "needs review" list raise it. The player gets an email. An admin resolves it by hand. The resolution tools (for example creating a refund record) are an LLD item. Replaces the earlier FR-P5 proposal.

## D-042: MongoDB may be used in a later step if needed

- **Context:** The user wants the option to use MongoDB later.
- **Alternatives:** Add it now; never add it; keep it as a documented later option.
- **Recommendation:** Keep it as a documented later option. PostgreSQL `jsonb` covers semi-structured data at this scale, and a second database adds backup and operating cost.
- **Final decision (user):** Allowed in a later step if it is needed.
- **Consequences:** Not part of the first release or the current design. If added, booking, payment, refund, ledger, session and user data stay in PostgreSQL. It runs outside the application compose file, needs the user's approval and an ADR at that time, and sits behind a repository port.

## D-044: Phase 4 design choices

- **Final decision (user, 2026-12-20), all with my recommended option:**
  1. NextAuth v4 (stable 4.24.15). v5 is still a beta (5.0.0-beta.32).
  2. `COMPLETED` is derived: a booking stays `CONFIRMED` and counts as completed once its end time has passed. No stored status, no job.
  3. Enabled payment methods: bank-transfer virtual accounts, QRIS and e-wallets (GoPay, ShopeePay). Credit cards disabled.
  4. If Redis is down, login, register and password reset are refused (fail closed). Reads keep working.
  5. Session lifetimes: access token 5 minutes, refresh token 7 days rotated on each use, hard cap 30 days from login.
  6. Failed logins: 5 per 15 minutes per account and IP, then rejected until the window passes. No permanent lockout. Each lockout is a security event.
  7. The optional phone number (players and walk-ins) is encrypted at rest with AES-256-GCM, key from the environment with a key id. Email and name stay plain text.
  8. Late payments (D-041) get two admin actions, each with a required note: "refund owed" (creates a pending refund and ledger entry) and "resolved, no refund".
- **Verified facts used by the LLD:** Gmail SMTP allows 500 messages per rolling 24 hours (personal account). Midtrans Snap starts the expiry of pending payment methods only when the player picks a channel unless `start_time` is sent, so the design always sends `start_time`. Per-method minimum expiry is not documented and must be verified in the sandbox.

## D-043: HLA approved

- **Final decision (user, 2026-12-20):** The Phase 3 HLA is approved, including all 13 decisions in HLA section 21 with my recommended option for each: Gin, Asynq with outbox, one Redis without application cache, Midtrans Snap, auth option C with per-request session checks, frontend rebuild of data and auth layers with ported visuals, contract-first OpenAPI, goose migrations, `deploy/` in the backend repo, real Google SMTP in development (no Mailpit container), no error tracking at first, a `create-admin` command, and limited access for unverified users.
- **Consequences:** ADRs 0001 to 0012 were written in `adr/`. The next step is Phase 4 (LLD). No implementation, repository creation or dependency installation has happened.

## D-045: LLD approved

- **Final decision (user, 2026-12-20):** The Phase 4 LLD (`04-lld/`) is approved, including its changes L1 to L11 and R1.
- **R1 accepted:** online bookings must start at least **75 minutes** from now (was 60), so a hold is never shorter than 15 minutes. FR-B3a updated.
- **Language (my recommendation, accepted by "yes"):** English UI and emails, with Indonesian addable later through a message catalogue.
- **Consequences:** Phase 5 (roadmap) comes next. No implementation, repository creation or dependency installation has happened.

## D-046: Execution model: alone for planning, orchestration for development

- **Context:** The master prompt describes a team of roles. I had treated that as viewpoints and planned to do all work myself.
- **Final decision (user, 2026-12-20):** Planning phases are done by me alone. Development (Phase 6 onward) uses orchestration with role agents.
- **Consequences:** The roadmap has an execution model (section 1a) and a delegation table per milestone. I remain the lead and verify every agent's work myself. Two writers never share files, agents cannot change approved design, and approval gates are unchanged.

## D-047: Roadmap approved

- **Final decision (user, 2026-12-20):** The Phase 5 roadmap (`05-engineering-roadmap.md`) is approved, including the execution model (D-046) and gates G0 to G6.
- **Consequences:** Phase 6 may begin at M0, but gate G0 still requires explicit approval before the two public repositories are created (D-004). No implementation, repository creation or dependency installation has happened yet.

## D-048: Pull requests per feature, small commits, nothing direct to main

- **Final decision (user, 2026-12-20):** During development nothing is committed directly to `main`. Each feature gets a pull request. Commits are small and frequent, not large changes of thousands of lines.
- **Consequences:** The roadmap's working agreements now say so (branching and commits row). Milestones split into several feature PRs. I do not merge PRs myself. Branch protection on `main` is proposed at M0 and needs your yes.

## D-049: One pull request per milestone, small commits kept

- **Context:** CI minutes cost money and every push to an open PR runs the full pipeline (lint, test with Postgres and Redis, build, secret scan). Per-feature PRs multiplied the runs.
- **Final decision (user, 2026-12-20):** A pull request is opened only when a **milestone** (M2, M3, ...) is finished, not for every feature. Inside the milestone, work is still committed little by little, one logical change per commit, as before.
- **Consequences:**
  - One branch per milestone (for example `m2-database`), many small conventional commits, one PR at the end. Still nothing direct to `main`, no force-push to shared branches, and I never merge PRs myself.
  - Before opening the PR I run `make check` (and the integration tests against a throwaway Postgres) locally, so CI is expected to pass on the first run.
  - Push the branch only when needed (backup or handoff). The CI workflow runs on `pull_request` and on push to `main`, not on plain branch pushes, so pushing commits costs nothing until the PR exists.
  - Review size: a milestone PR is large, so the commit history is the review aid. Generated code, lockfiles and migrations stay in their own commits.
  - D-048 still holds for everything except "a PR per feature". The 7 M1 PRs already open stay as they are.

## D-050: M3 availability, court visibility and minimum hold

- **Context:** M3 needed three rules the design did not spell out.
- **Final decision (user, 2026-12-24):** (1) Availability shows past hours, and hours starting sooner than the minimum online lead time, as unavailable. (2) A court is bookable only when both the court and its court type are active. (3) Venue settings must keep `min_online_lead_minutes >= hold_end_before_start_minutes + 15`, so a hold lasts at least 15 minutes.

## D-051: Passwords are rejected by pattern, not by a list

- **Context:** LLD 04 section 3 asked for an embedded list of about 10,000 common passwords.
- **Final decision (user, 2026-12-24):** no list. Reject by pattern: one short unit repeated, a straight or keyboard run, a well-known word with only digits or symbols around it (simple look-alikes such as `@` for `a` included), or the user's own email or its name part. Length stays 8 to 128. The error code stays `PASSWORD_TOO_COMMON`.
- **Consequences:** fewer weak passwords are caught than with a list (a common password with no pattern, such as `trustno1`, is accepted). Login rate limits still slow guessing. A list can be added later without changing the API.

## D-052: A password change ends every session

- **Context:** LLD 05 section 3.3 kept the current session, with rotated tokens, after a password change.
- **Final decision (user, 2026-12-24):** a password change revokes all sessions, the current one included. `POST /v1/me/password` answers `204` and the user logs in again. Logout still ends only the current session.
- **Consequences:** the web app must sign the user out and show the login page after a password change.

## D-053: A walk-in may start in the hour already running

- **Context:** LLD 03 section 3.8 refused any past start for walk-ins, so a customer arriving at 10:05 could not take the 10:00 slot.
- **Final decision (user, 2026-12-24):** the desk may book a walk-in starting in the current hour, until that hour ends. Earlier hours stay refused. Online bookings are unchanged.
- **Consequences:** the full hour is charged, with no proration. The booking is in progress as soon as it is made.

## D-054: An admin can reverse a refund wrongly marked paid

- **Context:** the roadmap mentioned ledger `REVERSAL` entries, but no endpoint wrote one.
- **Final decision (user, 2026-12-28):** add an admin reversal of a refund marked paid by mistake, built with M9.
- **Consequences:** the refund waits again, the ledger gets a `REVERSAL` entry, the audit log keeps the old reference.

## D-055: Refunds are paid outside the system, which only records them

- **Context:** FR-R5 said refunds are done in the Midtrans dashboard, which cannot refund bank virtual accounts.
- **Final decision (user, 2026-12-28):** disbursing money is out of scope. The system only notes that a refund was paid, to keep the bookkeeping easy.
- **Consequences:** all payment methods stay. No payer bank details are collected. The admin contacts the customer and pays by any means.

## D-056: A player cannot cancel a paid booking

- **Context:** D-011 let a player cancel a paid booking in the system, with a full refund more than 24 hours before the start.
- **Final decision (user, 2026-12-28):** replaces the player part of D-011. A player cancels only before paying. After that the player contacts the venue (for example by WhatsApp), an admin cancels, the system notes the refund, and it is paid by hand.
- **Consequences:** an admin cancel still owes a full refund. The 24-hour cutoff and `NOT_ELIGIBLE` no longer apply to new cancellations.
