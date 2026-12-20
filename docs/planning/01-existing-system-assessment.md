# Phase 1: Existing System Assessment

Status: draft, awaiting approval.
Scope: the legacy repositories `final-project-be-IndraNurfa` (NestJS) and `final-project-fe-IndraNurfa` (Next.js). Both are read-only references and were not modified.

## Method and limits

- Evidence comes from reading the source. Paths are relative to each legacy repo root.
- **Confirmed** means the behavior follows directly from code I read.
- **Risk** means it is plausible but depends on runtime behavior I did not exercise.
- I did not install dependencies, run the apps or run the tests. I did not inspect the live Railway or Vercel deployments or the git history in detail. Items marked Risk are untested.
- Severity scale: Critical (data corruption, security breach, or payment/financial wrongness), High (wrong behavior or a security weakness likely to hit users), Medium (reliability or maintainability), Low (polish).

## 1. Current-state architecture

```
Browser (Next.js 15, client components)
  |  axios, Bearer accessToken read from NextAuth session
  v
NestJS 11 monolith (Railway)
  controller -> service -> repository (interfaces injected by string token)
  Prisma 6 -> PostgreSQL
  in-memory cache-manager (single process)
```

- NextAuth (Credentials, JWT strategy) holds the backend access and refresh tokens inside its own cookie and exposes the access token to client JS through the session.
- Backend sessions are rows in `user_sessions`, keyed by `jti` with SHA-256 token hashes. A per-process memory cache sits in front.
- No payment, email, queue, Redis, CI, Docker, tests or monitoring exist.

## 2. Strengths worth retaining

| Strength | Evidence | Keep as |
|---|---|---|
| Price snapshot at booking time | `BookingDetail.total_price` and `total_hour` (`prisma/schema.prisma`) | Keep the concept. Rework as immutable booking price lines. |
| Status history table | `BookingHistory`, written inside the transaction (`bookings.repository.ts`) | Keep as an audit/history concept. |
| bcrypt with cost 12; refresh and access tokens stored hashed | `common/utils/encrypt-helpers.ts` | Keep the hashing principle. |
| Revocable sessions (`revoked_at`, `jti`) | `user_session` model, `auth.service.ts` | Keep server-side revocation. |
| Booking, detail and history written in one transaction | `bookings.repository.ts` `create` | Keep the transactional principle. |
| Public availability endpoint plus a UI that builds contiguous end times from slots | `bookings.controller.ts` `findAvailable`, `available-book-list.tsx` | Keep the UX behavior. |
| Input validation with whitelist and forbidNonWhitelisted | `main.ts` | Keep the principle. |
| Roles are data, not hard-coded enums | `roles` table | Open question for requirements. |
| Seed idea: admin, user, two court tiers, five courts | `prisma/seed.ts` | Review in Phase 2 (see section 8). |
| Swagger/OpenAPI exists; `/health` exists | `main.ts`, `app.controller.ts` | Keep both. |
| shadcn/ui, Tailwind 4, react-hook-form with zod, dark mode, responsive pages | `fe/package.json`, `src/components/ui` | Frontend verdict is deferred (Q3). |

## 3. Problems requiring correction

### Critical

**C1. Double booking is possible (Risk, high likelihood).**
`bookings.repository.ts` runs `checkOverlap()` (`findFirst`) and then inserts, inside a Prisma interactive transaction at PostgreSQL's default READ COMMITTED level. There is no row lock, no serializable isolation and no database constraint (the schema has only `@@index([uuid, booking_date, user_id])`). Two concurrent requests can both see no overlap and both insert. The same pattern is in `updateBooking`. A booking system's central invariant lives only in application code.

**C2. Rescheduling corrupts availability data (Confirmed from code).**
- `bookings.service.ts` `create` builds times with `new Date(\`${date}T${time}\`)`, which uses the server's timezone.
- `updateBooking` builds them with `dayjs.tz(..., 'Asia/Bangkok')`.
- `markSlotAvailability` reads `getUTCHours()`.
- On a UTC server (typical for Railway) a booking created at 08:00 is stored as 08:00Z, and the same booking rescheduled to 08:00 is stored as 01:00Z. The availability grid then shows the wrong slots as taken.
- The venue timezone (Bangkok, UTC+7) also looks wrong for an Indonesian project, but I do not know the intended venue timezone. That is a Phase 2 question.

