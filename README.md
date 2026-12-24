# lobby-padel-api

Backend for Lobby Padel court booking: a modular monolith in Go (Gin, GORM inside repositories only), PostgreSQL, Redis, Midtrans Snap (sandbox). The legacy system is a behavior reference only.

Status: **M1 platform layer.** The `api` role starts, serves `/healthz` and `/readyz`, and exposes `/metrics` on an internal port. Business modules arrive from M3. Design lives in [`docs/planning`](docs/planning) (start with `05-engineering-roadmap.md` and `04-lld/README.md`).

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

`api/openapi.yaml` is the contract. Public: `GET /v1/venue`, `/v1/courts`, `/v1/availability`. Admin (`/v1/admin/...`): venue settings and hours, court types, courts and maintenance blocks. Until the identity module (M5) is in place the running API has no identity provider, so **every admin route answers 401**.

## Accounts

Sign-up, email verification, login with rotating tokens, password reset and session management are under `/v1/auth` and `/v1/me` (see `api/openapi.yaml`).

```bash
go run ./cmd/cli create-admin --email you@example.com --name "Your Name"
```

The password is asked without echo, or read from `ADMIN_PASSWORD`. `go run ./cmd/cli seed --profile dev` adds a development admin and player and prints their passwords once.

## Jobs and email

`cmd/scheduler` and `cmd/worker` deliver email; see [docs/runbooks/jobs.md](docs/runbooks/jobs.md).

## Rules

- Nothing is committed to `main` directly. One branch and one pull request per feature, small conventional commits.
- Secrets live only in local, git-ignored env files. `.env.example` holds variable names only.
- CI (lint, test, build, secret scan) must pass before merge.
