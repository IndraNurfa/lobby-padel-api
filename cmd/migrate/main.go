// Command migrate is the migrate role: the only process that runs DDL
// (ADR 0009). Run it once before deploying a new version; never from
// application pods.
//
//	migrate up        apply all pending migrations (default)
//	migrate version   print the current and the latest known version
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/IndraNurfa/lobby-padel-api/db/migrations"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/migrate"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	cmd := "up"
	if len(args) > 0 {
		cmd = args[0]
	}
	if cmd != "up" && cmd != "version" {
		return fmt.Errorf("unknown command %q (want up or version)", cmd)
	}
	cfg, err := config.Load(config.RoleMigrate, getenv)
	if err != nil {
		return err
	}
	// The URL may hold credentials: errors below never include it.
	connCfg, err := pgx.ParseConfig(cfg.MigrateDatabaseURL.Reveal())
	if err != nil {
		return errors.New("invalid MIGRATE_DATABASE_URL")
	}
	db := stdlib.OpenDB(*connCfg)
	defer func() { _ = db.Close() }()
	if err := ping(ctx, db); err != nil {
		return err
	}

	latest, err := migrate.Latest(migrations.FS)
	if err != nil {
		return err
	}
	if cmd == "up" {
		n, err := migrate.Up(ctx, db, migrations.FS)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "applied %d migration(s)\n", n); err != nil {
			return err
		}
	}
	cur, err := migrate.Version(ctx, db, migrations.FS)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "schema version %d (latest known %d)\n", cur, latest)
	return err
}

func ping(ctx context.Context, db *sql.DB) error {
	if err := db.PingContext(ctx); err != nil {
		return errors.New("cannot connect to the database with MIGRATE_DATABASE_URL")
	}
	return nil
}
