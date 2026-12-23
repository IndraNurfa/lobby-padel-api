package migrate_test

// Schema tests: they prove the database itself enforces the rules the
// application relies on (LLD 02), independent of any Go code.

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

const (
	codeExclusion   = "23P01"
	codeCheck       = "23514"
	codeUnique      = "23505"
	codeForeignKey  = "23503"
	codePrivilege   = "42501"
	codeRestrict    = "23001" // raised by the append-only trigger
	codeNotNull     = "23502"
	codeInvalidText = "22P02"
)

var jakarta = time.FixedZone("WIB", 7*3600)

func at(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, jakarta) }

func id() uuid.UUID { return uuid.Must(uuid.NewV7()) }

// pgCode returns the SQLSTATE of err, or "" when it is not a PostgreSQL error.
func pgCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func wantCode(t *testing.T, err error, code, what string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: succeeded, want SQLSTATE %s", what, code)
		return
	}
	if got := pgCode(err); got != code {
		t.Errorf("%s: SQLSTATE %q (%v), want %s", what, got, err, code)
	}
}

func mustOK(t *testing.T, err error, what string) {
	t.Helper()
	if err != nil {
		t.Errorf("%s: %v", what, err)
	}
}

// fixture holds ids of one venue with two courts, an admin and a player.
type fixture struct {
	venue, courtType, court1, court2, admin, player uuid.UUID
}

// newFixture inserts through the superuser connection, which bypasses grants.
func newFixture(t *testing.T, admin *sql.DB) fixture {
	t.Helper()
	f := fixture{id(), id(), id(), id(), id(), id()}
	steps := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO venues (id, name) VALUES ($1, 'Test Venue')`, []any{f.venue}},
		{`INSERT INTO court_types (id, venue_id, name, hourly_price) VALUES ($1, $2, 'Outdoor', 250000)`, []any{f.courtType, f.venue}},
		{`INSERT INTO courts (id, venue_id, court_type_id, name) VALUES ($1, $2, $3, 'Court 1')`, []any{f.court1, f.venue, f.courtType}},
		{`INSERT INTO courts (id, venue_id, court_type_id, name) VALUES ($1, $2, $3, 'Court 2')`, []any{f.court2, f.venue, f.courtType}},
		{`INSERT INTO users (id, venue_id, email, full_name, password_hash, role, status)
		  VALUES ($1, $2, 'admin@example.test', 'Admin', 'x', 'ADMIN', 'ACTIVE')`, []any{f.admin, f.venue}},
		{`INSERT INTO users (id, email, full_name, password_hash, role, status)
		  VALUES ($1, 'player@example.test', 'Player', 'x', 'PLAYER', 'ACTIVE')`, []any{f.player}},
	}
	for _, s := range steps {
		if _, err := admin.Exec(s.q, s.args...); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}
	return f
}

// booking inserts an ONLINE CONFIRMED booking and returns its id.
func (f fixture) booking(db *sql.DB, court uuid.UUID, start time.Time, hours int) (uuid.UUID, error) {
	b := id()
	_, err := db.Exec(`
		INSERT INTO bookings (id, venue_id, court_id, user_id, kind, status, starts_at, ends_at, hours,
		                      hourly_price_snapshot, total_amount, created_by, confirmed_at)
		VALUES ($1,$2,$3,$4,'ONLINE','CONFIRMED',$5,$6,$7,250000,$8,$4,now())`,
		b, f.venue, court, f.player, start, start.Add(time.Duration(hours)*time.Hour), hours, 250000*hours)
	return b, err
}

func (f fixture) claim(db *sql.DB, court, booking uuid.UUID, start, end time.Time) error {
	_, err := db.Exec(`
		INSERT INTO court_claims (id, venue_id, court_id, kind, booking_id, during)
		VALUES ($1,$2,$3,'BOOKING',$4, tstzrange($5,$6,'[)'))`,
		id(), f.venue, court, booking, start, end)
	return err
}

func (f fixture) block(db *sql.DB, court uuid.UUID, start, end time.Time) error {
	blk := id()
	if _, err := db.Exec(`INSERT INTO court_blocks (id, venue_id, court_id, starts_at, ends_at, reason, created_by)
		VALUES ($1,$2,$3,$4,$5,'maintenance',$6)`, blk, f.venue, court, start, end, f.admin); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO court_claims (id, venue_id, court_id, kind, block_id, during)
		VALUES ($1,$2,$3,'BLOCK',$4, tstzrange($5,$6,'[)'))`, id(), f.venue, court, blk, start, end)
	return err
}

