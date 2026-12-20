# lobby-padel-api

Backend for Lobby Padel court booking: a modular monolith in Go (Gin, GORM inside repositories only), PostgreSQL, Redis, Midtrans Snap (sandbox). The legacy system is a behavior reference only.

Status: **M0 skeleton.** The binary is a placeholder; the platform layer arrives in M1. Design lives in [`docs/planning`](docs/planning) (start with `05-engineering-roadmap.md` and `04-lld/README.md`).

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

## Rules

- Nothing is committed to `main` directly. One branch and one pull request per feature, small conventional commits.
- Secrets live only in local, git-ignored env files. `.env.example` holds variable names only.
- CI (lint, test, build, secret scan) must pass before merge.
