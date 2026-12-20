# 05. Authentication and authorization design

Implements ADR 0006 and decisions D-016, D-030, D-034, D-036, D-038 and D-044. The backend is the only authority. NextAuth v4 is a server-side session carrier only.

## 1. Credentials and tokens

| Item | Design |
|---|---|
| Password hash | Argon2id, parameters `m=64 MiB, t=3, p=2`, 16-byte salt, stored as a PHC string with the parameters, so they can be raised later and old hashes upgraded at next login. A semaphore limits concurrent hash operations (default 4) so a login flood cannot exhaust memory. Parameters are tuned to about 100 ms on the target host (to verify at implementation) |
| Access token | JWT, HS256, header `kid`. Claims: `iss`, `sub` (user id), `sid` (session id), `role`, `iat`, `exp` (**5 minutes**). The `role` claim is informational only and is never trusted |
| Access token at rest | `HMAC-SHA-256(token, TOKEN_HMAC_KEY)` stored in `sessions.access_token_hmac` (one hash, replaced on each refresh) |
| Refresh token | 32 random bytes, base64url, opaque. Stored as `HMAC-SHA-256` in `refresh_tokens`. Valid for 7 days from issue, never past the session's `absolute_expires_at` (30 days from login) [D-044] |
| Signing keys | `JWT_KEYS` holds several keys by `kid`. Rotation: add the new key, switch `JWT_ACTIVE_KID`, remove the old key after 10 minutes (longer than the access lifetime) |
| Email tokens | 32 random bytes, base64url, one-time, stored in Redis only (section 5) |

## 2. Per-request check (every authenticated request)

```mermaid
flowchart TD
  A[Request with Bearer token] --> B[Parse JWT, check kid, signature, exp, iss]
  B -->|fail| U[401 UNAUTHENTICATED]
  B --> C[Load session by sid and its user: one indexed query]
  C -->|query fails| S[503 SERVICE_UNAVAILABLE, fail closed]
  C --> D{session revoked or expired?}
  D -->|yes| U
  D -->|no| E{HMAC of presented token equals sessions.access_token_hmac, constant-time?}
  E -->|no| U
  E -->|yes| F{user status}
  F -->|SUSPENDED| G[403 ACCOUNT_SUSPENDED]
  F -->|PENDING_VERIFICATION| H[allowed only on the limited endpoint set]
  F -->|ACTIVE| I[role from the users row, authorize, continue]
```

