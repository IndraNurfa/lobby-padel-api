# 06. Jobs, Redis and email design

Implements ADR 0004 and 0005, decisions D-017, D-038 and D-040, and change L4 (README).

## 1. Outbox

Every state change that needs a side effect writes an `outbox_events` row **in the same transaction**. The scheduler's relay loop (every 2 seconds, under the advisory lock) does:

```sql
SELECT id, event_type, payload FROM outbox_events
WHERE status = 'PENDING' AND available_at <= now()
ORDER BY created_at LIMIT 50
FOR UPDATE SKIP LOCKED;
```

For each row it enqueues an Asynq task with `asynq.TaskID(event id)` (so a duplicate enqueue after a crash is rejected by Asynq) and then marks the row `SENT`. If enqueueing fails the row stays `PENDING`, `attempts` is incremented, and `available_at` is pushed back with exponential delay. An event pending for more than 5 minutes raises the `OUTBOX_STUCK` event and alert. Payloads hold ids only, never secrets or personal data.

| Outbox `event_type` | Created by | Task enqueued |
|---|---|---|
| `email.requested` | any use case that sends an email (carries `delivery_id`) | `email:send` |
| `booking.cancelled` | cancellation of a booking with a Midtrans payment | `payment:cancel_midtrans` |

An email is requested by inserting an `email_deliveries` row (`QUEUED`, with a unique `dedupe_key`) plus the outbox event in the same transaction. A duplicate request for the same dedupe key violates the unique constraint and is a no-op, so a confirmation email or a reminder is never sent twice.

## 2. Asynq tasks

One Asynq server in the `worker` role. Queues and weights: `critical` 6 (emails, Midtrans cancel), `default` 3 (reconciliation per payment), `low` 1 (housekeeping). Handlers are idempotent and take ids, loading fresh data when they run.

| Task | Payload | Timeout | Max retries | Backoff | Notes |
|---|---|---|---|---|---|
| `email:send` | `{ delivery_id }` | 30 s | 8 | exponential from 30 s, capped at 1 h, with jitter | Skips if the delivery is already `SENT`. After the last retry the task is archived (dead letter), the delivery becomes `FAILED`, and `EMAIL_FAILED` (ERROR) is recorded |
| `email:send_secret` | `{ delivery_id, template, to_user_id, token }` | 30 s | 5 | exponential from 30 s | Used only for verify and reset links (L4). Enqueued directly, `Retention` zero. The token expires on its own, so a dead task is harmless |
| `payment:cancel_midtrans` | `{ payment_id }` | 15 s | 5 | exponential from 1 min | Calls Midtrans cancel for a `PENDING` payment. A "not found" or "already final" answer is treated as success |
| `payment:reconcile` | `{ payment_id }` | 20 s | 3 | exponential from 1 min | Status API then the shared transition function |
| `maintenance:*` | none | 60 s | 3 | exponential | Housekeeping run by the scheduler (below) |

Every task has an `asynq.Timeout`. Active tasks that time out are retried by Asynq; handlers being idempotent makes that safe. Dead-letter handling: an `ErrorHandler` hook records `JOB_DEAD_LETTER` (ERROR) with the task type when retries are exhausted. A runbook describes how to inspect and re-run archived tasks.

Known risk: Asynq v0.26 is pre-1.0 and has public reports of tasks stuck in `active`. Mitigation: task timeouts, idempotent handlers, an oldest-task-age alert, the reconciliation jobs, and the documented fallback to River (ADR 0004).

## 3. Scheduler

The `scheduler` role holds a PostgreSQL advisory lock (`pg_try_advisory_lock`, a fixed key) and runs the loops only while it holds it. A second replica waits and takes over if the first dies (L7).

