# Database runbook

PostgreSQL runs outside the application's compose file. This page covers the
one-time setup, migrations, seeding and the local integration-test database.
Design reference: `docs/planning/04-lld/02-database.md` and
`09-testing-migration.md` section 5.

## Roles

| Role | Purpose | Used by |
|---|---|---|
| `lobby_migrate` | Owns the database and every object. Runs DDL. | the `migrate` binary only |
| `lobby_app` | `SELECT`/`INSERT`/`UPDATE`/`DELETE` as granted per table. No DDL, no `TRUNCATE`. Append-only tables allow only `SELECT` and `INSERT`. | api, worker, scheduler, cli |
| `lobby_readonly` | `SELECT` only (optional, for the operator and dashboards). | humans |

The exact per-table privileges are asserted by `TestAppPrivilegeMatrix`.

## One-time setup (operator)

Run as a superuser (or a role with `CREATEROLE` and `CREATEDB`). Choose the
passwords yourself and keep them in your local, git-ignored env files only.

```sql
CREATE ROLE lobby_migrate  LOGIN PASSWORD '<choose-a-password>';
CREATE ROLE lobby_app      LOGIN PASSWORD '<choose-a-password>';
CREATE ROLE lobby_readonly LOGIN PASSWORD '<choose-a-password>';
CREATE DATABASE lobby_padel OWNER lobby_migrate;
```

The extensions `btree_gist`, `citext` and `pgcrypto` are created by migration
`0001`. They are "trusted" extensions in PostgreSQL 13 and newer, so the
database owner can create them. If your provider forbids it, ask a superuser to
run `CREATE EXTENSION btree_gist; CREATE EXTENSION citext; CREATE EXTENSION pgcrypto;`
in the `lobby_padel` database once, before the first migration.

Migration `0001` fails with a clear message when `lobby_app` or
`lobby_readonly` does not exist.

Put the URLs in `.env` (names only are listed in `.env.example`):

- `MIGRATE_DATABASE_URL` uses `lobby_migrate`, for the `migrate` binary.
- `DATABASE_URL` uses `lobby_app`, for every other role.

## Migrate

```bash
set -a; . ./.env; set +a
go run ./cmd/migrate            # apply all pending migrations
go run ./cmd/migrate version    # print current and latest known version
```

- Run it once before deploying a new application version, never from
  application pods.
- Migrations are forward-only outside development. Each file has a
  `-- +goose Down` section for local use only.
- Compatibility is expand then contract: a column is dropped or renamed only in
  a release after the code stopped using it.
- At start the api (and worker, scheduler) check the schema version and refuse
  to run when it is behind the build. A schema that is *ahead* is accepted so a
  rolling deploy keeps old pods healthy.

## Seed

```bash
go run ./cmd/cli seed --profile init
```

Creates the venue (Asia/Jakarta), weekday 07:00 to 22:00 and weekend 07:00 to
23:00 hours, the Outdoor (250,000) and Indoor (350,000) court types, and four
courts. It adds no users, writes one `audit_log` row, and does nothing when a
venue already exists, so admin edits are never overwritten. The `dev` profile
arrives with identity (M5) and always refuses `staging` and `production`.

## Append-only tables

`audit_log`, `ledger_entries`, `payment_history` and `booking_history` accept
only `INSERT` and `SELECT` from the app role. A trigger additionally rejects
`UPDATE`, `DELETE` and `TRUNCATE` for every role, including the owner. A
correction is a new row (for the ledger, a `REVERSAL`). If a migration ever has
to repair data in one of these tables, drop the trigger in that migration,
repair, and recreate it, and say so in the pull request.

## Integration tests

Tests that need PostgreSQL read `TEST_DATABASE_URL` (a superuser on a throwaway
server) and are skipped without it. Each test creates its own database and drops
it afterwards, and creates the three roles on that server if they are missing.
The helper refuses a non-local host unless `TEST_DATABASE_ALLOW_REMOTE=1`.
Never point it at a server you care about.

```bash
CID=$(docker run -d --rm -e POSTGRES_PASSWORD=pw -p 127.0.0.1::5432 postgres:16-alpine)
PORT=$(docker port "$CID" 5432 | cut -d: -f2)
export TEST_DATABASE_URL="postgres://postgres:pw@127.0.0.1:$PORT/postgres?sslmode=disable"
make check
docker stop "$CID"
```

CI uses a service container with the same variable.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `database role lobby_app does not exist` | Create the roles first (see One-time setup). |
| `permission denied to create extension` | Ask a superuser to create the three extensions once. |
| API refuses to start: `schema is behind` | Run the `migrate` binary with `MIGRATE_DATABASE_URL`. |
| `exclusion constraint court_claims_no_overlap` (23P01) | Expected: the slot is taken. The booking service maps it to a conflict response. |
| `table ... is append-only` (23001) | Intended. Insert a correcting row instead. |
