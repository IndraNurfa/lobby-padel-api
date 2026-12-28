# Phase 5: Engineering Roadmap

Status: **approved by the user on 2026-12-20** (D-047). Phase 6 may start at M0 after gate G0. Nothing in this roadmap has been started. Development uses orchestration with role agents (section 1a). Approval authorizes Phase 6 to begin at milestone M0, which includes creating the two new public repositories (D-004), and I will still ask at the gates marked below.

Inputs: the approved HLA (D-043), ADRs 0001 to 0012, the approved LLD (D-045), the requirements, and the decision log.

## 1. Working agreements

| Topic | Agreement |
|---|---|
| Repositories | `lobby-padel-api` and `lobby-padel-web`, both new and public. The legacy repositories are never touched (D-002). Created at M0 with your explicit approval (D-004) |
| Branching and commits [Confirmed D-048, changed by D-049] | **Nothing is ever committed or pushed directly to `main`.** Each milestone gets one branch and one pull request, opened when the milestone is finished (D-049, to limit CI cost). Inside the milestone, work is committed feature by feature in small steps. Commits are small and frequent: one logical change each, typically well under 300 changed lines, with its tests in the same commit or the one right after it, and conventional commit messages. Large generated files (OpenAPI codegen output, lockfiles) and migrations go in their own commits so they do not hide real changes. The commit history is the review aid for the milestone PR. No force-push to shared branches. I do not merge PRs myself: you merge, or you tell me to. Agents follow the same rules |
| Secrets | Local environment files only (git-ignored), never in chat, never committed. gitleaks runs in a pre-commit hook and in CI from M0 |
| Infrastructure | PostgreSQL and Redis are provided by you, outside the application compose file. Observability is self-hosted outside it too. No extra container without your approval |
| Repository protection | At M0, I propose enabling branch protection on `main` (pull request required, CI must pass, no force-push). Changing repository settings needs your yes at that point |
| Reporting | After every milestone: what was built, files and modules touched, tests run and their results, what is left, open issues. Nothing is called done without evidence (commands run and output) |
| Design changes | If implementation shows a design problem, I stop the affected work, explain it, present alternatives and ask. I do not change approved architecture silently |
| Sizing | Relative: **S** about a day of focused work, **M** a few days, **L** about a week or more. No calendar dates, because I do not know your available time |
| Scope discipline | No features outside the approved requirements. Deferred items stay deferred: MongoDB, payload encryption (D-037, D-042), multi-venue (stretch S1), automatic refunds |

### Approval gates (I stop and wait for you)

| Gate | After | Why |
|---|---|---|
| G0 | Before M0 | Creating public repositories is outward-facing |
| G1 | M2 | Schema review before code builds on it |
| G2 | M5 | Auth and security review |
| G3 | M8 | Booking, payment and money flows review |
| G4 | M12 | All features complete, before hardening |
| G5 | M16 | Local images and Helm chart ready |
| G6 | M18 | Release candidate. **Publishing images to GHCR needs a separate explicit approval** |

Between gates I report and continue, and you can interrupt at any time.

## 1a. Execution model [Confirmed D-046]

- **Planning phases (0 to 5):** I worked alone, wearing each role's viewpoint. Done.
- **Development (Phase 6 onward):** orchestration. I act as the lead and coordinate role agents. I do the correctness-critical backend myself, and delegate independent or review work to role agents.