**C3. The reschedule overlap check conflicts with the booking being moved (Confirmed).**
`checkOverlap` in `updateBooking` does not exclude the booking's own id. Moving a booking within or onto its own current slot is reported as "Court already booked".

### High

**H1. Authorization gap: any logged-in user can read any booking (Confirmed).**
`GET /bookings/:uuid` (`bookings.controller.ts`) calls `findByUUID` with no ownership or role check. Booking UUIDs are not secret, and the response includes booking detail. The same applies to `updateBooking`'s ownership logic, which throws `BadRequestException` rather than a 403.

**H2. Insecure secret fallbacks (Confirmed).**
- `auth.service.ts`: `JWT_SECRET || 'JWT_SECRET'`
- `jwt.strategy.ts`, `jwt-refresh.strategy.ts`: `|| 'super-secret-key'`

The two fallbacks differ from each other. A missing environment variable silently makes tokens signable by anyone who reads the repo (the repo is public).

**H3. No rate limiting actually applied (Confirmed).**
`ThrottlerModule.forRoot` is registered in `app.module.ts`, but there is no `APP_GUARD` with `ThrottlerGuard` and no `@Throttle` decorator anywhere in `src/`. The README claims rate limiting. Login and register are unprotected against credential stuffing.

**H4. Users cannot cancel; admins cannot cancel a confirmed booking (Confirmed).**
- `POST`/`PATCH cancel/:uuid` is admin-only, and `cancel()` allows only PENDING bookings.
- A CONFIRMED booking therefore cannot be cancelled by anyone, and a user has no cancel path at all.
- This is either a missing feature or an unspecified rule. It is a requirements question.

**H5. Stale prices can be charged (Confirmed).**
- `courts.service.ts` `updateMasterType` invalidates only `courts:type`.
- Booking price is computed from `findBySlug`, which caches the whole court, including `master_court_types.price`, for 24 hours (`court:slug:*`). An admin price change is ignored for new bookings for up to 24 hours (per process).
- `updateMasterCourt` also does not invalidate `court:slug:*`.

**H6. Token revocation weakens when the app runs more than one instance (Risk).**
The access-token validity check hits a per-process memory cache first. After logout on instance A, instance B can keep accepting the token for up to 15 minutes. Single-instance deployments are unaffected.

**H7. Access token is readable by client JavaScript (Confirmed).**
`route.ts` copies `accessToken` into `session`, so `useSession()` exposes it to any script on the page (including a third-party XSS). This is a design choice rather than a bug, but it weakens the httpOnly cookie. It is central to the hybrid-auth decision.

**H8. Refresh tokens are not rotated and reuse is not detected (Confirmed).**
`auth.service.ts` `refreshToken` issues a new access token only. The refresh token stays valid for 7 days regardless of use, and a stolen refresh token cannot be detected.

### Medium

| ID | Finding | Evidence | Class |
|---|---|---|---|
| M1 | Availability cache is stale after update, confirm and cancel (only `create` invalidates `booking:available:*`). Cancelled slots stay "taken" for up to 2 minutes. | `bookings.service.ts` | Confirmed |
| M2 | Login reveals whether an email exists (404 "email not found" vs 400 "invalid"). | `auth.service.ts`, `users.service.ts` | Confirmed |
| M3 | `confirm`/`cancel` call `findByUUID`, which uses `findFirstOrThrow`, before checking the booking exists. The 404 handling in the service is dead code, and the controller does not map Prisma errors. A missing booking probably returns 500. | `bookings.repository.ts`, `bookings.controller.ts` | Risk |
| M4 | Request-id logging is broken: it reads `req.headers['X-Request-Id']`, but Node lowercases header names, so it is always undefined. Logs are not structured with correlation. | `logger.middleware.ts` | Confirmed |
| M5 | Status transitions are ad hoc: `confirm` checks `cancel_reason !== null` (a proxy). History rows are inserted with hard-coded `PENDING` first, then the real status, and the `?? 'CANCELED'` fallback can write a wrong status. There is no state machine. | `bookings.service.ts`, `bookings.repository.ts` | Confirmed |
| M6 | No lifecycle for PENDING bookings: no expiry, no hold, no payment link. A PENDING row blocks the slot indefinitely until an admin acts. | schema, service | Confirmed |
| M7 | Booking validation gaps: no check that the date is in the future, no max duration, `getHourDifference` accepts end hour 22 only by inequality, and `booking_date` accepts any ISO date string. The `status` field is accepted in `CreateBookingDto` but ignored. | `create-booking.dto.ts`, `bookings.service.ts` | Confirmed |
| M8 | Pagination returns a bare array with no total count, and the page size is fixed. `page` is not validated, so a negative page yields a negative `skip`. | `bookings.service.ts` | Confirmed |
| M9 | `bookings` has no index on `(court_id, booking_date, status)` for the overlap/availability queries, and no FK from histories to the acting user (`created_by` is a free string that is never set). | `schema.prisma`, `bookings.repository.ts` | Confirmed |
| M10 | The whole data model is global: no venue concept, no ownership of courts. This is tied to the unresolved business model. | `schema.prisma` | Confirmed |
| M11 | Money handling: `Number(...)` arithmetic on a Prisma Decimal; currency is not modeled anywhere. | `bookings.service.ts` | Confirmed |
| M12 | Config: `DIRECT_URL` is required by the schema but missing from `.env.example`; `PORT` is 8080 in `.env.example`, 3000 in README. CORS origins are hard-coded in `main.ts`. | `.env.example`, `main.ts` | Confirmed |
| M13 | Error responses expose an inconsistent shape: `{message, details}`, and several controllers re-wrap Prisma error codes by hand. | `response.interceptor.ts`, controllers | Confirmed |

