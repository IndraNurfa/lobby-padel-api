package migrate_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/IndraNurfa/lobby-padel-api/db/migrations"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/migrate"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

var wantTables = []string{
	"venues", "venue_hours", "court_types", "courts", "court_blocks",
	"users", "sessions", "refresh_tokens",
	"bookings", "court_claims", "booking_history",
	"payments", "payment_history", "payment_events", "refunds", "ledger_entries",
	"email_deliveries", "outbox_events", "idempotency_keys",
	"audit_log", "system_events", "goose_db_version",
}

func exists(t *testing.T, db *sql.DB, q string, args ...any) bool {
	t.Helper()
	var ok bool
	if err := db.QueryRow("SELECT EXISTS ("+q+")", args...).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestApplyFromEmptyToLatest(t *testing.T) {
	d := testdb.Open(t, false)
	db := d.Connect(t, d.MigrateURL)
	ctx := context.Background()

	n, err := migrate.Up(ctx, db, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := migrate.Latest(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if latest != 10 || n != 10 {
		t.Fatalf("applied %d, latest %d; want 10 and 10", n, latest)
	}
	if v, _ := migrate.Version(ctx, db, migrations.FS); v != latest {
		t.Fatalf("version %d, want %d", v, latest)
	}
	// A second run is a no-op.
	if n, err := migrate.Up(ctx, db, migrations.FS); err != nil || n != 0 {
		t.Fatalf("second up: n=%d err=%v", n, err)
	}

	for _, tbl := range wantTables {
		if !exists(t, db, "SELECT 1 FROM pg_tables WHERE schemaname='public' AND tablename=$1", tbl) {
			t.Errorf("table %s missing", tbl)
		}
	}
	for _, v := range []string{"v_booking_facts", "v_revenue_daily"} {
		if !exists(t, db, "SELECT 1 FROM pg_views WHERE schemaname='public' AND viewname=$1", v) {
			t.Errorf("view %s missing", v)
		}
	}
	for _, e := range []string{"btree_gist", "citext", "pgcrypto"} {
		if !exists(t, db, "SELECT 1 FROM pg_extension WHERE extname=$1", e) {
			t.Errorf("extension %s missing", e)
		}
	}
	if !exists(t, db, "SELECT 1 FROM pg_constraint WHERE conname='court_claims_no_overlap' AND contype='x'") {
		t.Error("exclusion constraint court_claims_no_overlap missing")
	}
	// Every table is owned by the migrate role, never by the app role.
	var notOwned int
	if err := db.QueryRow(`SELECT count(*) FROM pg_tables WHERE schemaname='public' AND tableowner <> 'lobby_migrate'`).Scan(&notOwned); err != nil || notOwned != 0 {
		t.Errorf("tables not owned by lobby_migrate: %d (%v)", notOwned, err)
	}
}

// The role guard in 0001 must stop a migration when the operator forgot to
// create a role. Roles are cluster-wide and tests run in parallel, so the role
// is renamed inside a transaction that is always rolled back: no other session
// ever sees the rename.
func TestRoleGuardRefusesMissingRole(t *testing.T) {
	d := testdb.Open(t, false)
	admin := d.Connect(t, d.AdminURL)

	src, err := fs.ReadFile(migrations.FS, "0001_extensions_and_roles.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(src), "-- +goose StatementBegin")
	guard, _, ok2 := strings.Cut(rest, "-- +goose StatementEnd")
	if !ok || !ok2 || !strings.Contains(guard, "RAISE EXCEPTION") {
		t.Fatal("role guard block not found in 0001")
	}

	ctx := context.Background()
	run := func(rename bool) error {
		tx, err := admin.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if rename {
			if _, err := tx.ExecContext(ctx, "ALTER ROLE lobby_readonly RENAME TO lobby_readonly_off"); err != nil {
				t.Fatal(err)
			}
		}
		_, err = tx.ExecContext(ctx, guard)
		return err
	}
	if err := run(false); err != nil {
		t.Fatalf("guard must pass when both roles exist: %v", err)
	}
	err = run(true)
	if err == nil || !strings.Contains(err.Error(), "lobby_readonly does not exist") {
		t.Fatalf("guard must name the missing role, got: %v", err)
	}
}

func TestDownThenUpAgain(t *testing.T) {
	d := testdb.Open(t, true)
	db := d.Connect(t, d.MigrateURL)
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := p.DownTo(ctx, 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	if exists(t, db, "SELECT 1 FROM pg_tables WHERE schemaname='public' AND tablename='bookings'") {
		t.Fatal("bookings still exists after down to 0")
	}
	if _, err := migrate.Up(ctx, db, migrations.FS); err != nil {
		t.Fatalf("up after down: %v", err)
	}
}

func TestCheckVersion(t *testing.T) {
	ctx := context.Background()

	t.Run("never migrated", func(t *testing.T) {
		d := testdb.Open(t, false)
		app := d.Connect(t, d.AppURL)
		if err := migrate.CheckVersion(ctx, app, migrations.FS); !errors.Is(err, migrate.ErrSchemaBehind) {
			t.Fatalf("err = %v, want ErrSchemaBehind", err)
		}
	})
	t.Run("behind", func(t *testing.T) {
		d := testdb.Open(t, true)
		mig := d.Connect(t, d.MigrateURL)
		if _, err := mig.Exec("DELETE FROM goose_db_version WHERE version_id = 10"); err != nil {
			t.Fatal(err)
		}
		app := d.Connect(t, d.AppURL)
		if err := migrate.CheckVersion(ctx, app, migrations.FS); !errors.Is(err, migrate.ErrSchemaBehind) {
			t.Fatalf("err = %v, want ErrSchemaBehind", err)
		}
	})
	t.Run("current, read as the app role", func(t *testing.T) {
		d := testdb.Open(t, true)
		app := d.Connect(t, d.AppURL)
		if err := migrate.CheckVersion(ctx, app, migrations.FS); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("ahead is accepted", func(t *testing.T) {
		d := testdb.Open(t, true)
		mig := d.Connect(t, d.MigrateURL)
		if _, err := mig.Exec("INSERT INTO goose_db_version (version_id, is_applied) VALUES (11, true)"); err != nil {
			t.Fatal(err)
		}
		app := d.Connect(t, d.AppURL)
		if err := migrate.CheckVersion(ctx, app, migrations.FS); err != nil {
			t.Fatalf("ahead must be accepted (rolling deploys): %v", err)
		}
	})
}
