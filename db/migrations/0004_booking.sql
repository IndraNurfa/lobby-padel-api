-- +goose Up
CREATE TABLE bookings (
  id                    uuid PRIMARY KEY,
  venue_id              uuid NOT NULL REFERENCES venues(id),
  court_id              uuid NOT NULL REFERENCES courts(id),
  user_id               uuid REFERENCES users(id),
  kind                  text NOT NULL CHECK (kind IN ('ONLINE','WALK_IN')),
  status                text NOT NULL CHECK (status IN ('PENDING_PAYMENT','CONFIRMED','CANCELLED','EXPIRED')),
  starts_at             timestamptz NOT NULL,
  ends_at               timestamptz NOT NULL,
  hours                 int NOT NULL CHECK (hours BETWEEN 1 AND 3),
  hourly_price_snapshot bigint NOT NULL CHECK (hourly_price_snapshot >= 0),
  total_amount          bigint NOT NULL CHECK (total_amount >= 0),
  hold_expires_at       timestamptz,
  customer_name         text,
  customer_phone_enc    bytea,
  created_by            uuid NOT NULL REFERENCES users(id),
  confirmed_at          timestamptz,
  cancelled_at          timestamptz,
  cancelled_by          uuid REFERENCES users(id),
  cancel_reason         text,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  CHECK (ends_at > starts_at),
  CHECK (date_part('minute', starts_at) = 0 AND date_part('second', starts_at) = 0
     AND date_part('minute', ends_at)   = 0 AND date_part('second', ends_at)   = 0),
  CHECK (ends_at = starts_at + hours * interval '1 hour'),
  CHECK (total_amount = hourly_price_snapshot * hours),
  CHECK ((kind = 'ONLINE' AND user_id IS NOT NULL) OR
         (kind = 'WALK_IN' AND user_id IS NULL AND customer_name IS NOT NULL AND status = 'CONFIRMED')),
  CHECK ((status = 'PENDING_PAYMENT') = (hold_expires_at IS NOT NULL))
);
CREATE INDEX bookings_user_idx   ON bookings (user_id, starts_at DESC);
CREATE INDEX bookings_court_idx  ON bookings (court_id, starts_at);
CREATE INDEX bookings_venue_idx  ON bookings (venue_id, starts_at DESC);
CREATE INDEX bookings_hold_idx   ON bookings (hold_expires_at) WHERE status = 'PENDING_PAYMENT';
CREATE INDEX bookings_status_idx ON bookings (venue_id, status, starts_at);

CREATE TABLE court_blocks (
  id           uuid PRIMARY KEY,
  venue_id     uuid NOT NULL REFERENCES venues(id),
  court_id     uuid NOT NULL REFERENCES courts(id),
  starts_at    timestamptz NOT NULL,
  ends_at      timestamptz NOT NULL,
  reason       text NOT NULL,
  created_by   uuid NOT NULL REFERENCES users(id),
  cancelled_at timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now(),
  CHECK (ends_at > starts_at)
);

CREATE TABLE court_claims (
  id          uuid PRIMARY KEY,
  venue_id    uuid NOT NULL REFERENCES venues(id),
  court_id    uuid NOT NULL REFERENCES courts(id),
  kind        text NOT NULL CHECK (kind IN ('BOOKING','BLOCK')),
  booking_id  uuid UNIQUE REFERENCES bookings(id),
  block_id    uuid UNIQUE REFERENCES court_blocks(id),
  during      tstzrange NOT NULL,
  expires_at  timestamptz,
  CHECK ((kind = 'BOOKING' AND booking_id IS NOT NULL AND block_id IS NULL) OR
         (kind = 'BLOCK'   AND block_id   IS NOT NULL AND booking_id IS NULL)),
  CHECK (lower_inc(during) AND NOT upper_inc(during)),
  -- isfinite is NULL for a missing bound and a CHECK passes on NULL, hence coalesce.
  CHECK (coalesce(isfinite(lower(during)) AND isfinite(upper(during)), false)),
  CHECK (date_part('minute', lower(during)) = 0 AND date_part('second', lower(during)) = 0
     AND date_part('minute', upper(during)) = 0 AND date_part('second', upper(during)) = 0),
  CONSTRAINT court_claims_no_overlap EXCLUDE USING gist (court_id WITH =, during WITH &&)
);
CREATE INDEX court_claims_expiry_idx ON court_claims (expires_at) WHERE expires_at IS NOT NULL;

CREATE TABLE booking_history (
  id          uuid PRIMARY KEY,
  booking_id  uuid NOT NULL REFERENCES bookings(id),
  from_status text,
  to_status   text NOT NULL,
  actor_type  text NOT NULL CHECK (actor_type IN ('PLAYER','ADMIN','SYSTEM','WEBHOOK')),
  actor_id    uuid REFERENCES users(id),
  reason      text,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX booking_history_booking_idx ON booking_history (booking_id, created_at);

-- +goose Down
DROP TABLE booking_history, court_claims, court_blocks, bookings;
