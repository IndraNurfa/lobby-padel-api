package app

// Adversarial invariant and concurrency tests of M8, refunds and the ledger
// (LLD 03 sections 2, 3.4 and 3.7, LLD 09 "Cancellation, refund, ledger").

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
)

// qaPay books one hour on 27 December for a new player and starts the payment.
func (h *harness) qaPay(court, hour int) order {
	h.t.Helper()
	token, _ := h.player()
	o := order{player: token, booking: h.book(token, h.courts[court], wib(27, hour), 1, 201, "")["id"].(string)}
	return h.start(o)
}

func (h *harness) qaPaid(court, hour int) order {
	h.t.Helper()
	o := h.qaPay(court, hour)
	h.notify(midtransNote(o, "settlement", o.amount), 200)
	return o
}

// qaTwice is a booking whose first payment attempt was denied and whose second
// one confirmed it. A settlement of the first is then a late second payment.
func (h *harness) qaTwice(court, hour int) (first, second order) {
	h.t.Helper()
	first = h.qaPay(court, hour)
	h.notify(midtransNote(first, "deny", first.amount), 200)
	second = h.start(first)
	h.notify(midtransNote(second, "settlement", second.amount), 200)
	return first, second
}

func qaRaw(t *testing.T, o order, status string) string {
	t.Helper()
	raw, err := json.Marshal(midtransNote(o, status, o.amount))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// qaBody is the raw answer of a GET.
func (h *harness) qaBody(token, path string) string {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.a.Router.ServeHTTP(rec, req)
	return rec.Body.String()
}

func reviewPath(o order) string { return "/v1/admin/payments/" + o.payment + "/review" }
func cancelPath(o order) string { return "/v1/bookings/" + o.booking + "/cancel" }
func adminCancelPath(o order) string {
	return "/v1/admin/bookings/" + o.booking + "/cancel"
}

const (
	qaOwed   = `{"action":"REFUND_OWED","note":"qa"}`
	qaNone   = `{"action":"NO_REFUND","note":"qa"}`
	qaReason = `{"reason":"qa"}`
	qaRef    = `{"reference":"QA"}`
)

// money asserts every money invariant of the database as it is now.
func (h *harness) money() {
	h.t.Helper()
	h.invariant()
	if l, p, err := refund.CheckInvariant(context.Background(), h.a.store); err != nil || l != p {
		h.t.Errorf("CheckInvariant = %d, %d, %v", l, p, err)
	}
	for name, q := range map[string]string{
		"payments refunded beyond what was received": `payments p WHERE
			(SELECT coalesce(sum(amount),0) FROM refunds r WHERE r.payment_id=p.id AND r.status<>'NOT_ELIGIBLE') >
			(SELECT coalesce(sum(cash_delta),0) FROM ledger_entries l WHERE l.payment_id=p.id AND l.cash_delta>0)`,
		"payments with more money out than in": `payments p WHERE
			(SELECT coalesce(sum(cash_delta),0) FROM ledger_entries l WHERE l.payment_id=p.id) < 0`,
		"refunds whose ledger rows do not match their status": `refunds r WHERE
			(SELECT coalesce(sum(refund_liability_delta),0) FROM ledger_entries l WHERE l.refund_id=r.id)
				<> CASE WHEN r.status='REFUND_PENDING' THEN r.amount ELSE 0 END
			OR (SELECT count(*) FROM ledger_entries l WHERE l.refund_id=r.id AND entry_type='REFUND_OWED')
				<> CASE WHEN r.status='NOT_ELIGIBLE' THEN 0 ELSE 1 END
			OR (SELECT count(*) FROM ledger_entries l WHERE l.refund_id=r.id AND entry_type='REFUND_PAID')
				<> CASE WHEN r.status='REFUNDED' THEN 1 ELSE 0 END`,
		"paid payments not received exactly once": `payments p WHERE p.status='PAID' AND
			(SELECT count(*) FROM ledger_entries l WHERE l.payment_id=p.id
				AND entry_type IN ('PAYMENT_RECEIVED','OFFLINE_PAYMENT_RECORDED')) <> 1`,
		"refunds on another booking than their payment": `refunds r JOIN payments p ON p.id=r.payment_id
			WHERE p.booking_id<>r.booking_id`,
		"cancelled bookings that kept paid money without a refund record": `payments p JOIN bookings b ON b.id=p.booking_id
			WHERE b.status='CANCELLED' AND p.status='PAID' AND NOT p.is_late
			AND NOT EXISTS (SELECT 1 FROM refunds r WHERE r.payment_id=p.id)`,
	} {
		if got := h.count(q); got != "0" {
			h.t.Errorf("%s: %s", name, got)
		}
	}
}

// A settlement (by notification and by reconciliation) races a cancellation of
// the held booking. Either the booking was confirmed first and then cancelled
// with a refund, or it was cancelled first and the money is flagged as late.
func TestQACancelRacesSettlement(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	seen := map[string]int{}
	for i := range 48 {
		o := h.qaPay(i%3, 7+i/3)
		raw := qaRaw(t, o, "settlement")
		h.mid.set(func() { h.mid.statuses[o.id] = midtransNote(o, "settlement", o.amount) })
		admin := i%2 == 0
		// Shift the start of one side so that both orders happen.
		d := time.Duration(rand.IntN(6000)) * time.Microsecond
		cancelFirst := i%4 < 2
		var recErr error
		codes, bodies := together(3, func(n int) (int, obj) {
			switch n {
			case 0:
				if !cancelFirst {
					time.Sleep(d)
				}
				if admin {
					return h.send("admin", "POST", adminCancelPath(o), qaReason, "")
				}
				return h.send(o.player, "POST", cancelPath(o), "", "")
			case 1:
				if cancelFirst {
					time.Sleep(d)
				}
				return h.hook(raw), nil
			default:
				if cancelFirst {
					time.Sleep(d)
				}
				recErr = h.a.Payments.Reconcile(ctx, uuid.MustParse(o.payment))
				return 200, nil
			}
		})
		if codes[0] != 200 || codes[1] != 200 || recErr != nil {
			t.Fatalf("round %d: cancel %d %v, webhook %d, reconcile %v", i, codes[0], bodies[0], codes[1], recErr)
		}
		got := h.scalar(`SELECT b.status || '/' || p.status || '/' || coalesce(p.review_reason,'-') || '/' ||
			coalesce((SELECT r.status || ':' || r.reason FROM refunds r WHERE r.payment_id=p.id),'-')
			FROM payments p JOIN bookings b ON b.id=p.booking_id WHERE p.id=$1`, o.payment)
		reason := "PLAYER_CANCEL"
		if admin {
			reason = "ADMIN_CANCEL"
		}
		settled := "CANCELLED/PAID/-/REFUND_PENDING:" + reason
		late := "CANCELLED/PAID/BOOKING_NOT_PENDING/-"
		if got != settled && got != late {
			t.Errorf("round %d: %s", i, got)
		}
		if got == settled {
			seen["settled first"]++
		} else {
			seen["cancelled first"]++
		}
		if n := h.count(`court_claims WHERE booking_id=$1`, o.booking); n != "0" {
			t.Errorf("round %d: claims left = %s", i, n)
		}
	}
	t.Logf("orders seen: %v", seen)
	h.money()
}

func TestQAConcurrentCancels(t *testing.T) {
	h := newHarness(t)
	// The last two rounds are inside the cutoff for the player.
	for i := range 12 {
		if i == 10 {
			h.clk.Advance(wib(26, 12).Sub(h.clk.Now()))
		}
		var o order
		if i < 10 {
			o = h.qaPaid(0, 7+i)
		} else {
			o = h.qaPaid(1, i)
		}
		codes, bodies := together(8, func(n int) (int, obj) {
			if n%2 == 0 {
				return h.send("admin", "POST", adminCancelPath(o), qaReason, "")
			}
			return h.send(o.player, "POST", cancelPath(o), "", "")
		})
		ok := 0
		for n, c := range codes {
			switch {
			case c == 200:
				ok++
			case c != 409 || bodies[n]["code"] != "BOOKING_NOT_CANCELLABLE":
				t.Errorf("round %d: %d %v", i, c, bodies[n])
			}
		}
		if ok != 1 {
			t.Errorf("round %d: %d cancellations succeeded", i, ok)
		}
		for what, q := range map[string]string{
			"refunds":      `refunds WHERE booking_id=$1`,
			"history rows": `booking_history WHERE booking_id=$1 AND to_status='CANCELLED'`,
		} {
			if n := h.count(q, o.booking); n != "1" {
				t.Errorf("round %d: %s = %s", i, what, n)
			}
		}
		if n := h.count(`email_deliveries WHERE template='booking_cancelled' AND dedupe_key LIKE '%' || $1`, o.booking); n != "1" {
			t.Errorf("round %d: cancellation emails = %s", i, n)
		}
		want := "REFUND_PENDING/ADMIN_CANCEL"
		got := h.scalar(`SELECT status || '/' || reason FROM refunds WHERE booking_id=$1`, o.booking)
		if strings.HasSuffix(got, "PLAYER_CANCEL") {
			want = "REFUND_PENDING/PLAYER_CANCEL"
			if i >= 10 {
				want = "NOT_ELIGIBLE/PLAYER_CANCEL"
			}
		}
		if got != want {
			t.Errorf("round %d: refund = %s, want %s", i, got, want)
		}
	}
	h.money()
}

func TestQAConcurrentReviews(t *testing.T) {
	h := newHarness(t)
	for i := range 10 {
		o := h.qaPay(0, 7+i)
		h.notify(midtransNote(o, "settlement", "1234.00"), 200)
		actions := make([]string, 6)
		for n := range actions {
			actions[n] = qaOwed
			if i%2 == 1 && n%2 == 1 {
				actions[n] = qaNone
			}
		}
		codes, bodies := together(len(actions), func(n int) (int, obj) {
			return h.send("admin", "POST", reviewPath(o), actions[n], "")
		})
		var won []obj
		for n, c := range codes {
			switch {
			case c == 200:
				won = append(won, bodies[n])
			case c != 409:
				t.Errorf("round %d: %d %v", i, c, bodies[n])
			}
		}
		if len(won) != 1 {
			t.Fatalf("round %d: %d reviews succeeded", i, len(won))
		}
		want := "0"
		if won[0]["review_status"] == "RESOLVED_REFUND" {
			want = "1"
		}
		if n := h.count(`refunds WHERE payment_id=$1 AND amount=1234`, o.payment); n != want {
			t.Errorf("round %d: %v gives %s refunds", i, won[0]["review_status"], n)
		}
		if n := h.count(`audit_log WHERE action='PAYMENT_REVIEWED' AND target_id=$1`, o.payment); n != "1" {
			t.Errorf("round %d: audit entries = %s", i, n)
		}
	}
	h.money()
}

// The first attempt's money arrives after the second attempt confirmed the
// booking. The review of it races the cancellation of the booking, then both
// refunds are resolved, each by two admins at once.
func TestQASecondPaymentAndCancellationRefunds(t *testing.T) {
	h := newHarness(t)
	for i := range 10 {
		first, second := h.qaTwice(0, 7+i)
		raw := qaRaw(t, first, "settlement")
		codes, _ := together(6, func(int) (int, obj) { return h.hook(raw), nil })
		if slices.ContainsFunc(codes, func(c int) bool { return c != 200 }) {
			t.Fatalf("round %d: notifications = %v", i, codes)
		}
		h.want(first, "PAID/PAYMENT_NOT_PENDING/CONFIRMED")
		h.want(second, "PAID/-/CONFIRMED")
		h.money()

		codes, bodies := together(3, func(n int) (int, obj) {
			switch n {
			case 0:
				return h.send("admin", "POST", reviewPath(first), qaOwed, "")
			case 1:
				return h.send(first.player, "POST", cancelPath(first), "", "")
			default:
				// A normal payment is never reviewable.
				return h.send("admin", "POST", reviewPath(second), qaOwed, "")
			}
		})
		if codes[0] != 200 || codes[1] != 200 || codes[2] != 409 {
			t.Fatalf("round %d: codes %v %v", i, codes, bodies)
		}
		got := h.scalar(`SELECT string_agg(reason || ':' || status || ':' || (payment_id=$2)::text, ',' ORDER BY reason)
			FROM refunds WHERE booking_id=$1`, first.booking, first.payment)
		if got != "LATE_PAYMENT:REFUND_PENDING:true,PLAYER_CANCEL:REFUND_PENDING:false" {
			t.Errorf("round %d: refunds = %s", i, got)
		}
		h.money()
		view := h.call(first.player, "GET", "/v1/bookings/"+first.booking, "", 200)
		if r, _ := view["refund"].(obj); r["status"] != "REFUND_PENDING" {
			t.Errorf("round %d: booking refund = %v", i, view["refund"])
		}

		for _, id := range strings.Split(h.scalar(`SELECT string_agg(id::text, ',') FROM refunds WHERE booking_id=$1`,
			first.booking), ",") {
			codes, _ := together(4, func(int) (int, obj) {
				return h.send("admin", "POST", "/v1/admin/refunds/"+id+"/resolve", qaRef, "")
			})
			slices.Sort(codes)
			if !slices.Equal(codes, []int{200, 409, 409, 409}) {
				t.Errorf("round %d: resolve = %v", i, codes)
			}
			h.money()
		}
		if n := h.scalar(`SELECT sum(cash_delta)::text FROM ledger_entries WHERE booking_id=$1`, first.booking); n != "0" {
			t.Errorf("round %d: net cash = %s", i, n)
		}
	}
}

// Money for a cancelled booking arrives twice (two attempts): each payment is
// reviewed and refunded on its own, never more than once.
func TestQALatePaymentsOnACancelledBooking(t *testing.T) {
	h := newHarness(t)
	first := h.qaPay(0, 10)
	h.notify(midtransNote(first, "deny", first.amount), 200)
	second := h.start(first)
	h.call("admin", "POST", adminCancelPath(second), qaReason, 200)
	a, b := qaRaw(t, first, "settlement"), qaRaw(t, second, "settlement")
	codes, _ := together(8, func(n int) (int, obj) {
		if n%2 == 0 {
			return h.hook(a), nil
		}
		return h.hook(b), nil
	})
	if slices.ContainsFunc(codes, func(c int) bool { return c != 200 }) {
		t.Fatalf("notifications = %v", codes)
	}
	h.want(first, "PAID/PAYMENT_NOT_PENDING/CANCELLED")
	h.want(second, "PAID/BOOKING_NOT_PENDING/CANCELLED")
	codes, bodies := together(2, func(n int) (int, obj) {
		return h.send("admin", "POST", reviewPath([]order{first, second}[n]), qaOwed, "")
	})
	if codes[0] != 200 || codes[1] != 200 {
		t.Fatalf("reviews = %v %v", codes, bodies)
	}
	// A cancelled booking cannot be cancelled into a third refund.
	h.call("admin", "POST", adminCancelPath(second), qaReason, 409)
	if n := h.count(`refunds WHERE booking_id=$1 AND reason='LATE_PAYMENT'`, first.booking); n != "2" {
		t.Errorf("refunds = %s", n)
	}
	h.money()
}

// A player too late to be refunded can still be owed a second payment.
func TestQANotEligibleWithLateSecondPayment(t *testing.T) {
	h := newHarness(t)
	first, second := h.qaTwice(0, 10)
	h.clk.Advance(wib(27, 9).Sub(h.clk.Now()))
	h.call(second.player, "POST", cancelPath(second), "", 200)
	h.notify(midtransNote(first, "settlement", first.amount), 200)
	h.call("admin", "POST", reviewPath(first), qaOwed, 200)
	got := h.scalar(`SELECT string_agg(reason || ':' || status, ',' ORDER BY reason) FROM refunds WHERE booking_id=$1`,
		first.booking)
	if got != "LATE_PAYMENT:REFUND_PENDING,PLAYER_CANCEL:NOT_ELIGIBLE" {
		t.Errorf("refunds = %s", got)
	}
	id := h.scalar(`SELECT id::text FROM refunds WHERE status='NOT_ELIGIBLE'`)
	h.call("admin", "POST", "/v1/admin/refunds/"+id+"/resolve", qaRef, 409)
	h.money()
}

// A notification about a payment arrives while an admin reviews it (Midtrans
// reports refunds this way). Neither may fail: apply locks booking then
// payment, so a review that locks payment then booking (through the refund's
// foreign key) deadlocks with it. The table lock only holds the review at the
// point between the two locks, so that the interleaving is certain.
func TestQAReviewWhileNotificationArrives(t *testing.T) {
	h := newHarness(t)
	o := h.qaPay(0, 10)
	h.notify(midtransNote(o, "settlement", "1000.00"), 200)
	raw, err := json.Marshal(midtransNote(o, "refund", "1000.00"))
	if err != nil {
		t.Fatal(err)
	}

	tx, err := h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`LOCK TABLE refunds IN SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	waiting := func(n int) {
		t.Helper()
		for range 500 {
			if h.count(`pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'`) == fmt.Sprint(n) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("never saw %d waiting transactions", n)
	}
	review, hook := make(chan string, 1), make(chan int, 1)
	go func() {
		code, body := h.send("admin", "POST", reviewPath(o), qaOwed, "")
		review <- fmt.Sprint(code, " ", body["code"])
	}()
	waiting(1)
	go func() { hook <- h.hook(string(raw)) }()
	waiting(2)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := <-review; !strings.HasPrefix(got, "200") {
		t.Errorf("review = %s, want 200", got)
	}
	if got := <-hook; got != 200 {
		t.Errorf("notification = %d, want 200", got)
	}
	h.money()
}

