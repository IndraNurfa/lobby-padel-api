-- +goose Up
CREATE TABLE venues (
  id                            uuid PRIMARY KEY,
  name                          text NOT NULL,
  timezone                      text NOT NULL DEFAULT 'Asia/Jakarta',
  hold_window_minutes           int  NOT NULL DEFAULT 1440 CHECK (hold_window_minutes BETWEEN 15 AND 4320),
  hold_end_before_start_minutes int  NOT NULL DEFAULT 60,
  min_online_lead_minutes       int  NOT NULL DEFAULT 75,
  max_advance_days              int  NOT NULL DEFAULT 30,
  max_booking_hours             int  NOT NULL DEFAULT 3 CHECK (max_booking_hours BETWEEN 1 AND 3),
  max_unpaid_holds              int  NOT NULL DEFAULT 2,
  refund_cutoff_hours           int  NOT NULL DEFAULT 24,
  created_at                    timestamptz NOT NULL DEFAULT now(),
  updated_at                    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE venue_hours (
  venue_id   uuid NOT NULL REFERENCES venues(id),
  day_type   text NOT NULL CHECK (day_type IN ('WEEKDAY','WEEKEND')),
  open_time  time NOT NULL,
  close_time time NOT NULL,
  PRIMARY KEY (venue_id, day_type),
  CHECK (open_time < close_time),
  CHECK (date_part('minute', open_time) = 0 AND date_part('minute', close_time) = 0)
);

CREATE TABLE court_types (
  id            uuid PRIMARY KEY,
  venue_id      uuid NOT NULL REFERENCES venues(id),
  name          text NOT NULL,
  hourly_price  bigint NOT NULL CHECK (hourly_price >= 0),
  is_active     boolean NOT NULL DEFAULT true,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (venue_id, name)
);

CREATE TABLE courts (
  id            uuid PRIMARY KEY,
  venue_id      uuid NOT NULL REFERENCES venues(id),
  court_type_id uuid NOT NULL REFERENCES court_types(id),
  name          text NOT NULL,
  is_active     boolean NOT NULL DEFAULT true,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (venue_id, name)
);

-- +goose Down
DROP TABLE courts, court_types, venue_hours, venues;
