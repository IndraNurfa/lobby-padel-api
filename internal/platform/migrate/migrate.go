// Package migrate runs goose migrations and verifies the schema version
// (LLD 09 section 5). Only the migrate role runs DDL; every other role only
// calls CheckVersion at start.
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pressly/goose/v3"
)

// ErrSchemaBehind means the database has fewer migrations than the binary.
var ErrSchemaBehind = errors.New("database schema is behind this build; run the migrate role first")

func provider(db *sql.DB, fsys fs.FS) (*goose.Provider, error) {
	return goose.NewProvider(goose.DialectPostgres, db, fsys)
}

// Latest returns the highest migration version contained in fsys, taken from
// the NNNN_description.sql file names.
func Latest(fsys fs.FS) (int64, error) {
	names, err := fs.Glob(fsys, "[0-9]*.sql")
	if err != nil {
		return 0, fmt.Errorf("migrate: list migrations: %w", err)
	}
	var max int64
	for _, n := range names {
		num, _, ok := strings.Cut(n, "_")
		if !ok {
			return 0, fmt.Errorf("migrate: file %q does not match NNNN_description.sql", n)
		}
		v, err := strconv.ParseInt(num, 10, 64)
		if err != nil || v <= 0 {
			return 0, fmt.Errorf("migrate: file %q does not match NNNN_description.sql", n)
		}
		if v > max {
			max = v
		}
	}
	return max, nil
}

// Up applies all pending migrations and returns how many ran.
func Up(ctx context.Context, db *sql.DB, fsys fs.FS) (int, error) {
	p, err := provider(db, fsys)
	if err != nil {
		return 0, fmt.Errorf("migrate: provider: %w", err)
	}
	res, err := p.Up(ctx)
	if err != nil {
		return len(res), fmt.Errorf("migrate: up: %w", err)
	}
	return len(res), nil
}

// Version returns the current database version (0 when never migrated).
func Version(ctx context.Context, db *sql.DB, fsys fs.FS) (int64, error) {
	p, err := provider(db, fsys)
	if err != nil {
		return 0, fmt.Errorf("migrate: provider: %w", err)
	}
	v, err := p.GetDBVersion(ctx)
	if err != nil {
		return 0, fmt.Errorf("migrate: version: %w", err)
	}
	return v, nil
}

// CheckVersion is the API start guard. It reads the version table (SELECT
// only, so the app role suffices) and fails when the schema does not match
// the embedded migrations. A schema AHEAD of this build is accepted: with
// expand-then-contract migrations the old code keeps working while a rollout
// is in progress (LLD 09 section 5).
func CheckVersion(ctx context.Context, db *sql.DB, fsys fs.FS) error {
	want, err := Latest(fsys)
	if err != nil {
		return err
	}
	var got int64
	// Read directly: goose's provider would try to create the table.
	err = db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&got)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42P01" { // undefined_table: never migrated
		return fmt.Errorf("%w (database has no migrations, build %d)", ErrSchemaBehind, want)
	}
	if err != nil {
		return fmt.Errorf("migrate: read schema version: %w", err)
	}
	if got < want {
		return fmt.Errorf("%w (database %d, build %d)", ErrSchemaBehind, got, want)
	}
	return nil
}
