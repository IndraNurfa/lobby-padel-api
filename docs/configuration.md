# Configuration reference

The process reads configuration from environment variables. It **refuses to start** when a required value is missing or malformed, and it reports every problem at once. No secret has a default. Error messages never contain secret values. Source of truth: `internal/platform/config`.

For local work, copy `.env.example` to `.env` (git-ignored) and run `make run`.

## Variables

"Needed by" lists the roles that read the variable: **api**, **worker**, **scheduler**, **cli** (all four load the full set) and **migrate** (loads only the database variables below).

| Variable | Required | Default | Needed by | Meaning and validation |
|---|---|---|---|---|
| `APP_ENV` | yes | | all | `development`, `test`, `staging` or `production` |
| `LOG_LEVEL` | no | `info` | all | `debug`, `info`, `warn` or `error` |
| `HTTP_ADDR` | no | `:8080` | non-migrate | listen address of the public API |
| `METRICS_ADDR` | no | `:9090` | non-migrate | listen address of the internal `/metrics` port. Never expose it through the ingress |
| `DATABASE_URL` | yes | | non-migrate | PostgreSQL URL of the app role (no DDL). Scheme `postgres` or `postgresql` |
| `MIGRATE_DATABASE_URL` | migrate only | | migrate | PostgreSQL URL of the migrate role (DDL) |
| `REDIS_URL` | yes | | non-migrate | scheme `redis` or `rediss` |
| `JWT_KEYS` | yes | | non-migrate | JSON object `{"kid":"base64key"}`, each key at least 32 bytes |
| `JWT_ACTIVE_KID` | yes | | non-migrate | key id used to sign; must be in `JWT_KEYS` |
| `TOKEN_HMAC_KEY` | yes | | non-migrate | base64, at least 32 bytes (HMAC of tokens at rest) |
| `TOKEN_HMAC_KID` | yes | | non-migrate | id of that key |
| `PHONE_ENC_KEYS` | yes | | non-migrate | JSON object `{"1":"base64key"}`; ids are integers 1 to 255 (one byte in the ciphertext), each key exactly 32 bytes (AES-256) |
| `PHONE_ENC_ACTIVE_KID` | yes | | non-migrate | id used to encrypt; must be in `PHONE_ENC_KEYS` |
| `MIDTRANS_SERVER_KEY` | yes | | non-migrate | sandbox server key. Local env file only |
| `MIDTRANS_SIGNATURE_KEY` | no | the server key | non-migrate | Signature Secret Key, verifies notifications. Needed once it differs from the server key. Local env file only |
| `MIDTRANS_CLIENT_KEY` | yes | | non-migrate | sandbox client key |
| `MIDTRANS_BASE_URL` | no | `https://app.sandbox.midtrans.com` | non-migrate | http or https URL; Snap, which creates payment pages |
| `MIDTRANS_API_URL` | no | `https://api.sandbox.midtrans.com` | non-migrate | http or https URL; status and cancel |
| `SMTP_HOST`, `SMTP_USERNAME`, `SMTP_FROM` | yes | | non-migrate | Google SMTP account and sender |
| `SMTP_PORT` | yes | | non-migrate | STARTTLS port; use 587 (465 is refused) |
| `SMTP_PASSWORD` | yes | | non-migrate | Google App Password. Local env file only |
| `EMAIL_DEV_ALLOWLIST` | no | empty (nothing is sent) | non-migrate | comma-separated addresses; only these receive mail when `APP_ENV` is not `production` |
| `WEB_BASE_URL` | yes | | non-migrate | http or https URL, used for email links and the Midtrans finish URL |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | no | empty (tracing exports nothing) | non-migrate | http or https URL of the OTLP/HTTP collector |
| `SWAGGER_ENABLED` | no | `false` | non-migrate | forced off when `APP_ENV=production` |
| `TRUSTED_PROXIES` | no | empty (no proxy trusted) | non-migrate | comma-separated CIDRs; `X-Forwarded-For` is honoured only from these |

Key rotation: add the new key to the JSON map, switch the `*_ACTIVE_KID`, and keep the old key until nothing uses it (JWT: at least 10 minutes, longer than the access token lifetime; phone numbers: until `cli reencrypt-phones` has run).

`ADMIN_PASSWORD` (optional) is read only by `cli create-admin`; without it the command asks at the terminal.

## Variables used only by tests

| Variable | Meaning |
|---|---|
| `TEST_DATABASE_URL` | PostgreSQL for integration tests. Without it those tests are skipped. CI starts a service container |
| `TEST_REDIS_URL` | Real Redis for the connectivity test. Without it the test is skipped (other Redis tests use an in-process fake) |

Use a disposable database for `TEST_DATABASE_URL`: tests create and drop their own tables but must never be pointed at real data.
