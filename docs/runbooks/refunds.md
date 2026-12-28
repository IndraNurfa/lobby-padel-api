# Refunds and ledger

The system never moves money. It records what is owed; an admin pays it outside the system and marks it paid.

## When a refund exists

| What happened | Refund |
|---|---|
| Player cancels a paid booking more than `refund_cutoff_hours` before the start | `REFUND_PENDING`, full amount |
| Player cancels at or inside the cutoff | `NOT_ELIGIBLE`, recorded only |
| Admin cancels a paid booking | `REFUND_PENDING`, full amount |
| Unpaid hold cancelled or expired | none |
| Late or wrong-amount payment, admin answers `REFUND_OWED` | `REFUND_PENDING`, the amount received |

## Paying a refund

1. `GET /v1/admin/refunds` lists what is waiting.
2. Pay the money back outside the system, any way that suits: bank transfer, cash, or the Midtrans dashboard for the methods it can refund (bank virtual accounts cannot be refunded there). The list shows the customer's name, email and masked phone; the full phone number is on the user's detail.
3. `POST /v1/admin/refunds/{id}/resolve` with `reference` (required) and `note`. The player gets an email with the amount and the `reference` (never the `note`), so put the transfer reference there and nothing private. This works once; a second call answers 409.

## Late payments

`GET /v1/admin/payments?review_status=NEEDS_REVIEW`, then `POST /v1/admin/payments/{id}/review` with `action` (`REFUND_OWED` or `NO_REFUND`) and a `note`.

## Ledger

`/v1/admin/ledger`, `/summary` and `/export.csv`. Entries are never changed or deleted.

## Marked paid by mistake

`POST /v1/admin/refunds/{id}/reverse` with a `reason`, for example when the transfer bounced. The refund waits again, the ledger gets a `REVERSAL` entry and the audit log keeps the old reference. **The player is not emailed about the reversal**: tell them yourself. Resolving it again sends the completion email with the new reference.

## `LEDGER_INVARIANT_BROKEN`

Checked every 5 minutes (`ledger_invariant_ok` is 0). The refunds the ledger says are owed differ from the sum of `REFUND_PENDING` refunds, which means a bug or a manual change in the database. Do not edit ledger rows. Find the refund without a matching entry:

```sql
SELECT r.id, r.status, r.amount, coalesce(sum(l.refund_liability_delta), 0) AS in_ledger
FROM refunds r LEFT JOIN ledger_entries l ON l.refund_id = r.id
GROUP BY r.id
HAVING coalesce(sum(l.refund_liability_delta), 0) <> CASE WHEN r.status = 'REFUND_PENDING' THEN r.amount ELSE 0 END;
```
