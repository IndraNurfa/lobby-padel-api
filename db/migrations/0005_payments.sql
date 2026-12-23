-- +goose Up
CREATE TABLE payments (
  id                      uuid PRIMARY KEY,
  venue_id                uuid NOT NULL REFERENCES venues(id),
  booking_id              uuid NOT NULL REFERENCES bookings(id),
  provider                text NOT NULL CHECK (provider IN ('MIDTRANS','OFFLINE')),
  order_id                text UNIQUE,
  status                  text NOT NULL CHECK (status IN ('PENDING','PAID','FAILED','EXPIRED','CANCELLED')),
  amount                  bigint NOT NULL CHECK (amount >= 0),
  method                  text,
  snap_token              text,
  snap_redirect_url       text,
  midtrans_transaction_id text,
  expires_at              timestamptz,
  paid_at                 timestamptz,
  is_late                 boolean NOT NULL DEFAULT false,
  review_status           text NOT NULL DEFAULT 'NONE'
                          CHECK (review_status IN ('NONE','NEEDS_REVIEW','RESOLVED_REFUND','RESOLVED_NO_REFUND')),
  review_reason           text CHECK (review_reason IN ('HOLD_EXPIRED','BOOKING_NOT_PENDING','PAYMENT_NOT_PENDING','AMOUNT_MISMATCH')),
  review_note             text,
  reviewed_by             uuid REFERENCES users(id),
  reviewed_at             timestamptz,
  created_at              timestamptz NOT NULL DEFAULT now(),
  updated_at              timestamptz NOT NULL DEFAULT now(),
  CHECK ((provider = 'MIDTRANS') = (order_id IS NOT NULL))
);
CREATE UNIQUE INDEX payments_one_pending_idx ON payments (booking_id) WHERE status = 'PENDING' AND provider = 'MIDTRANS';
CREATE INDEX payments_booking_idx ON payments (booking_id);
CREATE INDEX payments_review_idx  ON payments (venue_id, created_at) WHERE review_status = 'NEEDS_REVIEW';
CREATE INDEX payments_open_idx    ON payments (created_at) WHERE status = 'PENDING' AND provider = 'MIDTRANS';

CREATE TABLE payment_history (
  id              uuid PRIMARY KEY,
  payment_id      uuid NOT NULL REFERENCES payments(id),
  from_status     text,
  to_status       text NOT NULL,
  source          text NOT NULL CHECK (source IN ('WEBHOOK','RECONCILIATION','SYSTEM','ADMIN')),
  midtrans_status text,
  note            text,
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX payment_history_payment_idx ON payment_history (payment_id, created_at);

CREATE TABLE payment_events (
  id              uuid PRIMARY KEY,
  order_id        text NOT NULL,
  event_key       text NOT NULL UNIQUE,
  signature_valid boolean NOT NULL,
  payload         jsonb NOT NULL,
  received_at     timestamptz NOT NULL DEFAULT now(),
  processed_at    timestamptz,
  outcome         text
);
CREATE INDEX payment_events_order_idx ON payment_events (order_id);

-- +goose Down
DROP TABLE payment_events, payment_history, payments;