// book creates a booking row and its claim in one go, as the application does.
func (f fixture) book(db *sql.DB, court uuid.UUID, start time.Time, hours int) error {
	b, err := f.booking(db, court, start, hours)
	if err != nil {
		return err
	}
	return f.claim(db, court, b, start, start.Add(time.Duration(hours)*time.Hour))
}

func TestExclusionConstraintPreventsDoubleBooking(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)

	mustOK(t, f.book(admin, f.court1, at(21, 10), 2), "first booking 10-12")

	wantCode(t, f.book(admin, f.court1, at(21, 10), 2), codeExclusion, "identical range")
	wantCode(t, f.book(admin, f.court1, at(21, 11), 2), codeExclusion, "partial overlap 11-13")
	wantCode(t, f.book(admin, f.court1, at(21, 9), 2), codeExclusion, "partial overlap 9-11")
	wantCode(t, f.book(admin, f.court1, at(21, 8), 3), codeExclusion, "enclosing 8-11 overlaps 10-11")
	wantCode(t, f.block(admin, f.court1, at(21, 11), at(21, 14)), codeExclusion, "block over booking")

	mustOK(t, f.book(admin, f.court1, at(21, 12), 1), "adjacent after (12-13) is allowed")
	mustOK(t, f.book(admin, f.court1, at(21, 9), 1), "adjacent before (9-10) is allowed")
	mustOK(t, f.book(admin, f.court2, at(21, 10), 2), "same time on another court is allowed")

	mustOK(t, f.block(admin, f.court1, at(21, 14), at(21, 16)), "block 14-16")
	wantCode(t, f.book(admin, f.court1, at(21, 15), 1), codeExclusion, "booking over block")
	mustOK(t, f.book(admin, f.court1, at(21, 16), 1), "booking right after block")
}

func TestReleasingAClaimFreesTheSlot(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)

	b, err := f.booking(admin, f.court1, at(22, 10), 1)
	mustOK(t, err, "booking")
	mustOK(t, f.claim(admin, f.court1, b, at(22, 10), at(22, 11)), "claim")
	wantCode(t, f.book(admin, f.court1, at(22, 10), 1), codeExclusion, "taken")
	_, err = admin.Exec(`DELETE FROM court_claims WHERE booking_id = $1`, b)
	mustOK(t, err, "release")
	mustOK(t, f.book(admin, f.court1, at(22, 10), 1), "slot is free again")
}

func TestClaimShapeChecks(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)
	b, err := f.booking(admin, f.court1, at(23, 10), 1)
	mustOK(t, err, "booking")

	ins := func(rng string) error {
		_, err := admin.Exec(`INSERT INTO court_claims (id, venue_id, court_id, kind, booking_id, during)
			VALUES ($1,$2,$3,'BOOKING',$4,`+rng+`)`, id(), f.venue, f.court1, b)
		return err
	}
	wantCode(t, ins(`tstzrange('2026-12-23 10:00+07','2026-12-23 11:00+07','[]')`), codeCheck, "upper bound inclusive")
	wantCode(t, ins(`tstzrange('2026-12-23 10:00+07','2026-12-23 11:00+07','(]')`), codeCheck, "lower bound exclusive")
	wantCode(t, ins(`tstzrange('2026-12-23 10:30+07','2026-12-23 11:30+07','[)')`), codeCheck, "half-hour bounds")

	wantCode(t, ins(`tstzrange('2026-12-23 10:00:30+07','2026-12-23 11:00+07','[)')`), codeCheck, "seconds in lower bound")
	wantCode(t, ins(`tstzrange('2026-12-23 10:00+07','2026-12-23 11:00:00.5+07','[)')`), codeCheck, "fraction in upper bound")
	wantCode(t, ins(`tstzrange('2026-12-23 10:00+07',NULL,'[)')`), codeCheck, "no upper bound")
	wantCode(t, ins(`tstzrange('2026-12-23 10:00+07','infinity','[)')`), codeCheck, "infinite upper bound")

	// kind and reference must agree.
	_, err = admin.Exec(`INSERT INTO court_claims (id, venue_id, court_id, kind, block_id, during)
		VALUES ($1,$2,$3,'BOOKING',$4,tstzrange($5,$6,'[)'))`, id(), f.venue, f.court1, id(), at(23, 10), at(23, 11))
	wantCode(t, err, codeCheck, "BOOKING claim carrying a block id")
}