func TestQALedgerIsAppendOnly(t *testing.T) {
	h := newHarness(t)
	o := h.qaPaid(0, 10)
	h.call(o.player, "POST", cancelPath(o), "", 200)
	app, err := sql.Open("pgx", h.env["DATABASE_URL"])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Close() }()
	snapshot := func() string {
		return h.scalar(`SELECT string_agg(l::text, ';' ORDER BY id) FROM ledger_entries l`)
	}
	before := snapshot()
	statements := []string{
		`UPDATE ledger_entries SET cash_delta = 0`,
		`UPDATE ledger_entries SET refund_liability_delta = 0 WHERE entry_type='REFUND_OWED'`,
		`DELETE FROM ledger_entries`,
		`TRUNCATE ledger_entries`,
		`TRUNCATE refunds CASCADE`,
		`INSERT INTO ledger_entries SELECT * FROM ledger_entries ON CONFLICT (id) DO UPDATE SET cash_delta = 0`,
	}
	for who, db := range map[string]*sql.DB{"app role": app, "superuser": h.db} {
		for _, q := range statements {
			if _, err := db.Exec(q); err == nil {
				t.Errorf("%s: %s succeeded", who, q)
			}
		}
	}
	if _, err := app.Exec(`DELETE FROM refunds`); err == nil {
		t.Error("app role deleted refunds")
	}
	for _, q := range []string{
		`ALTER TABLE ledger_entries DISABLE TRIGGER ALL`, `DROP TABLE ledger_entries CASCADE`,
	} {
		if _, err := app.Exec(q); err == nil {
			t.Errorf("app role: %s succeeded", q)
		}
	}
	if after := snapshot(); after != before {
		t.Errorf("ledger changed:\n%s\n%s", before, after)
	}
	h.money()
}

