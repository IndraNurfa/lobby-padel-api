# Payments (Midtrans sandbox)

## Setup

1. Put `MIDTRANS_SERVER_KEY`, `MIDTRANS_CLIENT_KEY` and `MIDTRANS_SIGNATURE_KEY` (sandbox, dashboard Settings > Access Keys) in the local `.env`. Never paste them anywhere else.
2. Midtrans must reach the API. Start a public tunnel to the API port and set, in the Midtrans sandbox dashboard, the payment notification URL to `https://<tunnel host>/v1/payments/midtrans/notification`.
3. Run the API, the scheduler and the worker. Without the scheduler and worker, missed notifications are not repaired and no email is sent.

## A payment did not confirm its booking

Look at the payment and its history:

```sql
SELECT order_id, status, is_late, review_status, review_reason FROM payments WHERE booking_id = '<booking id>';
SELECT from_status, to_status, source, midtrans_status, note, created_at FROM payment_history WHERE payment_id = '<payment id>' ORDER BY created_at;
```

- Still `PENDING`: the notification has not arrived. Reconciliation asks Midtrans every 5 minutes.
- `PAID` with `NEEDS_REVIEW`: the money arrived too late, for a cancelled booking, or with another amount. The booking is deliberately untouched and the player was emailed. The review endpoint arrives in a later milestone.
- `FAILED` with a note: Midtrans refused or did not answer when the page was requested. The player can try again.

## Webhook problems

| `system_events` type | Meaning |
|---|---|
| `WEBHOOK_SIGNATURE_INVALID` | Wrong `MIDTRANS_SIGNATURE_KEY` (it is not the server key since 28 October 2026), or someone else is posting |
| `WEBHOOK_UNKNOWN_ORDER` | A signed notification for an order we do not have, often another environment using the same key |
| `RECONCILIATION_FIXED` | A notification was missed; check the tunnel or the dashboard URL |
| `PAYMENT_LATE`, `PAYMENT_AMOUNT_MISMATCH` | Money needs a decision |

## Still to check in the sandbox

Built from the Midtrans documentation and a fake server, not yet verified against the real sandbox:

- the `enabled_payments` identifiers (`bca_va`, `bni_va`, `bri_va`, `permata_va`, `cimb_va`, `echannel`, `other_qris`, `gopay`, `shopeepay`);
- each method's shortest and longest expiry (a hold can be as short as 15 minutes);
- that order ids such as `LP-<32 hex>-2` are accepted;
- that no enabled method requires customer details (none are sent);
- the status and cancel answers for an order with no transaction;
- a real payment from page to confirmed booking and email.