// Many concurrent requests for the same slot: exactly one wins (PRD double
// booking rule, assessment finding C1).
func TestConcurrentClaimsExactlyOneWins(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)
	app := d.Connect(t, d.AppURL)
	app.SetMaxOpenConns(16)

	const n = 16
	// Pre-create the booking rows so only the claim races.
	ids := make([]uuid.UUID, n)
	for i := range ids {
		b, err := f.booking(admin, f.court1, at(24, 18), 1)
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = b
	}
	var ok, conflicts, other atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(b uuid.UUID) {
			defer wg.Done()
			<-start
			switch err := f.claim(app, f.court1, b, at(24, 18), at(24, 19)); {
			case err == nil:
				ok.Add(1)
			case pgCode(err) == codeExclusion:
				conflicts.Add(1)
			default:
				other.Add(1)
				t.Error(err)
			}
		}(ids[i])
	}
	close(start)
	wg.Wait()
	if ok.Load() != 1 || conflicts.Load() != n-1 || other.Load() != 0 {
		t.Fatalf("winners=%d conflicts=%d other=%d, want 1, %d, 0", ok.Load(), conflicts.Load(), other.Load(), n-1)
	}
}

func TestBookingChecks(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)

	exec := func(kind, status string, user any, name any, start, end time.Time, hours int, price, total int64, hold any) error {
		_, err := admin.Exec(`
			INSERT INTO bookings (id, venue_id, court_id, user_id, kind, status, starts_at, ends_at, hours,
			                      hourly_price_snapshot, total_amount, customer_name, hold_expires_at, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			id(), f.venue, f.court1, user, kind, status, start, end, hours, price, total, name, hold, f.admin)
		return err
	}
	s, e := at(25, 10), at(25, 12)
	hold := time.Now().Add(time.Hour)

	mustOK(t, exec("ONLINE", "CONFIRMED", f.player, nil, s, e, 2, 250000, 500000, nil), "valid online booking")
	mustOK(t, exec("ONLINE", "PENDING_PAYMENT", f.player, nil, s, e, 2, 250000, 500000, hold), "valid pending booking with hold")
	mustOK(t, exec("WALK_IN", "CONFIRMED", nil, "Walk In", s, e, 2, 250000, 500000, nil), "valid walk-in")

	wantCode(t, exec("ONLINE", "CONFIRMED", f.player, nil, s, e, 2, 250000, 499999, nil), codeCheck, "total_amount differs from price x hours")
	wantCode(t, exec("ONLINE", "CONFIRMED", f.player, nil, s, e, 2, 250000, 250000, nil), codeCheck, "total uses one hour but two booked")
	wantCode(t, exec("ONLINE", "CONFIRMED", f.player, nil, s, at(25, 13), 2, 250000, 500000, nil), codeCheck, "ends_at disagrees with hours")
	wantCode(t, exec("ONLINE", "CONFIRMED", f.player, nil, s, s, 1, 250000, 250000, nil), codeCheck, "ends_at equals starts_at")
	wantCode(t, exec("ONLINE", "CONFIRMED", f.player, nil, s.Add(30*time.Minute), e.Add(30*time.Minute), 2, 250000, 500000, nil), codeCheck, "start not on the hour")
	wantCode(t, exec("ONLINE", "CONFIRMED", f.player, nil, s, at(25, 14), 4, 250000, 1000000, nil), codeCheck, "four hours exceed the limit of three")
	wantCode(t, exec("ONLINE", "CONFIRMED", f.player, nil, s, s, 0, 250000, 0, nil), codeCheck, "zero hours")
	wantCode(t, exec("ONLINE", "CONFIRMED", f.player, nil, s, e, 2, -1, -2, nil), codeCheck, "negative price")
	wantCode(t, exec("ONLINE", "BOGUS", f.player, nil, s, e, 2, 250000, 500000, nil), codeCheck, "unknown status")
	wantCode(t, exec("ONLINE", "CONFIRMED", nil, nil, s, e, 2, 250000, 500000, nil), codeCheck, "online booking without a user")
	wantCode(t, exec("WALK_IN", "CONFIRMED", f.player, "X", s, e, 2, 250000, 500000, nil), codeCheck, "walk-in with a user")
	wantCode(t, exec("WALK_IN", "CONFIRMED", nil, nil, s, e, 2, 250000, 500000, nil), codeCheck, "walk-in without a customer name")
	wantCode(t, exec("WALK_IN", "CANCELLED", nil, "X", s, e, 2, 250000, 500000, nil), codeCheck, "walk-in cannot be cancelled (D-032)")
	wantCode(t, exec("ONLINE", "PENDING_PAYMENT", f.player, nil, s, e, 2, 250000, 500000, nil), codeCheck, "pending booking without hold expiry")
	wantCode(t, exec("ONLINE", "CONFIRMED", f.player, nil, s, e, 2, 250000, 500000, hold), codeCheck, "confirmed booking still has a hold expiry")
	wantCode(t, exec("ONLINE", "CANCELLED", f.player, nil, s, e, 2, 250000, 500000, hold), codeCheck, "cancelled booking still has a hold expiry")
}

func TestOtherCheckConstraints(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)

	run := func(q string, args ...any) error { _, err := admin.Exec(q, args...); return err }

	// venues
	wantCode(t, run(`INSERT INTO venues (id,name,hold_window_minutes) VALUES ($1,'v',5)`, id()), codeCheck, "hold window below 15 minutes")
	wantCode(t, run(`INSERT INTO venues (id,name,hold_window_minutes) VALUES ($1,'v',5000)`, id()), codeCheck, "hold window above 72 hours")
	wantCode(t, run(`INSERT INTO venues (id,name,max_booking_hours) VALUES ($1,'v',4)`, id()), codeCheck, "max booking hours above 3")
	// venue_hours
	wantCode(t, run(`INSERT INTO venue_hours VALUES ($1,'WEEKDAY','22:00','07:00')`, f.venue), codeCheck, "closing before opening")
	wantCode(t, run(`INSERT INTO venue_hours VALUES ($1,'WEEKDAY','07:30','22:00')`, f.venue), codeCheck, "opening on the half hour")
	wantCode(t, run(`INSERT INTO venue_hours VALUES ($1,'HOLIDAY','07:00','22:00')`, f.venue), codeCheck, "unknown day type")
	mustOK(t, run(`INSERT INTO venue_hours VALUES ($1,'WEEKDAY','07:00','22:00')`, f.venue), "valid hours")
	wantCode(t, run(`INSERT INTO venue_hours VALUES ($1,'WEEKDAY','08:00','21:00')`, f.venue), codeUnique, "duplicate day type")
	// court types and courts
	wantCode(t, run(`INSERT INTO court_types (id,venue_id,name,hourly_price) VALUES ($1,$2,'Neg',-1)`, id(), f.venue), codeCheck, "negative hourly price")
	wantCode(t, run(`INSERT INTO court_types (id,venue_id,name,hourly_price) VALUES ($1,$2,'Outdoor',1)`, id(), f.venue), codeUnique, "duplicate court type name")
	wantCode(t, run(`INSERT INTO courts (id,venue_id,court_type_id,name) VALUES ($1,$2,$3,'Court 1')`, id(), f.venue, f.courtType), codeUnique, "duplicate court name")
	// court blocks
	wantCode(t, run(`INSERT INTO court_blocks (id,venue_id,court_id,starts_at,ends_at,reason,created_by) VALUES ($1,$2,$3,$4,$4,'r',$5)`,
		id(), f.venue, f.court1, at(26, 10), f.admin), codeCheck, "empty block")
	// users
	wantCode(t, run(`INSERT INTO users (id,email,full_name,password_hash,role,status) VALUES ($1,'a@example.test','A','x','ADMIN','ACTIVE')`, id()), codeCheck, "admin without a venue")
	wantCode(t, run(`INSERT INTO users (id,venue_id,email,full_name,password_hash,role,status) VALUES ($1,$2,'b@example.test','B','x','PLAYER','ACTIVE')`, id(), f.venue), codeCheck, "player with a venue")
	wantCode(t, run(`INSERT INTO users (id,email,full_name,password_hash,role,status) VALUES ($1,'c@example.test','C','x','PLAYER','SUSPENDED')`, id()), codeCheck, "suspended without a reason")
	wantCode(t, run(`INSERT INTO users (id,email,full_name,password_hash,role,status) VALUES ($1,'PLAYER@EXAMPLE.TEST','Dup','x','PLAYER','ACTIVE')`, id()), codeUnique, "email is unique ignoring case (citext)")
	wantCode(t, run(`INSERT INTO users (id,email,full_name,password_hash,role,status) VALUES ($1,'d@example.test','D','x','OWNER','ACTIVE')`, id()), codeCheck, "unknown role")
	// sessions
	wantCode(t, run(`INSERT INTO sessions (id,user_id,access_token_hmac,access_expires_at,absolute_expires_at,revoked_reason)
		VALUES ($1,$2,'\x00',now(),now(),'BORED')`, id(), f.player), codeCheck, "unknown revoke reason")
}

func TestPaymentAndRefundConstraints(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)
	b, err := f.booking(admin, f.court1, at(27, 10), 1)
	mustOK(t, err, "booking")

	pay := func(provider string, order any, status string) (uuid.UUID, error) {
		p := id()
		_, err := admin.Exec(`INSERT INTO payments (id,venue_id,booking_id,provider,order_id,status,amount)
			VALUES ($1,$2,$3,$4,$5,$6,250000)`, p, f.venue, b, provider, order, status)
		return p, err
	}
	wantCode(t, func() error { _, e := pay("MIDTRANS", nil, "PENDING"); return e }(), codeCheck, "Midtrans payment needs an order id")
	wantCode(t, func() error { _, e := pay("OFFLINE", "ORD-X", "PAID"); return e }(), codeCheck, "offline payment has no order id")
	wantCode(t, func() error { _, e := pay("MIDTRANS", "ORD-1", "WEIRD"); return e }(), codeCheck, "unknown payment status")
	p1, err := pay("MIDTRANS", "ORD-1", "PENDING")
	mustOK(t, err, "first pending payment")
	wantCode(t, func() error { _, e := pay("MIDTRANS", "ORD-2", "PENDING"); return e }(), codeUnique, "second pending Midtrans payment for the booking")
	wantCode(t, func() error { _, e := pay("MIDTRANS", "ORD-1", "FAILED"); return e }(), codeUnique, "duplicate order id")
	_, err = pay("MIDTRANS", "ORD-3", "FAILED")
	mustOK(t, err, "a failed payment next to a pending one is fine")

	// Webhook de-duplication.
	ev := func(key string) error {
		_, err := admin.Exec(`INSERT INTO payment_events (id,order_id,event_key,signature_valid,payload) VALUES ($1,'ORD-1',$2,true,'{}')`, id(), key)
		return err
	}
	mustOK(t, ev("ORD-1|settlement|200|t"), "first webhook")
	wantCode(t, ev("ORD-1|settlement|200|t"), codeUnique, "duplicate webhook event key")

	// Refunds.
	ref := func(status string, reference any, by any, at any) error {
		_, err := admin.Exec(`INSERT INTO refunds (id,venue_id,booking_id,payment_id,amount,status,reason,reference,resolved_by,resolved_at)
			VALUES ($1,$2,$3,$4,250000,$5,'PLAYER_CANCEL',$6,$7,$8)`, id(), f.venue, b, p1, status, reference, by, at)
		return err
	}
	wantCode(t, ref("REFUNDED", nil, nil, nil), codeCheck, "refunded without reference, actor and time")
	wantCode(t, ref("REFUNDED", "REF-1", nil, nil), codeCheck, "refunded without actor")
	mustOK(t, ref("REFUND_PENDING", nil, nil, nil), "pending refund")
	wantCode(t, ref("REFUND_PENDING", nil, nil, nil), codeUnique, "one refund per payment")
}

func TestAppendOnlyTables(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)
	app := d.Connect(t, d.AppURL)
	mig := d.Connect(t, d.MigrateURL)

	b, err := f.booking(admin, f.court1, at(28, 10), 1)
	mustOK(t, err, "booking")
	p := id()
	_, err = admin.Exec(`INSERT INTO payments (id,venue_id,booking_id,provider,status,amount) VALUES ($1,$2,$3,'OFFLINE','PAID',250000)`, p, f.venue, b)
	mustOK(t, err, "payment")

	tables := []struct {
		name, insert, update string
		args                 []any
	}{
		{"audit_log", `INSERT INTO audit_log (id,venue_id,actor_label,action,target_type) VALUES ($1,$2,'ADMIN','X','venue')`,
			`UPDATE audit_log SET action='Y'`, []any{id(), f.venue}},
		{"ledger_entries", `INSERT INTO ledger_entries (id,venue_id,entry_type,cash_delta,occurred_at) VALUES ($1,$2,'PAYMENT_RECEIVED',1,now())`,
			`UPDATE ledger_entries SET cash_delta=2`, []any{id(), f.venue}},
		{"payment_history", `INSERT INTO payment_history (id,payment_id,to_status,source) VALUES ($1,$2,'PAID','SYSTEM')`,
			`UPDATE payment_history SET note='x'`, []any{id(), p}},
		{"booking_history", `INSERT INTO booking_history (id,booking_id,to_status,actor_type) VALUES ($1,$2,'CONFIRMED','SYSTEM')`,
			`UPDATE booking_history SET reason='x'`, []any{id(), b}},
	}
	for _, tb := range tables {
		t.Run(tb.name, func(t *testing.T) {
			_, err := app.Exec(tb.insert, tb.args...)
			mustOK(t, err, "app role may INSERT")
			var n int
			mustOK(t, app.QueryRow(`SELECT count(*) FROM `+tb.name).Scan(&n), "app role may SELECT")
			if n != 1 {
				t.Fatalf("rows = %d, want 1", n)
			}
			// First layer: grants.
			_, err = app.Exec(tb.update)
			wantCode(t, err, codePrivilege, "app UPDATE")
			_, err = app.Exec(`DELETE FROM ` + tb.name)
			wantCode(t, err, codePrivilege, "app DELETE")
			_, err = app.Exec(`TRUNCATE ` + tb.name)
			wantCode(t, err, codePrivilege, "app TRUNCATE")
			// Second layer: the trigger stops even the table owner and a superuser.
			for who, db := range map[string]*sql.DB{"owner": mig, "superuser": admin} {
				_, err = db.Exec(tb.update)
				wantCode(t, err, codeRestrict, who+" UPDATE")
				_, err = db.Exec(`DELETE FROM ` + tb.name)
				wantCode(t, err, codeRestrict, who+" DELETE")
				_, err = db.Exec(`TRUNCATE ` + tb.name)
				wantCode(t, err, codeRestrict, who+" TRUNCATE")
			}
			mustOK(t, app.QueryRow(`SELECT count(*) FROM `+tb.name).Scan(&n), "recount")
			if n != 1 {
				t.Fatalf("row changed: rows = %d, want 1", n)
			}
		})
	}
}

func TestAppRoleCannotRunDDL(t *testing.T) {
	d := testdb.Open(t, true)
	app := d.Connect(t, d.AppURL)
	for _, q := range []string{
		`CREATE TABLE evil (id int)`,
		`DROP TABLE bookings`,
		`ALTER TABLE bookings ADD COLUMN x int`,
		`DROP TRIGGER ledger_entries_append_only ON ledger_entries`,
		`DROP FUNCTION forbid_modification() CASCADE`,
		`CREATE EXTENSION IF NOT EXISTS pg_trgm`,
		`TRUNCATE bookings CASCADE`,
		`DELETE FROM bookings`,
		`DELETE FROM users`,
		`DELETE FROM payments`,
	} {
		_, err := app.Exec(q)
		if err == nil {
			t.Errorf("app role must not run: %s", q)
		} else if c := pgCode(err); c != codePrivilege {
			t.Errorf("%s: SQLSTATE %s (%v), want 42501", q, c, err)
		}
	}
}

func TestReadonlyRoleCannotWrite(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)
	ro := d.Connect(t, d.ReadonlyURL)

	var n int
	mustOK(t, ro.QueryRow(`SELECT count(*) FROM venues`).Scan(&n), "readonly SELECT")
	mustOK(t, ro.QueryRow(`SELECT count(*) FROM v_booking_facts`).Scan(&n), "readonly SELECT on a view")
	_, err := ro.Exec(`UPDATE venues SET name='x'`)
	wantCode(t, err, codePrivilege, "readonly UPDATE")
	_, err = ro.Exec(`INSERT INTO venues (id,name) VALUES ($1,'x')`, id())
	wantCode(t, err, codePrivilege, "readonly INSERT")
	_, err = ro.Exec(`DELETE FROM venues WHERE id=$1`, f.venue)
	wantCode(t, err, codePrivilege, "readonly DELETE")
}

// LLD 02 section 3: the app may mark a webhook as processed, never rewrite it.
func TestPaymentEventsOnlyProcessedMarkerIsWritable(t *testing.T) {
	d := testdb.Open(t, true)
	app := d.Connect(t, d.AppURL)

	_, err := app.Exec(`INSERT INTO payment_events (id,order_id,event_key,signature_valid,payload) VALUES ($1,'ORD-1','k',true,'{}')`, id())
	mustOK(t, err, "insert event")
	_, err = app.Exec(`UPDATE payment_events SET processed_at = now(), outcome = 'APPLIED'`)
	mustOK(t, err, "mark processed")
	for _, set := range []string{`payload = '{"a":1}'`, `signature_valid = false`, `event_key = 'other'`, `order_id = 'ORD-2'`, `received_at = now()`} {
		_, err = app.Exec(`UPDATE payment_events SET ` + set)
		wantCode(t, err, codePrivilege, "app rewrites "+set)
	}
}

// The exact privilege matrix of LLD 02 section 3 and 4, read from the catalog
// so a forgotten or extra grant fails the test.
func TestAppPrivilegeMatrix(t *testing.T) {
	d := testdb.Open(t, true)
	mig := d.Connect(t, d.MigrateURL)

	const (
		S = "SELECT"
		I = "INSERT"
		U = "UPDATE"
		D = "DELETE"
	)
	want := map[string][]string{
		"audit_log":       {S, I},
		"ledger_entries":  {S, I},
		"payment_history": {S, I},
		"booking_history": {S, I},
		"system_events":   {S, I, D},
		"payment_events":  {S, I}, // UPDATE is per column, see below

		"venues": {S, I, U}, "venue_hours": {S, I, U}, "court_types": {S, I, U}, "courts": {S, I, U},
		"court_blocks": {S, I, U}, "users": {S, I, U}, "bookings": {S, I, U}, "payments": {S, I, U},
		"refunds": {S, I, U}, "email_deliveries": {S, I, U},

		"sessions": {S, I, U, D}, "refresh_tokens": {S, I, U, D}, "court_claims": {S, I, U, D},
		"outbox_events": {S, I, U, D}, "idempotency_keys": {S, I, U, D},

		"goose_db_version": {S},
		"v_booking_facts":  {S}, "v_revenue_daily": {S},
	}
	rows, err := mig.Query(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname='public' AND c.relkind IN ('r','v')`)
	if err != nil {
		t.Fatal(err)
	}
	var rels []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		rels = append(rels, r)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, r := range rels {
		if _, ok := want[r]; !ok {
			t.Errorf("relation %s has no entry in the privilege matrix (grant it explicitly and list it here)", r)
		}
	}
	all := []string{S, I, U, D, "TRUNCATE", "REFERENCES", "TRIGGER"}
	for rel, grants := range want {
		set := map[string]bool{}
		for _, g := range grants {
			set[g] = true
		}
		for _, priv := range all {
			var has bool
			if err := mig.QueryRow(`SELECT has_table_privilege('lobby_app', $1, $2)`, "public."+rel, priv).Scan(&has); err != nil {
				t.Fatal(err)
			}
			if has != set[priv] {
				t.Errorf("lobby_app %s on %s = %v, want %v", priv, rel, has, set[priv])
			}
		}
		// The operator role never writes.
		for _, priv := range []string{I, U, D, "TRUNCATE"} {
			var has bool
			_ = mig.QueryRow(`SELECT has_table_privilege('lobby_readonly', $1, $2)`, "public."+rel, priv).Scan(&has)
			if has {
				t.Errorf("lobby_readonly has %s on %s", priv, rel)
			}
		}
	}
	// No DDL for the app role.
	var canCreate bool
	_ = mig.QueryRow(`SELECT has_schema_privilege('lobby_app','public','CREATE')`).Scan(&canCreate)
	if canCreate {
		t.Error("lobby_app can CREATE in schema public")
	}
}