- One query joins `sessions` and `users` by session id (primary key lookup).
- The role used for authorization is read from the database. The `role` claim is not used.
- `last_used_at` is updated at most once per minute per session (to avoid a write on every request).
- Object-level authorization is in each use case (a player's booking lookup always includes `user_id = caller`), not only in middleware (fixes H1).

## 3. Flows

### 3.1 Login

```mermaid
sequenceDiagram
  participant B as Browser
  participant N as Next.js server (NextAuth)
  participant A as API
  participant DB as PostgreSQL
  participant R as Redis
  B->>N: submit email and password
  N->>A: POST /v1/auth/login
  A->>R: rate-limit check (fail closed)
  A->>DB: find user by email
  A->>A: Argon2id verify (also run against a dummy hash when the user is missing)
  alt invalid, or user missing
    A->>R: count failure
    A-->>N: 401 INVALID_CREDENTIALS (same message and timing)
  else valid
    alt status SUSPENDED
      A-->>N: 403 ACCOUNT_SUSPENDED
    else ok
      A->>DB: insert session (sid), access hmac, refresh token row
      A-->>N: access token, refresh token, expiries, user summary
      N-->>B: encrypted httpOnly session cookie (no token readable by JavaScript)
    end
  end
```

Failed-login policy [D-044]: 5 failures per 15 minutes for the same email and IP, then `429` until the window ends. There is no permanent lockout. A lockout writes a `RATE_LIMIT_LOCKOUT` system event. Repeated failures for one account (10 within an hour from different IPs) write `LOGIN_FAILURES_SPIKE`.

Login for an unknown email takes about the same time as for a known one (a dummy Argon2 verification), and the message is identical, which fixes M2.

### 3.2 Refresh and rotation

```mermaid
sequenceDiagram
  participant N as Next.js server
  participant A as API
  participant DB as PostgreSQL
  N->>A: POST /v1/auth/refresh {refresh_token}
  A->>DB: BEGIN, find refresh_token by HMAC, lock its session row
  alt token unknown
    A-->>N: 401
  else token already used (used_at set)
    alt used less than 10 seconds ago
      A-->>N: 409 REFRESH_IN_PROGRESS (nothing revoked)
    else older
      A->>DB: revoke session (REUSE_DETECTED)
      A->>DB: system_event REFRESH_REUSE_DETECTED (ERROR), COMMIT
      A-->>N: 401
    end
  else valid, session active, not past absolute expiry
    A->>DB: mark token used, insert new refresh token (replaced_by), new access HMAC and expiry
    A->>DB: COMMIT
    A-->>N: new access and refresh tokens
  end
```

The 10-second grace window exists because two server renders of the same page may try to refresh at the same moment. The loser gets `409` and re-reads the session cookie that the winner wrote. Next.js also serializes refreshes per session inside one server process (section 6), so `409` is rare. Reuse older than 10 seconds revokes the whole session (its family).

Each refresh replaces `access_token_hmac`, so only the newest access token of a session works (an older stolen one stops working at the next refresh).

### 3.3 Logout, logout-all, revocation

| Action | Effect |
|---|---|
| Logout | `revoked_at = now()`, reason `LOGOUT`, for the current session |
| Logout all | All the user's sessions revoked (`LOGOUT_ALL`) |
| Password change | All other sessions revoked (`PASSWORD_CHANGE`), the current session continues with a freshly rotated token |
| Password reset | All sessions revoked (`PASSWORD_RESET`), all reset tokens deleted |
| Refresh reuse | The session is revoked (`REUSE_DETECTED`) |
| Admin suspends a user | All their sessions revoked (`SUSPENDED`), audit entry |
| Admin revokes | One or all sessions (`ADMIN`), audit entry |
| User revokes one of own sessions | `USER_REVOKED` |

Because every request checks the session row (section 2), revocation takes effect on the very next request.

### 3.4 Register and verify

1. `POST /v1/auth/register` validates, creates the user as `PENDING_VERIFICATION` with an Argon2id hash, stores the verification token in Redis (24 hours), enqueues the `verify_email` email, and returns `202` with no sign of whether the email was already taken. If the email exists, an "already registered, reset your password if needed" email is sent instead.
2. The link opens the web page `{WEB_BASE_URL}/verify-email?token=...`. The page posts the token to `POST /v1/auth/verify-email`, which reads and deletes the Redis key atomically (`GETDEL`), sets `email_verified_at` and `status = ACTIVE`. Reusing a link returns `410 TOKEN_INVALID_OR_EXPIRED`.
3. Pages that carry a token send `Referrer-Policy: no-referrer` and are excluded from analytics and logs of query strings.

### 3.5 Forgot and reset password

`POST /v1/auth/password/forgot` always returns `202`. For an existing, non-suspended user it stores a reset token in Redis (1 hour) and enqueues `reset_password`. A new request invalidates earlier tokens (per-user pointer key). `POST /v1/auth/password/reset` validates the token (`GETDEL`), applies the password rules, sets the new hash, revokes all sessions, and writes a `PASSWORD_RESET_COMPLETED` system event. It does not log the user in.

### 3.6 First admin and seed

`cli create-admin --email <e> --name <n>` reads the password from the `ADMIN_PASSWORD` environment variable or from a prompt without echo. It creates an `ACTIVE`, verified admin tied to the venue, refuses if the email exists, enforces the same password rules, and writes an `audit_log` row with actor label `CLI`. It never accepts a password on the command line (it would land in shell history). `cli seed --profile init` creates the venue, default hours and court types (no users). `cli seed --profile dev` additionally creates the dev admin and player (documented dev passwords, local development only), sample courts and bookings, and refuses to run when `APP_ENV` is `production` or `staging`.

## 4. Authorization matrix (enforced in use cases)

The permission matrix in the requirements (section 2) is the specification. Implementation notes:

- A single `authz` helper in `platform` takes the caller (id, role from DB, status) and returns the allowed capability set. Handlers declare the capability they need.
- Admin endpoints require `role = ADMIN` and `status = ACTIVE`.
- Player endpoints require `role = PLAYER`. Admins use the admin endpoints and the walk-in flow, not player booking (`403`).
- `PENDING_VERIFICATION` is limited to: `GET /v1/me`, `PATCH /v1/me`, `POST /v1/auth/resend-verification`, logout endpoints, session endpoints, and the public endpoints.
- A booking, payment or refund lookup by id for a player always filters by owner. A mismatch returns `404`.

## 5. Email tokens in Redis

| Key | Value | TTL |
|---|---|---|
| `lp:{env}:emailtok:{sha256(token)}` | JSON `{ "uid": "...", "purpose": "verify" or "reset" }` | 24 h (verify), 1 h (reset) |
| `lp:{env}:emailtok:user:{uid}:{purpose}` | the sha256 of the latest token | same as above |

Issue: set both keys (`SET ... EX`). The old token for the same user and purpose is deleted first, so the newest link wins. Redeem: one Lua script `GETDEL` on the token key, then delete the pointer when it matches. The raw token only exists in the email and in the in-flight job payload (section 4 of `06-jobs-redis-email.md`). Redis uses AOF `everysec`, so a crash can lose the last second of tokens, and the player requests another link.

## 6. Next.js side (NextAuth v4)

- **Provider:** Credentials. `authorize()` calls `POST /v1/auth/login` on the server and returns the user plus the tokens.
- **Cookie:** NextAuth's `jwt` session strategy puts the backend tokens inside its own **encrypted** cookie (`httpOnly`, `Secure` in production, `SameSite=Lax`, path `/`). `NEXTAUTH_SECRET` is a long random secret supplied by the environment (the app does not start without it).
- **`jwt` callback:** when the access token expires within 60 seconds, it calls `POST /v1/auth/refresh`. A per-session in-memory single-flight lock inside the Next.js process prevents duplicate refresh calls. On a `409`, it waits 300 ms and re-reads the cookie. On `401`, it clears the tokens and marks the session as `error: "RefreshFailed"`, which sends the user to the login page.
- **`session` callback:** exposes only `user.id`, `user.name`, `user.role`, `user.status` and the `error` flag. **The access token is never put into the session object that client JavaScript can read** (fixes H7). `debug` is off.
- **Proxy:** `app/api/proxy/[...path]/route.ts` is the only way the browser reaches the API. It reads the token with `getToken()` on the server, adds the `Authorization` header, forwards the method, path and body, and returns the response. It strips cookies, forwards `X-Request-Id`, and allows only `/v1/...` paths (a path allow-list prevents it from becoming an open proxy). For mutating methods (`POST`, `PATCH`, `PUT`, `DELETE`) it requires a same-origin `Origin` header and a custom header `X-Requested-With: lobby-web`. Together with `SameSite=Lax`, this is the CSRF defense.
- **Server components** call the API through a typed server-only client using the same token read.
- **Middleware:** route protection for `/admin/*` and the player pages is a convenience (redirect), the backend decides.
- **Logout:** the web app calls `POST /v1/auth/logout` through the proxy, then NextAuth `signOut()` clears the cookie.

## 7. Threats considered

| Threat | Control |
|---|---|
| Stolen access token | Short life (5 min), checked against the session row on every request, revocable at once, replaced at each refresh |
| Stolen refresh token | Rotation with reuse detection revokes the session |
| Token in browser JavaScript | Never exposed. Encrypted httpOnly cookie, server-side proxy |
| Database leak | Only HMACs of tokens, Argon2id password hashes. Email tokens are in Redis as hashes |
| Credential stuffing | Rate limits per account and IP, fail closed when Redis is down |
| Email enumeration | Identical responses and timing on login, register, forgot password |
| CSRF | `SameSite=Lax`, Origin check, custom header on mutating proxy routes |
| Open redirect after login | Only relative `callbackUrl` values are accepted |
| Mass assignment of role | Registration never reads a role from the request; admins are created only by the CLI |
