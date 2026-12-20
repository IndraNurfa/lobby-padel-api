-- +goose Up
CREATE TABLE audit_log (
  id          uuid PRIMARY KEY,
  venue_id    uuid REFERENCES venues(id),
  actor_id    uuid REFERENCES users(id),
  actor_label text NOT NULL,
  action      text NOT NULL,
  target_type text NOT NULL,
  target_id   uuid,
  details     jsonb NOT NULL DEFAULT '{}',
  request_id  text,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_time_idx ON audit_log (venue_id, created_at DESC);

-- No foreign keys on purpose: purging never cascades and an event about a
-- failed transaction can still be stored.
CREATE TABLE system_events (
  id          uuid PRIMARY KEY,
  severity    text NOT NULL CHECK (severity IN ('INFO','WARN','ERROR')),
  type        text NOT NULL,
  occurred_at timestamptz NOT NULL DEFAULT now(),
  user_id     uuid,
  booking_id  uuid,
  payment_id  uuid,
  request_id  text,
  trace_id    text,
  details     jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX system_events_idx ON system_events (occurred_at DESC, severity, type);

-- +goose Down
DROP TABLE system_events, audit_log;