func TestAnalyticsViews(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)

	// Monday 21 Dec 2026 00:30 local is still Sunday 20 Dec in UTC: the view
	// must group by local date.
	_, err := f.booking(admin, f.court1, time.Date(2026, 12, 21, 0, 0, 0, 0, jakarta), 1)
	mustOK(t, err, "booking after midnight local")
	_, err = f.booking(admin, f.court1, at(19, 10), 1) // Saturday
	mustOK(t, err, "weekend booking")

	// Read from a UTC session: the views must not depend on the session zone.
	utc, err := admin.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = utc.Close() }()
	if _, err := utc.ExecContext(context.Background(), `SET TIME ZONE 'UTC'`); err != nil {
		t.Fatal(err)
	}
	rows, err := utc.QueryContext(context.Background(), `SELECT local_date::text, local_hour, day_type FROM v_booking_facts ORDER BY starts_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	type fact struct {
		date string
		hour int
		day  string
	}
	var got []fact
	for rows.Next() {
		var x fact
		mustOK(t, rows.Scan(&x.date, &x.hour, &x.day), "scan")
		got = append(got, x)
	}
	want := []fact{{"2026-12-19", 10, "WEEKEND"}, {"2026-12-21", 0, "WEEKDAY"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("v_booking_facts = %+v, want %+v", got, want)
	}

	ins := func(typ string, cash int64, occurred time.Time) {
		_, err := admin.Exec(`INSERT INTO ledger_entries (id,venue_id,entry_type,cash_delta,occurred_at) VALUES ($1,$2,$3,$4,$5)`,
			id(), f.venue, typ, cash, occurred)
		mustOK(t, err, "ledger entry")
	}
	ins("PAYMENT_RECEIVED", 100000, time.Date(2026, 12, 21, 0, 30, 0, 0, jakarta))
	ins("PAYMENT_RECEIVED", 50000, at(21, 9))
	ins("REFUND_PAID", -40000, at(21, 12))
	var rec, refd, net int64
	var date string
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	mustOK(t, utc.QueryRowContext(context.Background(), `SELECT local_date::text, received, refunded, net FROM v_revenue_daily`).Scan(&date, &rec, &refd, &net), "revenue row")
	if date != "2026-12-21" || rec != 150000 || refd != 40000 || net != 110000 {
		t.Fatalf("v_revenue_daily = %s %d %d %d, want 2026-12-21 150000 40000 110000", date, rec, refd, net)
	}

	// A correction reduces the side it corrects; it is not a refund or income.
	ins("REVERSAL", -50000, at(21, 13)) // undoes a payment
	ins("REVERSAL", 40000, at(21, 14))  // undoes a paid refund
	mustOK(t, utc.QueryRowContext(context.Background(), `SELECT received, refunded, net FROM v_revenue_daily`).Scan(&rec, &refd, &net), "revenue after reversals")
	if rec != 100000 || refd != 0 || net != 100000 {
		t.Fatalf("v_revenue_daily after reversals = %d %d %d, want 100000 0 100000", rec, refd, net)
	}
}

func TestForeignKeysProtectHistory(t *testing.T) {
	d := testdb.Open(t, true)
	admin := d.Connect(t, d.AdminURL)
	f := newFixture(t, admin)
	_, err := admin.Exec(`INSERT INTO bookings (id,venue_id,court_id,user_id,kind,status,starts_at,ends_at,hours,hourly_price_snapshot,total_amount,created_by)
		VALUES ($1,$2,$3,$4,'ONLINE','CONFIRMED',$5,$6,1,1,1,$4)`, id(), f.venue, id(), f.player, at(29, 10), at(29, 11))
	wantCode(t, err, codeForeignKey, "booking for an unknown court")
	_, err = admin.Exec(`DELETE FROM courts WHERE id=$1`, f.court1)
	mustOK(t, err, "an unused court can be deleted by the owner")
}
