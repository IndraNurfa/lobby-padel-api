# lobby-padel-api

Backend for Lobby Padel court booking: a modular monolith in Go (Gin, GORM inside repositories only), PostgreSQL, Redis, Midtrans Snap (sandbox). The legacy system is a behavior reference only.

Status: **M9 admin features.** Accounts, venue and courts, availability, bookings, email, Midtrans payments, refunds, the ledger and the admin features work; a BCA virtual account payment has been checked against the real sandbox, the other methods not yet ([payments runbook](docs/runbooks/payments.md)). Money is never moved by the system: an admin pays a refund and records it ([refunds runbook](docs/runbooks/refunds.md)). Design lives in [`docs/planning`](docs/planning) (start with `05-engineering-roadmap.md` and `04-lld/README.md`).

## Requirements

- Go 1.27 or newer
- [golangci-lint](https://golangci-lint.run) v2 and [gitleaks](https://github.com/gitleaks/gitleaks) (`brew install golangci-lint gitleaks`)
- PostgreSQL 15+ and Redis, both **outside** this repository (needed from M1 and M2)

## Local setup

```bash
git clone https://github.com/IndraNurfa/lobby-padel-api.git
cd lobby-padel-api
make hooks      # enable the gitleaks pre-commit hook
cp .env.example .env   # fill in locally; .env is git-ignored
make check      # lint, test, build
```

`make help` lists all targets. `make scan` runs gitleaks over the history.

Set up the database once (roles, then migrations and seed), see [`docs/runbooks/database.md`](docs/runbooks/database.md):

```bash
set -a; . ./.env; set +a
go run ./cmd/migrate                      # MIGRATE_DATABASE_URL, role lobby_migrate
go run ./cmd/cli seed --profile init      # DATABASE_URL, role lobby_app
```

Run the API (needs a reachable PostgreSQL and Redis, see [`docs/configuration.md`](docs/configuration.md)). It refuses to start when the schema is behind the build:

```bash
make run        # loads variables from .env
```

Integration tests need a disposable PostgreSQL superuser URL (each test creates and drops its own database; never point it at a server you care about). Without `TEST_DATABASE_URL` they are skipped:

```bash
TEST_DATABASE_URL='postgres://...' make test
```

After editing `api/openapi.yaml`, run `make generate` and commit the result; CI fails on drift (`make generate-check`).

## Endpoints so far

`api/openapi.yaml` is the contract. Public: `GET /v1/venue`, `/v1/courts`, `/v1/availability`. Accounts: `/v1/auth/...` and `/v1/me`. Players: `/v1/bookings` (creating one needs an `Idempotency-Key` header), `/v1/bookings/{id}/payment` and `/v1/payments`. Midtrans posts to `/v1/payments/midtrans/notification`. Admin (`/v1/admin/...`): venue settings and hours, court types, courts, maintenance blocks and bookings (including walk-ins), payments and late-payment review, refunds (including undoing one wrongly marked paid), the ledger with summary and CSV export, user accounts, analytics, the audit log and system events.

To browse and try the API, set `SWAGGER_ENABLED=true`, start the api role and open `/docs` on its port (Swagger UI). It is off by default and always off in production.

## Accounts

Sign-up, email verification, login with rotating tokens, password reset and session management are under `/v1/auth` and `/v1/me` (see `api/openapi.yaml`).

```bash
go run ./cmd/cli create-admin --email you@example.com --name "Your Name"
```

The password is asked without echo, or read from `ADMIN_PASSWORD`. `go run ./cmd/cli seed --profile dev` adds a development admin and player, prints their passwords once, and adds a few sample bookings.

## Jobs and email

`cmd/scheduler` and `cmd/worker` deliver email; see [docs/runbooks/jobs.md](docs/runbooks/jobs.md).

## Rules

- Nothing is committed to `main` directly. One branch and one pull request per feature, small conventional commits.
- Secrets live only in local, git-ignored env files. `.env.example` holds variable names only.
- CI (lint, test, build, secret scan) must pass before merge.
