# ADR 0009: SQL migrations with goose, run by a one-off job

Status: Accepted (HLA approved 2026-12-20)

## Context
GORM `AutoMigrate` cannot express exclusion constraints or reliable check constraints.

## Decision
goose SQL files, applied only by the `migrate` role, never at app start. The app database role cannot run DDL.

## Alternatives considered
GORM AutoMigrate; golang-migrate; Atlas.

## Consequences
GORM is used only for reads and writes inside repositories. HLA 5.4.
