# Jobs and email

Three processes: `cmd/api` (writes), `cmd/scheduler` (moves the outbox to Redis and runs the periodic loops; only one replica is active) and `cmd/worker` (sends). Email needs **both** the scheduler and the worker.

```bash
make run-scheduler
```

```bash
make run-worker
```

## Booking loops

The scheduler runs `expire_holds` every minute (unpaid holds past their deadline become `EXPIRED`, the court is freed, the player gets an email) and `send_reminders` every 15 minutes (confirmed online bookings starting within 24 hours that were booked more than 24 hours ahead). Both are safe to run again. Without a scheduler, a new booking still frees an expired hold in its own time range, and availability ignores expired holds.

## Payment loop and tasks

`reconcile_payments` runs every 5 minutes and queues `payment:reconcile` for each Midtrans payment still pending after 2 minutes. `payment:cancel_midtrans` follows the cancellation of a booking with a pending payment. See [payments](payments.md).

## Checking the email settings

`EMAIL_DEV_ALLOWLIST` must contain the recipient unless `APP_ENV=production`.

```bash
set -a; . ./.env; set +a; go run ./cmd/cli email-test --to you@example.com
```

To look at a template without sending: `go run ./cmd/cli email-preview booking_confirmed`.

## When an email is stuck

1. `system_events` shows what happened: `OUTBOX_STUCK` (the scheduler cannot reach Redis, or no scheduler is running), `EMAIL_FAILED`, `JOB_DEAD_LETTER`, `SCHEDULER_LOOP_FAILED`.
2. `email_deliveries.last_error` gives a category. It never holds addresses.
3. A task with no retries left is archived in Redis:

```bash
go run github.com/hibiken/asynq/tools/asynq@latest task list --queue=critical --state=archived
```

4. To send it again, first set the delivery back to `QUEUED` (the worker skips finished ones), then run the task:

```sql
UPDATE email_deliveries SET status = 'QUEUED' WHERE id = '<delivery id>';
```

```bash
go run github.com/hibiken/asynq/tools/asynq@latest task run --queue=critical --id=<task id>
```

The CLI takes `--uri`, `--db` and `--password` for a Redis that is not on localhost.
