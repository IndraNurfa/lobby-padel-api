// Package testdb gives integration tests a fresh, migrated PostgreSQL
// database per test. It needs TEST_DATABASE_URL to point at a throwaway
// server with a superuser (the CI service container, or the local container
// described in the README); without it tests are skipped.
//
// It creates the three cluster roles (lobby_migrate, lobby_app,
// lobby_readonly) if they are missing and one database per call. It refuses
// to run against a non-local host unless TEST_DATABASE_ALLOW_REMOTE=1, so a
// real server is never touched by accident.
package testdb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/IndraNurfa/lobby-padel-api/db/migrations"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/migrate"
)

const rolePassword = "test-only-password" //nolint:gosec // throwaway test server

// DB is one fresh database and a connection URL per role.
type DB struct {
	Name        string
	AdminURL    string // superuser, connected to this database
	MigrateURL  string // lobby_migrate
	AppURL      string // lobby_app
	ReadonlyURL string // lobby_readonly
}

// Open returns a fresh database. When migrate is true the schema is applied
// as lobby_migrate. The database is dropped when the test ends.
func Open(t *testing.T, applyMigrations bool) *DB {
	t.Helper()
	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal("TEST_DATABASE_URL is not a valid URL")
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		if os.Getenv("TEST_DATABASE_ALLOW_REMOTE") != "1" {
			t.Fatalf("refusing to run integration tests against host %q (set TEST_DATABASE_ALLOW_REMOTE=1 to allow)", u.Hostname())
		}
	}

	ctx := context.Background()
	rootDB := connect(t, admin)
	defer func() { _ = rootDB.Close() }()
	ensureRoles(t, ctx, rootDB)

	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "lp_test_" + hex.EncodeToString(b[:])
	mustExec(t, ctx, rootDB, "CREATE DATABASE "+name+" OWNER lobby_migrate")
	t.Cleanup(func() {
		c := connect(t, admin)
		defer func() { _ = c.Close() }()
		_, _ = c.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})

	d := &DB{
		Name:        name,
		AdminURL:    withUser(u, name, "", ""),
		MigrateURL:  withUser(u, name, "lobby_migrate", rolePassword),
		AppURL:      withUser(u, name, "lobby_app", rolePassword),
		ReadonlyURL: withUser(u, name, "lobby_readonly", rolePassword),
	}
	if applyMigrations {
		m := d.Connect(t, d.MigrateURL)
		if _, err := migrate.Up(ctx, m, migrations.FS); err != nil {
			t.Fatalf("apply migrations: %v", err)
		}
	}
	return d
}

// Connect opens a pool for one of the URLs and closes it when the test ends.
func (d *DB) Connect(t *testing.T, connURL string) *sql.DB {
	t.Helper()
	db := connect(t, connURL)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func connect(t *testing.T, connURL string) *sql.DB {
	t.Helper()
	cfg, err := pgx.ParseConfig(connURL)
	if err != nil {
		t.Fatal("invalid database URL")
	}
	cfg.RuntimeParams["timezone"] = "Asia/Jakarta"
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(4)
	db.SetConnMaxLifetime(time.Minute)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		t.Fatalf("cannot connect to the test database: %v", sanitize(err, connURL))
	}
	return db
}

func sanitize(err error, secret string) string {
	return strings.ReplaceAll(err.Error(), secret, "[url]")
}

func withUser(u *url.URL, dbName, user, pass string) string {
	c := *u
	c.Path = "/" + dbName
	if user != "" {
		c.User = url.UserPassword(user, pass)
	}
	return c.String()
}

func ensureRoles(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	// Serialise parallel packages creating the same cluster-wide roles. The
	// lock is per connection, so this pool must only ever use one.
	db.SetMaxOpenConns(1)
	mustExec(t, ctx, db, "SELECT pg_advisory_lock(727001)")
	defer func() { _, _ = db.Exec("SELECT pg_advisory_unlock(727001)") }()
	for _, r := range []string{"lobby_migrate", "lobby_app", "lobby_readonly"} {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pg_roles WHERE rolname = $1", r).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			mustExec(t, ctx, db, fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s'", r, rolePassword))
		}
	}
}

func mustExec(t *testing.T, ctx context.Context, db *sql.DB, q string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, q); err != nil {
		t.Fatalf("%s: %v", strings.SplitN(q, " ", 3)[0], err)
	}
}