### Low

- NextAuth `debug: true` is left on (`route.ts`).
- `console.log` in `jwt-refresh.strategy.ts`; logging is NestJS Logger only.
- `jwt.strategy.ts` includes a `username` field that no token ever carries.
- Role names are matched by string (`'Admin'`, `'User'`) in guards and in frontend middleware.
- `register` sets `dto.role_id = 0`, then the users service overwrites it with the User role. Sound, but fragile.
- `package.json` still lists `author` placeholders, and `docs/erd.png` is a stale image export.

## 4. Technical debt inventory

| Debt | Impact |
|---|---|
| 11 spec files that are only the generated "should be defined" test with no providers; e2e test asserts `Hello World!` | No safety net for any change |
| Interface-per-class with string DI tokens (`'IBookingsService'`) | Adds ceremony without a second implementation; not a problem to port, a pattern not to copy |
| Controllers wrap every call in try/catch and re-log | Duplicated error handling; logs the same failure repeatedly |
| Service logic mixed with cache management | Invalidation is scattered and incomplete (H5, M1) |
| Time handling by string splitting (`'08:00'.split(':')`) | Fragile; root of C2 |
| Admin dashboard bound to template `data.json` (`fe/src/app/admin/page.tsx`) | Admin analytics is not real |
| Marketing copy not backed by features ("thousands of satisfied players", testimonial, the stats and FAQ components) | Content is placeholder, not product truth |
| Client-side fetching with `useEffect` and manual in-flight tracking (`fe/src/app/book/page.tsx`) | Duplicated loading and error logic; no cache or retry |
| Health check modal says the backend is "not running to conserve resources" | A deployment-specific workaround baked into UI |
| README claims (MIT license file, rate limiting, "real-time availability", "user management") that the code does not back | Documentation drift |

## 5. Security assessment

| Area | Finding |
|---|---|
| Passwords | bcrypt cost 12, minimum length 6 (weak policy), max 46. No breach check, no lockout. |
| AuthN | Access JWT 15 min, refresh JWT 7 days, session rows with revocation. Fallback secrets (H2). No rotation (H8). Email enumeration (M2). |
| AuthZ | Role string guard works on admin routes, but object-level authorization is missing (H1). Only handler-level metadata is read, so a class-level `@Roles` would be ignored (`roles.guard.ts` uses `getHandler()` only). |
| Abuse prevention | Throttler declared but not enforced (H3). |
| Transport/headers | No helmet or equivalent. HTTPS depends on the host. |
| Secrets | Env vars only. Fallbacks expose secrets in a public repo. |
| PII | Stored: email, full name, booking name. No classification, no retention policy, no field encryption. Reasonable for the current data, but undefined. |
| Frontend | Token exposed to client JS (H7). `dangerouslySetInnerHTML` appears only in the shadcn chart component (static CSS, low risk). |
| Auditing | `BookingHistory.created_by` is never populated, so there is no actor audit for admin actions. |
| Dependencies | Not scanned; `package.json` ranges are loose. Not assessed. |

## 6. Reliability assessment