// An admin of another venue sees and changes nothing of this one.
func TestQAOtherVenueAdmin(t *testing.T) {
	h := newHarness(t)
	paid, late := h.qaPaid(0, 10), h.qaPay(0, 12)
	h.call(paid.player, "POST", cancelPath(paid), "", 200)
	h.notify(midtransNote(late, "settlement", "1000.00"), 200)
	id := h.scalar(`SELECT id::text FROM refunds`)

	other, user := uuid.New(), uuid.New()
	h.exec(`INSERT INTO venues SELECT (jsonb_populate_record(v, jsonb_build_object('id', $1::text, 'name', 'Other'))).*
		FROM venues v`, other.String())
	h.exec(`INSERT INTO users (id, venue_id, email, full_name, password_hash, role, status)
		VALUES ($1,$2,'other@example.test','Other','x','ADMIN','ACTIVE')`, user, other)
	h.ids["other"] = auth.Identity{UserID: user, VenueID: other, Role: auth.RoleAdmin, Status: auth.StatusActive}
	// An entry of the other venue, dated like ours.
	h.exec(`INSERT INTO ledger_entries (id, venue_id, entry_type, cash_delta, occurred_at)
		VALUES ($1,$2,'PAYMENT_RECEIVED',999,$3)`, uuid.New(), other, h.clk.Now())

	for _, status := range []string{"REFUND_PENDING", "REFUNDED", "NOT_ELIGIBLE"} {
		if got := h.call("other", "GET", "/v1/admin/refunds?status="+status, "", 200); got["total"] != 0.0 {
			t.Errorf("%s refunds = %v", status, got)
		}
	}
	h.call("other", "POST", "/v1/admin/refunds/"+id+"/resolve", qaRef, 404)
	h.call("other", "POST", reviewPath(late), qaOwed, 404)
	h.call("other", "GET", "/v1/admin/payments/"+late.payment, "", 404)
	h.call("other", "POST", adminCancelPath(late), qaReason, 404)

	for who, want := range map[string]struct {
		entries, cash, owed float64
	}{"other": {1, 999, 0}, "admin": {3, 251000, 250000}} {
		if got := h.call(who, "GET", "/v1/admin/ledger", "", 200); got["total"] != want.entries {
			t.Errorf("%s ledger = %v", who, got)
		}
		for _, group := range []string{"day", "method"} {
			got := h.call(who, "GET", "/v1/admin/ledger/summary?group_by="+group, "", 200)
			if got["cash_in"] != want.cash || got["outstanding_refunds"] != want.owed {
				t.Errorf("%s summary by %s = %v", who, group, got)
			}
		}
	}
	code, _ := h.send("other", "GET", "/v1/admin/ledger/export.csv", "", "")
	if code != 200 {
		t.Errorf("export = %d", code)
	}
	for _, path := range []string{"/v1/admin/ledger/export.csv", "/v1/admin/ledger", "/v1/admin/refunds"} {
		body := h.qaBody("other", path)
		for _, secret := range []string{paid.booking, paid.payment, late.payment, id} {
			if strings.Contains(body, secret) {
				t.Errorf("%s leaks %s", path, secret)
			}
		}
		// Players and anonymous callers get nothing at all.
		if code, _ := h.send(paid.player, "GET", path, "", ""); code != 403 {
			t.Errorf("player %s = %d", path, code)
		}
		if code := h.status("nobody", "GET", path, ""); code != 401 {
			t.Errorf("anonymous %s = %d", path, code)
		}
	}
	h.money()
}
