-- +goose Up
CREATE TABLE users (
  id                uuid PRIMARY KEY,
  venue_id          uuid REFERENCES venues(id),
  email             citext NOT NULL UNIQUE,
  full_name         text NOT NULL,
  phone_enc         bytea,
  password_hash     text NOT NULL,
  role              text NOT NULL CHECK (role IN ('PLAYER','ADMIN')),
  status            text NOT NULL CHECK (status IN ('PENDING_VERIFICATION','ACTIVE','SUSPENDED')),
  suspended_reason  text,
  suspended_at      timestamptz,
  email_verified_at timestamptz,
  last_login_at     timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  CHECK ((role = 'ADMIN') = (venue_id IS NOT NULL)),
  CHECK (status <> 'SUSPENDED' OR suspended_reason IS NOT NULL)
);

CREATE TABLE sessions (
  id                  uuid PRIMARY KEY,
  user_id             uuid NOT NULL REFERENCES users(id),
  access_token_hmac   bytea NOT NULL,
  access_expires_at   timestamptz NOT NULL,
  absolute_expires_at timestamptz NOT NULL,
  user_agent          text,
  ip                  inet,
  created_at          timestamptz NOT NULL DEFAULT now(),
  last_used_at        timestamptz NOT NULL DEFAULT now(),
  revoked_at          timestamptz,
  revoked_reason      text CHECK (revoked_reason IN
    ('LOGOUT','LOGOUT_ALL','PASSWORD_CHANGE','PASSWORD_RESET','REUSE_DETECTED','SUSPENDED','ADMIN','USER_REVOKED'))
);
CREATE INDEX sessions_user_idx ON sessions (user_id) WHERE revoked_at IS NULL;

CREATE TABLE refresh_tokens (
  id          uuid PRIMARY KEY,
  session_id  uuid NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  token_hmac  bytea NOT NULL UNIQUE,
  issued_at   timestamptz NOT NULL DEFAULT now(),
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,
  replaced_by uuid REFERENCES refresh_tokens(id)
);
CREATE INDEX refresh_tokens_session_idx ON refresh_tokens (session_id);

-- +goose Down
DROP TABLE refresh_tokens, sessions, users;