- **Consistency:** the core invariant is unprotected (C1). The status model has no state machine (M5), and PENDING holds slots forever (M6).
- **Statefulness:** the in-memory cache, token cache and 24-hour caches make the app correct only as a single instance (H5, H6, M1).
- **Failure handling:** no retries, no timeouts besides a request-timeout interceptor, no graceful shutdown hooks seen, no background work.
- **Operations:** one structured log line per request (with the broken request id), no metrics, no tracing, no readiness vs liveness distinction. `/health` exists.
- **Deployment:** no Dockerfile, no CI, no migration strategy beyond `prisma migrate`.

## 7. Testing assessment

| Layer | State |
|---|---|
| Backend unit | 11 stubs; likely failing because providers are not supplied |
| Backend e2e | One stale test (`Hello World!`) that no longer matches the app |
| Frontend | None |
| Concurrency, auth, state transitions, price, timezone | None |

Not run: I did not execute the suite, so "likely failing" is an inference from the test code.

## 8. Seed data (for Phase 2)

| Item | Current | Note |
|---|---|---|
| Roles | Admin, User | Needed in every environment (production initialization data). |
| Users | `admin@example.com`, `user@example.com`, both `password123` | Development only. Never in production. Public repo, so it must be documented as a dev fixture. |
| Court types | ALPHA 600,000 and BETA 800,000 per hour | Currency and meaning are unstated. The pricing README says "Indoor/Outdoor" tiers; the code says only names. Ask in Phase 2. |
| Courts | Alpha Court 1–3, Beta Court 1–2 | Dev data. |
| Destructive start | The seed deletes all tables | Must not exist in a production path. |

## 9. Frontend assessment (input to decision Q3, not a decision)

Observations only:
- It is a working, deployed UI with a fair amount of finished surface: public pages, booking flow, user area, admin area with court management.
- Mixed quality: all data fetching is client-side and ad hoc, the admin dashboard is template data, much marketing copy is placeholder, and role routing duplicates a string-matched role check.
- Token exposure to client JS (H7) and the auth shape are tied to the backend redesign, so any rebuild of the auth boundary affects most pages.
- Recommendation for Phase 2/3 discussion: keep the stack (Next.js, Tailwind, shadcn/ui), treat the pages as UX reference, and decide per area whether to port or rebuild after the requirements are settled. I do not recommend deciding yet.

## 10. Frontend/backend contract notes

- The frontend calls `PUT /auth/refresh-token` and expects `data.data` to be the new access token. This matches the backend, which returns the token as the wrapped `data`. Consistent.
- The backend README lists `POST /auth/refresh`, `PATCH /bookings/:uuid` and other routes that differ from the code. The Swagger output is the better contract, but I did not read it.
- Every response is wrapped as `{message, data}` or `{message, details}`. The frontend depends on this shape and on `error.response.data.details`.
- The frontend sends no refresh token to the browser APIs directly, so the refresh flow is server-side inside NextAuth, which is a reasonable thing to keep.

## 11. Recommended improvement priorities

Priorities describe what the redesign must get right, in order. They are recommendations, not decisions.

1. **Booking correctness**: a database-enforced no-overlap guarantee, a defined state machine, hold and expiry for pending bookings, and one venue-timezone model (C1, C2, C3, M5, M6).
2. **Authorization and secrets**: object-level checks, no default secrets, enforced rate limits (H1, H2, H3).
3. **Auth architecture decision** (backend JWT vs NextAuth responsibilities, token exposure, rotation, revocation across instances) (H6, H7, H8).
4. **Payment and notification foundations**: they do not exist yet, and the booking model must be designed with them (M6, M10).
5. **Stateless-ready caching** with explicit invalidation and Redis namespaces (H5, M1).
6. **Test strategy first for the invariants above**: concurrency, state transitions, timezone, price (section 7).
7. **Operational basics**: request-id propagation, structured logs, health/readiness, config documentation (M4, M12).
8. **Frontend data layer and real admin analytics**, after the requirements are settled.

## 12. Questions this assessment raises for Phase 2

1. What is the venue timezone and currency, and is it one venue or many? (C2, M10, M11)
2. What should happen to a PENDING booking: payment window length, hold behavior, auto-expire? (M6)
3. Who may cancel, when, and what is refunded? (H4)
4. Is the 07:00–22:00, 1-hour-slot model fixed, or configurable per court or venue? (M7)
5. Do admins create bookings for walk-in customers, and under whose account? (Current code assigns admin bookings to the admin's user id.)
6. Should the Admin and User roles stay as data rows, or become a fixed set? Are there more roles (court owner, staff)?