| Loop | Interval | Work |
|---|---|---|
| `relay_outbox` | 2 s | Section 1 |
| `expire_holds` | 60 s | Release expired claims and expire bookings, enqueue `payment_expired` emails (flow 3.5) |
| `reconcile_payments` | 5 min | Enqueue `payment:reconcile` for `PENDING` Midtrans payments older than 2 minutes, and run the ledger invariant check (flow 3.6) |
| `send_reminders` | 15 min | For `CONFIRMED` online bookings with `starts_at` within the next 24 hours, created more than 24 hours before the start, and no `reminder:{booking_id}` delivery yet: create the delivery and outbox event. The dedupe key prevents repeats |
| `cleanup_sessions` | daily 03:00 | Delete sessions past absolute expiry by 7 days or revoked more than 30 days ago (refresh tokens cascade) |
| `purge_system_events` | daily 03:10 | Delete `system_events` older than 180 days in batches, then record `SYSTEM_EVENTS_PURGED` with the count |
| `purge_idempotency_keys` | daily 03:20 | Delete keys older than 24 hours |
| `purge_outbox` | daily 03:30 | Delete `SENT` outbox rows older than 30 days |
| `email_quota_check` | hourly | Count sent emails in the last 24 hours. Above 400 (80% of Gmail's 500) raises `EMAIL_QUOTA_HIGH` (WARN) |

All times are `Asia/Jakarta`. `audit_log` is never purged.

## 4. Redis keys

One instance, `noeviction`, AOF `everysec`, memory alert at 70%. All keys follow `lp:{env}:{purpose}:...`. Asynq keeps its own keys under the prefix `asynq:` in the same instance, configured with a namespace per environment (separate Redis databases per environment, never shared between environments).

| Key pattern | Type | TTL | Purpose |
|---|---|---|---|
| `lp:{env}:rl:{scope}:{subject}:{window}` | counter | window length plus margin | Rate limiting (section 5 of `04-api.md`) |
| `lp:{env}:emailtok:{sha256}` | string (JSON) | 24 h or 1 h | Email verification and reset tokens |
| `lp:{env}:emailtok:user:{uid}:{purpose}` | string | same | Latest token pointer |
| `lp:{env}:lockout:{email-hash}:{ip}` | marker | remaining window | Avoids repeating lockout events |
| `asynq:*` | managed by Asynq | managed | Queues, scheduled and retry sets, archived tasks |

Nothing correctness-critical lives only in Redis: losing it loses at most the queue (recovered through the outbox and reconciliation), rate-limit counters, and email links (re-requested).

Degraded behaviour when Redis is down [D-044]: login, register, forgot-password and resend-verification return `503`; reads and bookings keep working; the outbox keeps filling in PostgreSQL and drains when Redis returns; `/readyz` fails so a load balancer can take the instance out of rotation (the API remains able to serve sessions through PostgreSQL if the operator chooses not to).

## 5. Email

Library: `wneessen/go-mail`, SMTP `smtp.gmail.com`, STARTTLS on port 587, authentication with a Google **App Password** (needs 2-Step Verification on the Google account) [Verified]. The App Password and sender address are local environment variables only. The `Mailer` interface has the SMTP implementation and a test fake. In development, real Google SMTP is used (D-043: no Mailpit container); a development guard sends only to addresses in an allow-list variable `EMAIL_DEV_ALLOWLIST` when `APP_ENV` is not `production`, so test data never emails strangers.

Limits [Verified]: a personal Gmail account sends at most **500 messages per rolling 24 hours** (Workspace 2,000). At one venue this is far above the expected volume. The hourly quota check warns at 400. Sender identity is the Gmail address with a display name `Lobby Padel`. SPF, DKIM and DMARC apply only if a custom domain is introduced later.

### 5.1 Template catalogue

Templates live in `internal/notification/templates/` as embedded `html/template` files: one shared `layout.html` and `layout.txt` (header with venue name, footer), and per template a `.html` and `.txt` body plus a subject line. All user data is escaped by `html/template`. Links are built from `WEB_BASE_URL`. A test renders every template with sample data and fails on missing fields. A development command (`cli email-preview <template>`) writes the rendered output to a file.

| Template | Trigger | Dedupe key | Main placeholders |
|---|---|---|---|
| `verify_email` | register, resend | none (secret link) | name, verify link, expiry |
| `reset_password` | forgot password | none | name, reset link, expiry |
| `already_registered` | register with an existing email | `already:{user}:{date}` | name, login and reset links |
| `booking_confirmed` | payment confirmed | `booking_confirmed:{booking}` | name, court, date, time range, total, booking link |
| `payment_expired` | hold expired | `payment_expired:{booking}` | name, court, date, time, rebooking link |
| `booking_cancelled` | player or admin cancellation of a confirmed booking | `booking_cancelled:{booking}` | name, court, date, time, who cancelled, refund status (`owed in full`, `not eligible`), amount |
| `refund_completed` | admin marks refunded | `refund_completed:{refund}` | name, amount, reference note (if the admin chose to share it) |
| `booking_reminder` | 24 hours before start | `reminder:{booking}` | name, court, date, time, venue address |
| `payment_late` | payment succeeded after the hold expired [D-041] | `payment_late:{payment}` | name, amount, booking details, "your booking was not confirmed, the venue will review" |

Rules: no admin-facing emails. Subjects are short and plain. No tracking pixels. The body never includes full payment details, only amounts and booking facts. The visible language is decided in README question 2 (English, Indonesian, or English with Indonesian added later through a message catalogue).

Each send updates `email_deliveries` (`attempts`, `status`, `sent_at`, a short `last_error` with no personal data). Permanent SMTP rejections (for example an invalid recipient) mark the delivery `FAILED` immediately without retrying.
