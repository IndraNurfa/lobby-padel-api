-- +goose Up
CREATE TABLE email_deliveries (
  id         uuid PRIMARY KEY,
  user_id    uuid REFERENCES users(id),
  template   text NOT NULL,
  dedupe_key text NOT NULL UNIQUE,
  status     text NOT NULL CHECK (status IN ('QUEUED','SENT','FAILED')),
  attempts   int  NOT NULL DEFAULT 0,
  last_error text,
  sent_at    timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE outbox_events (
  id             uuid PRIMARY KEY,
  event_type     text NOT NULL,
  aggregate_type text NOT NULL,
  aggregate_id   uuid NOT NULL,
  payload        jsonb NOT NULL,
  status         text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','SENT')),
  attempts       int NOT NULL DEFAULT 0,
  available_at   timestamptz NOT NULL DEFAULT now(),
  created_at     timestamptz NOT NULL DEFAULT now(),
  sent_at        timestamptz
);
CREATE INDEX outbox_pending_idx ON outbox_events (available_at) WHERE status = 'PENDING';

CREATE TABLE idempotency_keys (
  user_id         uuid NOT NULL REFERENCES users(id),
  key             uuid NOT NULL,
  request_hash    bytea NOT NULL,
  status          text NOT NULL CHECK (status IN ('IN_PROGRESS','DONE')),
  response_status int,
  response_body   jsonb,
  created_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, key)
);

-- +goose Down
DROP TABLE idempotency_keys, outbox_events, email_deliveries;
