// Package db opens the PostgreSQL pool (GORM over pgx) and provides the
// transaction helper every repository relies on (LLD 01 section 3).
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Options tunes the pool.
type Options struct {
	MaxOpenConns    int           // default 20
	MaxIdleConns    int           // default 5
	ConnMaxLifetime time.Duration // default 30 minutes
	ConnMaxIdleTime time.Duration // default 5 minutes
	ApplicationName string        // shown in pg_stat_activity
	TimeZone        string        // session time zone, default Asia/Jakarta (D-008)
}

func (o *Options) defaults() {
	if o.MaxOpenConns <= 0 {
		o.MaxOpenConns = 20
	}
	if o.MaxIdleConns <= 0 {
		o.MaxIdleConns = 5
	}
	if o.ConnMaxLifetime <= 0 {
		o.ConnMaxLifetime = 30 * time.Minute
	}
	if o.ConnMaxIdleTime <= 0 {
		o.ConnMaxIdleTime = 5 * time.Minute
	}
	if o.TimeZone == "" {
		o.TimeZone = "Asia/Jakarta"
	}
	if o.ApplicationName == "" {
		o.ApplicationName = "lobby-padel"
	}
}

// Store wraps the GORM pool. Repositories obtain their handle with Conn so a
// surrounding WithTx is honoured transparently.
type Store struct {
	gdb  *gorm.DB
	sqlD *sql.DB
}

// Open connects, applies pool limits and the session time zone, and pings.
// The URL is never included in returned errors (it may hold credentials).
func Open(ctx context.Context, url string, o Options) (*Store, error) {
	o.defaults()
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, errors.New("db: invalid database URL")
	}
	cfg.RuntimeParams["timezone"] = o.TimeZone
	cfg.RuntimeParams["application_name"] = o.ApplicationName

	sqlDB := stdlib.OpenDB(*cfg)
	sqlDB.SetMaxOpenConns(o.MaxOpenConns)
	sqlDB.SetMaxIdleConns(o.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(o.ConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(o.ConnMaxIdleTime)

	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
		// GORM's logger prints SQL with bound values; keep it silent. Query
		// observability comes from tracing and metrics instead.
		Logger:                 logger.Discard,
		SkipDefaultTransaction: true, // we manage transactions explicitly
		PrepareStmt:            false,
	})
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("db: open: %w", errors.New("could not initialise GORM"))
	}
	s := &Store{gdb: gdb, sqlD: sqlDB}
	if err := s.Ping(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return s, nil
}

// Ping checks connectivity (used by readiness).
func (s *Store) Ping(ctx context.Context) error {
	if err := s.sqlD.PingContext(ctx); err != nil {
		return errors.New("db: ping failed")
	}
	return nil
}

// Close releases the pool.
func (s *Store) Close() error { return s.sqlD.Close() }

// SQL returns the underlying pool for code that must not go through GORM,
// such as the schema version check. Repositories use Conn instead.
func (s *Store) SQL() *sql.DB { return s.sqlD }

// Stats exposes pool statistics for metrics.
func (s *Store) Stats() sql.DBStats { return s.sqlD.Stats() }

type txKey struct{}

// Conn returns the handle repositories must use: the transaction stored in ctx
// by WithTx when there is one, otherwise the pool, bound to ctx.
func (s *Store) Conn(ctx context.Context) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return s.gdb.WithContext(ctx)
}

// InTx reports whether ctx carries an open transaction.
func InTx(ctx context.Context) bool {
	_, ok := ctx.Value(txKey{}).(*gorm.DB)
	return ok
}

// WithTx runs fn in a READ COMMITTED transaction. It commits when fn returns
// nil and rolls back on an error or a panic (the panic is re-raised). A nested
// call joins the outer transaction: only the outermost call commits.
// Callers must not make network calls (Midtrans, SMTP, Redis) inside fn.
func (s *Store) WithTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if InTx(ctx) {
		return fn(ctx)
	}
	tx := s.gdb.WithContext(ctx).Begin(&sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if tx.Error != nil {
		return fmt.Errorf("db: begin: %w", tx.Error)
	}
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback().Error
			panic(r)
		}
	}()
	if err := fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		if rbErr := tx.Rollback().Error; rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			return errors.Join(err, fmt.Errorf("db: rollback: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return fmt.Errorf("db: commit: %w", err)
	}
	return nil
}
