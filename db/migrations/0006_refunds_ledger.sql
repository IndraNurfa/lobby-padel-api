-- +goose Up
CREATE TABLE refunds (
  id          uuid PRIMARY KEY,
  venue_id    uuid NOT NULL REFERENCES venues(id),
  booking_id  uuid NOT NULL REFERENCES bookings(id),
  payment_id  uuid NOT NULL UNIQUE REFERENCES payments(id),
  amount      bigint NOT NULL CHECK (amount >= 0),
  status      text NOT NULL CHECK (status IN ('REFUND_PENDING','REFUNDED','NOT_ELIGIBLE')),
  reason      text NOT NULL CHECK (reason IN ('PLAYER_CANCEL','ADMIN_CANCEL','LATE_PAYMENT')),
  reference   text,
  note        text,
  resolved_by uuid REFERENCES users(id),
  resolved_at timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now(),
  CHECK (status <> 'REFUNDED' OR (reference IS NOT NULL AND resolved_by IS NOT NULL AND resolved_at IS NOT NULL))
);
CREATE INDEX refunds_pending_idx ON refunds (venue_id, created_at) WHERE status = 'REFUND_PENDING';

CREATE TABLE ledger_entries (
  id                     uuid PRIMARY KEY,
  venue_id               uuid NOT NULL REFERENCES venues(id),
  entry_type             text NOT NULL CHECK (entry_type IN
    ('PAYMENT_RECEIVED','OFFLINE_PAYMENT_RECORDED','REFUND_OWED','REFUND_PAID','REVERSAL')),
  cash_delta             bigint NOT NULL DEFAULT 0,
  refund_liability_delta bigint NOT NULL DEFAULT 0,
  method                 text,
  booking_id             uuid REFERENCES bookings(id),
  payment_id             uuid REFERENCES payments(id),
  refund_id              uuid REFERENCES refunds(id),
  reverses_entry_id      uuid REFERENCES ledger_entries(id),
  recorded_by            uuid REFERENCES users(id),
  note                   text,
  occurred_at            timestamptz NOT NULL,
  created_at             timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ledger_time_idx ON ledger_entries (venue_id, occurred_at);

-- +goose Down
DROP TABLE ledger_entries, refunds;
