# 07. Frontend design (`lobby-padel-web`)

Decisions: Next.js App Router, TypeScript, Tailwind CSS, shadcn/ui [Confirmed]. Rebuild the data and auth layers, port the visual design of the legacy app, remove fake marketing content (HLA 13, D-005). NextAuth v4 [D-044]. The legacy visual design is read from the legacy repository when implementation starts; this document defines structure and behavior.

## 1. Structure

```
src/
  app/
    (public)/            landing, courts and prices, availability, login, register, verify-email, forgot/reset password
    (player)/            book, bookings, bookings/[id], payments, account
    admin/               dashboard and the admin pages
    api/auth/[...nextauth]/route.ts
    api/proxy/[...path]/route.ts
  components/
    ui/                  shadcn components
    booking/ admin/ layout/
  lib/
    api/                 generated types (openapi-typescript), server client, browser client (proxy only)
    auth/                NextAuth options, token helpers (server only)
    time/                formatting in Asia/Jakarta, never the browser timezone
    problem.ts           problem+json parsing and message mapping
  middleware.ts          redirects for protected route groups
```

Server-only modules (`lib/auth`, the server API client) import `server-only`, so a build error occurs if a client component imports them. No secret or API base URL is in a `NEXT_PUBLIC_` variable, except the Midtrans client key and Snap script URL.

## 2. Routes

| Route | Access | Content |
|---|---|---|
| `/` | public | Real venue info, courts, prices, hours. No fake testimonials or statistics |
| `/courts` | public | Courts with type and price |
| `/availability` | public | Date picker and slot grid per court (read only for visitors, a "log in to book" prompt) |
| `/login`, `/register`, `/verify-email`, `/forgot-password`, `/reset-password` | public | Auth pages (token pages send `no-referrer`) |
| `/book` | player (active) | Choose court, date and 1 to 3 consecutive hours, see the price, create the hold |
| `/bookings`, `/bookings/[id]` | player | List and detail, countdown for a hold, pay, cancel (with refund eligibility explained before confirming) |
| `/bookings/[id]/result` | player | Payment result page, polls the booking until `CONFIRMED` or the hold ends |
| `/payments` | player | Own payment history |
| `/account` | any logged in | Profile, change password, active sessions (revoke), verification status with resend |
| `/admin` | admin | Dashboard: bookings and revenue, utilization, cancellation and expiry rates, peak hours, pending refunds count, late payments count |
| `/admin/bookings`, `/admin/bookings/[id]` | admin | Table with filters and payment status, cancel with reason |
| `/admin/walk-in` | admin | Form with a confirmation step before submit |
| `/admin/courts`, `/admin/court-types`, `/admin/hours`, `/admin/blocks` | admin | Management |
| `/admin/payments`, `/admin/payments/[id]` | admin | List, needs-review tab, payment history, review action |
| `/admin/refunds` | admin | Pending refunds, mark refunded with reference |
| `/admin/ledger` | admin | Cash flow by period and method, outstanding refunds, CSV export |
| `/admin/users` | admin | List, suspend and reactivate with reason, revoke sessions |
| `/admin/audit-log`, `/admin/events` | admin | Filterable read-only tables |

## 3. Data layer

- **Server components** fetch data on the server with the generated typed client and the session token. Public pages are cached with `revalidate` of 60 seconds only for venue and court data; availability is never cached (it must reflect holds).
- **Client components** (slot picker, admin tables with filters, pay button, polling) use TanStack Query through the proxy route. Mutations call the proxy with the `X-Requested-With` header.
- **Types** come from `openapi-typescript` generated from the backend's `openapi.yaml` (checked in CI against the pinned spec version, so the two repositories cannot drift).
- **Forms:** React Hook Form with Zod schemas that mirror the API validation rules (server errors in `errors[]` are mapped back onto fields).
- **Errors:** `problem.ts` maps `code` to friendly messages (`SLOT_UNAVAILABLE` shows "That time was just taken, pick another"). The request id is shown on unexpected errors so a user can quote it.
- **Time:** all displayed times use `Asia/Jakarta` via `Intl.DateTimeFormat` with an explicit `timeZone`, regardless of the visitor's device. Slot selection sends `starts_at` as an ISO string with `+07:00`.

## 4. Booking and payment UI behavior

1. The slot grid loads availability for the selected date. The player picks consecutive free hours (1 to 3); the price is `hours × hourly price` (display only, the backend computes the real amount).
2. "Reserve" calls `POST /v1/bookings` with a fresh `Idempotency-Key`. On `409 SLOT_UNAVAILABLE` the grid refreshes. On `409 HOLD_LIMIT_REACHED` the player is pointed to their unpaid bookings.
3. The booking page shows the hold deadline as a countdown (derived from `hold_expires_at`, re-synced from the server) and a "Pay now" button.
4. "Pay now" calls `POST /v1/bookings/{id}/payment`. The page loads Midtrans `snap.js` (from the sandbox Snap URL, with `NEXT_PUBLIC_MIDTRANS_CLIENT_KEY`) and calls `snap.pay(token)`. Callbacks only navigate to the result page; they never mark anything paid.
5. The result page polls `GET /v1/bookings/{id}` every 3 seconds for up to 2 minutes and shows the backend's status. For delayed methods (virtual account) it shows "waiting for payment" with the hold deadline and a link back to the booking, and the confirmation arrives by email.
6. The frontend never trusts a Midtrans callback or a URL parameter as proof of payment (FR-P4).
7. Cancelling shows the refund consequence first ("a full refund is owed" or "not eligible, less than 24 hours before the start") and requires confirmation.

## 5. Admin UI notes

Tables use server-side pagination, filters in the URL query string (shareable), and a loading state that preserves layout. Destructive or financial actions (cancel, suspend, mark refunded, review a late payment, walk-in) use a confirmation dialog that repeats what will happen and requires the note or reference where the API requires it. Charts use a lightweight library loaded lazily on the dashboard only.

## 6. Performance budgets (proposal)

Measured on the production build with a mid-range mobile profile on a throttled 4G connection (to be run in CI as warnings first, then gating once stable):

| Metric | Budget |
|---|---|
| Largest Contentful Paint, public pages | 2.5 s or less |
| Interaction to Next Paint | 200 ms or less |
| Cumulative Layout Shift | 0.1 or less |
| JavaScript on first load, public pages | 170 KB gzip or less |
| JavaScript on first load, `/book` | 230 KB gzip or less |
| Admin charts | lazy-loaded, not in the shared bundle |

Images use `next/image` with explicit sizes. Fonts are self-hosted and subset. The backend p95 under 300 ms target (D-021) applies to the API read endpoints behind these pages.

## 7. Testing (frontend)

Component tests (Vitest and Testing Library) for the slot picker, price display, error mapping, and forms. Playwright end-to-end flows against a running backend with a fake Midtrans server: register and verify, book and pay (simulated settlement webhook), cancel with refund shown, admin walk-in, admin refund resolution, session revoke. Accessibility is normal good practice (semantic HTML, keyboard use, labels) with no formal WCAG target [D-033].