Rules:
1. Each agent gets a written brief: the milestone, the files it may touch, the LLD sections that bind it, the tests it must pass, and what it must not change (architecture, decisions, other agents' files).
2. **Two writers never touch the same files.** Frontend and backend are separate repositories, so they do not collide. Agents working in the same repository use separate branches or worktrees.
3. An agent cannot change an approved design. If it finds a problem, it stops and reports, and I bring it to you.
4. **I verify, I do not trust.** I read the diff and run the tests, linters and checks myself before accepting any agent's work. Reports to you state what I ran and what I did not.
5. Reviews are independent: the security reviewer and QA agents check code they did not write.
6. Your approval gates (G0 to G6) are unchanged. An agent never creates repositories, publishes images, pushes to GHCR, deploys, or handles your secrets.
7. Secrets stay in your local env files. Agents are told the variable names, never the values.

| Milestone | Owner | Delegated to role agents |
|---|---|---|
| M0 Repositories and environment | Lead | none (outward-facing, needs your gate) |
| M1 Backend foundation | Lead | QA agent: unit tests for crypto and config edge cases |
| M2 Database and migrations | Lead | QA agent: constraint and privilege test suite. Reviewer: schema review before G1 |
| M3 Venue and availability | Lead | QA agent: calendar table tests |
| M4 Jobs, outbox and email | Lead | Technical writer agent: email template copy. QA agent: crash-recovery tests |
| M5 Identity and auth | Lead | **Security reviewer agent** before G2 |
| M6 Booking core | Lead | QA agent: concurrency and property tests |
| M7 Payments | Lead | QA agent: fake Midtrans server and webhook tests. **Security reviewer agent** |
| M8 Refunds and ledger | Lead | QA agent: invariant tests. **Security reviewer agent** before G3 |
| M9 Admin features | Lead | QA agent: analytics and authorization sweep |
| M10 Web foundation | **Frontend agent** | Lead reviews the auth and proxy code line by line |
| M11 Player UI | **Frontend agent** | QA agent: Playwright flows |
| M12 Admin UI | **Frontend agent** | QA agent: Playwright flows |
| M13 Observability | **DevOps and SRE agent** | Lead reviews alert rules against the LLD |
| M14 Security and performance | Lead | **Security reviewer agent**, QA agent for k6 |
| M15 CI/CD | **DevOps and SRE agent** | Lead reviews workflows |
| M16 Docker and Kubernetes design | **DevOps and SRE agent** | Security reviewer agent for image and chart review |
| M17 Documentation | **Technical writer agent** | Lead verifies every command and example |
| M18 Verification | Lead | Independent reviewer agents for each checklist area |

## 2. Global Definition of Done (every milestone)

1. Code follows the approved HLA and LLD, or the deviation was approved.
2. The milestone's acceptance criteria are met and shown with evidence.
3. Unit and integration tests for the new behavior pass locally and in CI. Critical invariants have their named tests from `04-lld/09-testing-migration.md`.
4. Linters, formatters, type checks and the generated-code drift check pass.
5. No secrets in the diff (gitleaks clean). No new warnings from `govulncheck` or `npm audit` at high severity.
6. The OpenAPI file is updated first when the API changes, and the generated code is committed.
7. Documentation touched by the change is updated (README, environment reference, ADR if a significant decision was made).
8. The change was reviewed by me running through the diff, and the report to you lists what was and was not verified.

## 3. Dependency overview

```mermaid
flowchart LR
  M0 --> M1 --> M2 --> M3
  M2 --> M4[M4 jobs and email]
  M3 --> M5[M5 auth]
  M4 --> M5
  M5 --> M6[M6 booking core]
  M3 --> M6
  M6 --> M7[M7 payments]
  M7 --> M8[M8 refunds and ledger]
  M8 --> M9[M9 admin features]
  M3 --> M10[M10 web foundation]
  M5 --> M10
  M10 --> M11[M11 player UI]
  M6 --> M11
  M7 --> M11
  M9 --> M12[M12 admin UI]
  M11 --> M12
  M1 --> M13[M13 observability]
  M12 --> M14[M14 security and performance]
  M13 --> M14
  M14 --> M15[M15 CI/CD completion]
  M15 --> M16[M16 Docker and Kubernetes design]
  M16 --> M17[M17 documentation]
  M17 --> M18[M18 verification and release candidate]
```

The web foundation (M10) can start in parallel once the auth and venue endpoints exist in the OpenAPI file. Observability (M13) groundwork (logging, metrics, tracing hooks) is built into M1; M13 adds dashboards, alerts and collector configuration.

## 4. Milestones

### M0. Repositories and development environment (S) [Gate G0 before starting]
- **Objective:** Two empty-but-working repositories with CI, tooling and a documented local setup.
- **Scope:** Create `lobby-padel-api` and `lobby-padel-web` on GitHub (public, after your approval). Go module and Next.js project skeletons. Makefile or task runner. Linters and formatters (`golangci-lint`, `gofmt`, ESLint, Prettier, TypeScript strict). Pre-commit hooks (gitleaks). `.gitignore` for env files. `.env.example` files with names only. A baseline GitHub Actions workflow (lint, build, test, secret scan) in each repository. Copy the planning documents and ADRs into `docs/`.
- **Dependencies:** your approval (G0), the setup checklist in section 6.
- **Deliverables:** two repositories, passing CI on an empty test suite, a README with the local setup steps.
- **Testing:** CI green. A deliberate fake secret is caught by gitleaks, then removed.
- **Acceptance:** a new clone builds and tests with the documented commands; CI runs on a pull request; no secret or env file is tracked.
- **Risks:** accidentally committing a secret (mitigated by hooks and CI); repository names taken (fallback names proposed to you).

### M1. Backend foundation (M)
- **Objective:** The platform layer every module uses.
- **Scope:** `platform` package: config loading with startup validation (refuse without secrets), `slog` JSON logging with redaction, request id middleware, error type and RFC 9457 mapper, `clock`, DB connection and `WithTx`, Redis client, health endpoints, graceful shutdown, OpenTelemetry and Prometheus hooks, rate-limit helper, crypto helpers (HMAC, AES-GCM with key ids), Argon2id wrapper, the OpenAPI file skeleton with `oapi-codegen` wired into the build and a CI drift check. Dependency-rule lint (no cycles, no GORM outside repositories).
- **Dependencies:** M0.
- **Deliverables:** a runnable `api` role serving `/healthz`, `/readyz`, `/metrics` and one example generated route; config reference table.
- **Testing:** unit tests for config validation, redaction, error mapping, crypto round trips (wrong key id, tamper, AAD mismatch), clock; integration test for readiness against the external PostgreSQL and Redis.
- **Acceptance:** the process refuses to start with a missing secret; `/readyz` fails when Redis is stopped; logs contain a request id and no sensitive keys.
- **Risks:** over-building the platform. Mitigation: only what the LLD names.

### M2. Database and migrations (M) [Gate G1 after]
- **Objective:** The complete schema from the LLD, owned by migrations.
- **Scope:** goose migrations 0001 to 0010 (extensions, all tables, exclusion constraint, checks, indexes, append-only triggers and grants, analytics views), three database roles, the `migrate` role entry point, the schema version check at API start, `cli seed --profile init`.
- **Dependencies:** M1, an external PostgreSQL you provide with the ability to create roles and the `btree_gist` and `citext` extensions.
- **Deliverables:** migrations, a schema-verification test, seed definitions, a short DB runbook.
- **Testing:** apply from empty to latest and verify objects exist; **exclusion-constraint tests** (overlap, adjacency, block versus booking); check-constraint tests (price math, whole hours, status rules); append-only tests as the app role (`UPDATE` and `DELETE` fail); migrate role versus app role privileges.
- **Acceptance:** all tests pass on a clean database; the app role cannot run DDL or modify append-only tables.
- **Risks:** PostgreSQL privileges on your instance (mitigation: the setup checklist verifies them first); a constraint mistake discovered late (that is why the gate is here).

### M3. Venue, courts, calendar and availability (M)
- **Objective:** Venue configuration and the read side of booking.
- **Scope:** `venue` module (settings, weekday and weekend hours, court types, courts, maintenance blocks, `Calendar`), public `GET /venue`, `/courts`, `/availability`, admin CRUD with audit entries (court types and prices, courts, hours, hold window, blocks), the `audit` module (`audit_log` writer), admin authorization stub (real auth arrives in M5, so tests use a test-only identity provider).
- **Dependencies:** M2.
- **Deliverables:** endpoints in the OpenAPI file, generated types, `Calendar` library with table tests.
- **Testing:** calendar tests (weekday and weekend, closing hour, midnight, +07:00 round trip); availability ignores expired holds; hours change leaves existing data intact; every mutating admin action writes an audit row.
- **Acceptance:** availability for a date returns the correct slots from the configured hours; price and hours changes are audited; block creation conflicts with an existing claim.
- **Risks:** time bugs. Mitigation: all local-time logic is in `Calendar` and heavily table-tested first.

### M4. Jobs, outbox and email infrastructure (L)
- **Objective:** Reliable asynchronous work and email sending.
- **Scope:** outbox writer and relay, Asynq server in `worker`, `scheduler` role with the advisory lock and loops (relay, housekeeping skeletons), `notification` module: `Mailer` port, `go-mail` SMTP implementation, template engine with all nine templates (HTML and text) and the preview command, `email_deliveries` with dedupe keys, `email:send` and `email:send_secret` tasks, retry and dead-letter handling, `EMAIL_DEV_ALLOWLIST` guard, quota check, system events writer (`system_events`, catalogue constants).
- **Dependencies:** M2 (tables), M1 (platform); Redis and Google SMTP credentials for the live check (the fake mailer is used in automated tests).
- **Deliverables:** worker and scheduler running, templates rendered, a live test email to an allow-listed address.
- **Testing:** outbox crash recovery (commit then kill before enqueue), duplicate enqueue harmless, dedupe key prevents a second email, retries with backoff using a fake mailer, scheduler lock (two instances, one active), every template renders with sample data, redaction of logs.
- **Acceptance:** an email requested inside a transaction is delivered once; a failing mailer ends in `FAILED` with a `JOB_DEAD_LETTER` and `EMAIL_FAILED` event; a real email arrives from Google SMTP.
- **Risks:** Asynq stuck-task reports (timeouts, idempotency, alerts, River fallback ADR 0004); Gmail policy changes or App Password problems (the `Mailer` port allows another provider).

### M5. Identity and authentication (L) [Gate G2 after]
- **Objective:** Accounts and the revocable session model from the LLD.
- **Scope:** `identity` module: register, verify email, resend, login, refresh with rotation and reuse detection, logout and logout-all, password forgot, reset and change, profile, session list and revoke, user status rules, per-request session check middleware (fail closed), role-based authorization helper, rate limits with the Redis-down behavior, `cli create-admin`, `cli seed --profile dev`, phone encryption, email tokens in Redis.
- **Dependencies:** M3 (authorization helper replaces the test identity), M4 (email), M1 (crypto, rate limit).
- **Deliverables:** auth endpoints and middleware, CLI commands, the environment reference for secrets.
- **Testing:** the whole "Auth and sessions" table in `04-lld/09-testing-migration.md`: revoked session fails on the next request, token value must match the stored HMAC, old access token dies at refresh, reuse after the grace window revokes, 409 inside the window, suspension, pending-user limits, identical timing and messages for unknown email, reset revokes all, Redis-down refusal, missing secrets at startup, authorization table for every endpoint.
- **Acceptance:** all of the above pass; a manual walk-through (register, verify by real email, login, refresh, logout, reset) works; no token or password in logs.
- **Risks:** subtle auth bugs. Mitigation: the review gate G2, plus a focused security pass (section 5 of M14 re-checks it).

### M6. Booking core (L)
- **Objective:** Correct holds and the booking state machine.
- **Scope:** `booking` module: create booking (all validation, idempotency, price snapshot, expired-claim release, claims), list and detail with ownership checks, derived `phase`, cancel (without refunds yet: the refund hook is a no-op interface until M8), walk-in creation (confirmation field, offline payment record), `expire_holds` loop, booking history, hold limit, outbox emails for expiry and cancellation.
- **Dependencies:** M3, M4, M5.
- **Deliverables:** booking endpoints, state machine function with its table, scheduler loop.
- **Testing:** the whole "Booking and concurrency" table: 20 concurrent bookings of one slot yield exactly one success, overlap and adjacency, block versus booking in both orders, expired hold replaced, hold limit under concurrency, idempotency (same, different and concurrent), the 75-minute lead time and `min(now + window, start - 1 h)` table, horizon and hours, price snapshot after a price change, hours change leaves bookings untouched.
- **Acceptance:** zero double bookings in a repeated concurrency test run (at least 100 iterations); every state transition in the LLD table works and every other one is refused.
- **Risks:** deadlocks or lock contention under load (verified again in M14 with k6).

### M7. Payments (L)
- **Objective:** Midtrans sandbox payments, correctly and idempotently.
- **Scope:** `payment` module: Midtrans client behind a port (create Snap transaction with `start_time`, `page_expiry` and the enabled methods, status, cancel), payment initiation endpoint, webhook with signature check, amount check, event storage, transition function, booking confirmation, late-payment handling (all four reasons), `payment_history`, ledger `PAYMENT_RECEIVED` entries (the ledger writer arrives here as a small part of `refund`), `payment:cancel_midtrans` and `payment:reconcile` tasks, the reconciliation loop, player payment history endpoint, a fake Midtrans test server.
- **Dependencies:** M6, M4, Midtrans sandbox keys, a public tunnel URL for the real sandbox check.
- **Deliverables:** payment endpoints, webhook, reconciliation, fake Midtrans, sandbox verification notes (the **[To verify]** items: method identifiers, per-method expiry limits, order id rules).
- **Testing:** the whole "Payment and webhook" table, including duplicates, concurrent duplicates, stale and out-of-order notifications, wrong signature and amount, unknown order, settlement after expiry or cancellation or for an already-expired payment, reconciliation repairing a missed webhook, and the `404` never-used case. A real sandbox payment end to end.
- **Acceptance:** a sandbox payment confirms the booking and sends the email exactly once; every late-payment path flags and alerts with the booking untouched.
- **Risks:** sandbox behavior differs from documentation (the verification notes record it and the design is adjusted with your approval); tunnel instability (reconciliation covers missed webhooks).

### M8. Refunds, ledger and finance (M) [Gate G3 after]
- **Objective:** Manual refund tracking and the audit-friendly ledger.
- **Scope:** `refund` module: refund creation inside cancellation (player rule at 24 hours, admin rule), `NOT_ELIGIBLE`, resolve with reference, ledger entries for owed, paid and reversal, late-payment review actions, pending-refunds list, cash flow summary and CSV export, ledger invariant check loop and metric, the cancellation emails with refund status, the `refund_completed` email.
- **Dependencies:** M6, M7.
- **Deliverables:** refund and ledger endpoints, CSV export, invariant check.
- **Testing:** the whole "Cancellation, refund, ledger" table: 24h01m versus 23h59m, admin always full, walk-in never cancellable, cancel after start, resolve twice, invariants after every scenario, append-only enforcement, review actions create or skip refunds exactly once.
- **Acceptance:** cash flow and outstanding refunds are correct sums after a scripted scenario of payments, cancellations and refunds; the invariant check passes.
- **Risks:** money correctness. Mitigation: property-style tests over random scenario sequences checking the invariants.

### M9. Admin features completion (M)
- **Objective:** Everything else the admin API needs.
- **Scope:** user list and suspend, reactivate and revoke sessions (with audit), analytics endpoints and views, audit log and system events read endpoints, all remaining list filters and pagination, the remaining housekeeping loops (cleanup, purges, quota), OpenAPI completeness check.
- **Dependencies:** M5, M8.
- **Deliverables:** complete OpenAPI file, analytics queries.
- **Testing:** analytics against a seeded dataset with known expected numbers, suspension revokes sessions immediately, purge jobs delete only what they should (and record themselves), every endpoint in the authorization table, pagination bounds.
- **Acceptance:** the OpenAPI contract is validated against the running API for all endpoints; analytics figures match hand-computed values.
- **Risks:** slow analytics queries (indexes checked with `EXPLAIN` and covered by the k6 run later).

### M10. Web foundation (M)
- **Objective:** The frontend skeleton wired to the real backend securely.
- **Scope:** Next.js project structure, shadcn/ui setup, ported visual design tokens and layout from the legacy frontend (read from the legacy repo, nothing copied that is fake content), NextAuth v4 configuration and refresh logic, the API proxy route with its path allow-list, Origin and header checks, the generated typed client, error mapping, time helpers (`Asia/Jakarta`), security headers and CSP, middleware route protection, login, register, verify, forgot and reset pages.
- **Dependencies:** M3 and M5 endpoints in the OpenAPI file (parallelizable with M6 to M9).
- **Deliverables:** a working auth flow in the browser, `.env.example`.
- **Testing:** component tests; Playwright: register, verify (reading the email from the fake mailer in the test environment), login, session expiry and refresh, logout, redirect protection, CSRF checks on the proxy, **an assertion that no token is present in page JavaScript, storage or the readable session object**.
- **Acceptance:** the browser can log in and out against the real backend; the access token is never visible to client JavaScript.
- **Risks:** NextAuth refresh race conditions (the single-flight lock and the backend grace window are tested explicitly).

### M11. Player UI (L)
- **Objective:** The player journey.
- **Scope:** landing and court pages with real content only, availability grid, booking flow with hold countdown, payment launch with Snap, result page with polling, bookings list and detail, cancellation with the refund explanation, payment history, account page (profile, password, sessions, resend verification), empty, loading and error states.
- **Dependencies:** M10, M6, M7, M8 (cancellation outcome).
- **Deliverables:** player pages.
- **Testing:** component tests (slot picker, price display, error mapping); Playwright: book and pay in the sandbox (simulated settlement through the fake Midtrans in CI), slot conflict message, cancel with and without refund, hold expiry display.
- **Acceptance:** the full player path works against the real backend with the sandbox; the UI never treats a Midtrans callback as payment proof.
- **Risks:** Snap.js loading under CSP (a CSP test covers it).

### M12. Admin UI (L) [Gate G4 after]
- **Objective:** The admin journey.
- **Scope:** dashboard with the analytics charts (lazy-loaded), bookings table with filters, walk-in form with the confirmation step, courts, court types, hours, hold window and blocks, payments and the needs-review tab, refunds, ledger and CSV, users, audit log and system events.
- **Dependencies:** M9, M11.
- **Deliverables:** admin pages.
- **Testing:** component tests and Playwright for walk-in, cancel with reason, refund resolution, late payment review, suspend a user (their session dies at once), price change visible to new bookings only.
- **Acceptance:** every admin capability in the permission matrix is usable from the UI; confirmation dialogs appear on destructive or financial actions.
- **Risks:** scope creep in the dashboard. Mitigation: only the metrics in the requirements.

### M13. Observability (M)
- **Objective:** The self-hosted monitoring configuration and verification.
- **Scope:** finish metrics and traces across modules (including task trace propagation), OpenTelemetry Collector configuration, Prometheus scrape and alert rules from the LLD, Grafana dashboards as code (API health, bookings and payments, queue and outbox, auth and security, email), Loki and Tempo configuration, runbooks linked from alerts. All under `deploy/observability/` in the backend repository. These services run outside the application compose, on infrastructure you provide.
- **Dependencies:** M1 hooks, M4 to M9 metrics; your self-hosted stack endpoints.
- **Deliverables:** configuration files, dashboards, alert rules, runbook set.
- **Testing:** `promtool` and Grafana provisioning validation in CI; a staged fault test (stop Redis, break a webhook signature, fill the outbox) that fires the expected alerts.
- **Acceptance:** each alert in the LLD is exercised at least once; a booking request can be followed from the request log to its trace to the later email job.
- **Risks:** the observability stack setup is on your side; I provide configuration and verification steps, and report what I could not verify without it.

### M14. Security hardening and performance (M)
- **Objective:** Prove the system under attack and load.
- **Scope:** security review of auth, payments and authorization against the OWASP-oriented checklist; fix findings; headers and CSP verification; dependency and image scanning cleanup; k6 load tests (availability reads, booking contention, mixed); query plan review; connection pool tuning; frontend performance budget measurement (Lighthouse CI warnings, then gating).
- **Dependencies:** M12, M13.
- **Deliverables:** security review notes, k6 scripts and a results report, tuned settings.
- **Testing:** the k6 pass criteria from the LLD (p95 under 300 ms reads, zero double bookings, error rate under 0.5%, no pool exhaustion); an authorization sweep for every endpoint and role; secret and log redaction checks.
- **Acceptance:** criteria met with the report committed, or deviations documented with a plan.
- **Risks:** a performance or security issue that needs a design change (stop, explain, ask).

### M15. CI/CD completion (S)
- **Objective:** Full pipelines, still without deployment.
- **Scope:** complete workflows from HLA section 15 in both repositories (lint, tests with service containers, contract checks, `govulncheck`, dependency review, Trivy, Docker build without push, `helm lint`, generated-code drift), version tagging and release notes generation (conventional commits), manual release workflow that **builds images but does not push** until approved.
- **Dependencies:** M14.
- **Deliverables:** workflows, release documentation.
- **Testing:** pipelines run green on a pull request; a failing check blocks the merge (branch protection suggestion to you).
- **Acceptance:** one tagged pre-release produces release notes and build artifacts without publishing images.
- **Risks:** CI minutes and flaky concurrency tests (retries are not used to hide flakiness; flaky tests are fixed).

### M16. Docker and Kubernetes design (M) [Gate G5 after]
- **Objective:** Production-ready images and a validated target architecture, not deployed.
- **Scope:** multi-stage non-root Dockerfiles for both repositories, an application-only compose file (no PostgreSQL, Redis or observability) pointing at your external services, image size and vulnerability review, Helm chart (Deployments, migrate pre-upgrade hook Job, Ingress with cert-manager annotations, probes, HPA, PDB, NetworkPolicies, RBAC, resource limits, config and secret references), `helm lint` and schema validation in CI, local run of the images against your external PostgreSQL and Redis.
- **Dependencies:** M15.
- **Deliverables:** Dockerfiles, compose file, chart, an image review report.
- **Testing:** build both images; run the app-only compose and execute the end-to-end smoke tests through it; Trivy findings triaged.
- **Acceptance:** the stack runs from images against external services and passes the smoke tests; the chart renders and validates; nothing is pushed or deployed.
- **Risks:** Next.js standalone and Go static build subtleties (covered by smoke tests).

### M17. Documentation and portfolio presentation (M)
- **Objective:** A stranger can understand and run the project.
- **Scope:** README for each repository (overview, features, quickstart, environment reference), architecture overview with the C4 diagrams, ERD and sequence diagrams, authentication and payment flow pages, API reference from OpenAPI, testing strategy, security considerations, observability architecture, runbooks, ADR index, known limitations (manual refunds, sandbox only, single venue), future improvements (multi-venue, MongoDB, payload encryption), engineering challenges and solutions write-up, screenshots and a short demo, example API requests, Docker usage instructions. Technically accurate, no marketing language.
- **Dependencies:** M16.
- **Deliverables:** the documentation set and a demo recording or script.
- **Testing:** a fresh-clone dry run of the quickstart by following only the README; link check; diagrams render.
- **Acceptance:** the quickstart works as written; known limitations match reality.
- **Risks:** documentation drift. Mitigation: examples are copied from tested requests.

### M18. Verification and release candidate (M) [Gate G6 after] (Phase 7)
- **Objective:** Comprehensive verification with evidence.
- **Scope:** run the entire verification checklist from the master prompt: backend and frontend functionality, API contracts, database integrity, authentication and authorization, booking concurrency, payment correctness, queue reliability, email behavior, security, performance, automated tests, builds, Docker images, CI workflows, observability, documentation. Produce a verification report with commands and results, list unresolved issues, and prepare images for publication.
- **Dependencies:** M17.
- **Deliverables:** verification report, release candidate tag, publication runbook.
- **Acceptance:** every checklist item has evidence or a documented gap.
- **Publication:** pushing images to GHCR happens only after your explicit approval at G6. Deployment to production or Kubernetes is not in scope unless you ask separately.

### S1. Multi-venue "B-lite" (stretch, after M18, only if you want it) [D-009]
Venue-scoped administration, venue selection in the UI, per-venue timezone, per-venue Midtrans settings decision, tenant isolation tests. It needs its own design note and approval before any work starts.

## 5. Risk register

| Risk | Impact | Mitigation |
|---|---|---|
| Asynq stuck tasks (pre-1.0) | Emails or reconciliation delayed | Timeouts, idempotency, alerts, reconciliation, River fallback (ADR 0004) |
| Midtrans sandbox differs from documentation | Payment flow rework | M7 verification notes; fake server for CI; design changes only with approval |
| Webhooks need a public URL while nothing is deployed | Cannot test the real sandbox flow | Tunnel for development; reconciliation covers missed webhooks; fake Midtrans in CI |
| Gmail limits or policy change | Email delivery fails | Quota alert, `Mailer` port, allow-list in development |
| One developer, large scope | Slippage | Core booking and payment first (M3 to M8); observability dashboards, Kubernetes chart and multi-venue are late or stretch |
| Time handling bugs | Wrong availability | One `Calendar` library, table tests first |
| Money correctness | Wrong cash flow | Append-only ledger, invariants, property-style tests |
| Frontend/backend contract drift | Runtime errors | Contract-first spec, generated clients, CI drift checks |
| External PostgreSQL permissions | M2 blocked | Setup checklist verifies roles and extensions before M2 |
| Secret leakage in public repos | Compromise | gitleaks pre-commit and CI, env files ignored, keys only in local files |

## 6. Setup checklist (you provide, nothing pasted in chat)

| # | Item | Needed by |
|---|---|---|
| 1 | Approval to create the two public repositories (names `lobby-padel-api` and `lobby-padel-web`, or alternatives) | M0 |
| 2 | An external PostgreSQL (version 15 or newer) where you can create three roles and a database and enable `btree_gist` and `citext`; a connection URL for each role in a local env file | M2 |
| 3 | An external Redis, with persistence AOF and `noeviction`, and its URL in a local env file | M1 (readiness) |
| 4 | Google SMTP: 2-Step Verification on the account, an App Password, the sender address, in a local env file; the list of addresses allowed to receive test mail | M4 |
| 5 | Midtrans sandbox server key and client key in a local env file | M7 |
| 6 | A public tunnel URL for the webhook (any tunnelling tool you trust) and the Midtrans dashboard setting for the notification URL | M7 |
| 7 | Your self-hosted observability endpoints (OTLP collector, Prometheus, Grafana) or a statement that none exists yet | M13 |
| 8 | The legacy frontend access (already public) for the visual design port | M10 |

## 7. What the first release contains and does not contain

Contains: everything in the approved requirements: accounts with email verification, courts and prices and hours, booking with holds, Midtrans sandbox payment, manual refund tracking, ledger and cash flow, late-payment alerting, audit log, system events, analytics, emails, revocable sessions, self-hosted observability configuration, CI, images, and a validated but not deployed Helm chart.

Does not contain: automatic refunds, production Midtrans keys, deployment, MongoDB, payload encryption, social login, 2FA, rescheduling, promotions, memberships, multi-venue (stretch), marketplace features.
