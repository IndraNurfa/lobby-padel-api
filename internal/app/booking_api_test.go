package app

// End-to-end tests of the booking core (LLD 09 section 3, "Booking and
// concurrency"): real router, real PostgreSQL.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/booking"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
)

// player creates a verified player and returns its token.
func (h *harness) player() (token string, id uuid.UUID) {
	h.t.Helper()
	id = uuid.New()
	token = id.String()
	h.exec(`INSERT INTO users (id, email, full_name, password_hash, role, status)
		VALUES ($1,$2,'Dewi','x','PLAYER','ACTIVE')`, id, token+"@example.test")
	h.ids[token] = auth.Identity{UserID: id, Role: auth.RolePlayer, Status: auth.StatusActive}
	return token, id
}

func bookingBody(court string, start time.Time, hours int) string {
	return fmt.Sprintf(`{"court_id":%q,"starts_at":%q,"hours":%d}`, court, start.Format(time.RFC3339), hours)
}

// send is one request without contract checks, safe to use from goroutines.
func (h *harness) send(token, method, path, body, key string) (int, obj) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.a.Router.ServeHTTP(rec, req)
	out := obj{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// book creates a booking and checks status and problem code.
func (h *harness) book(token, court string, start time.Time, hours, want int, code string) obj {
	h.t.Helper()
	got, out := h.send(token, "POST", "/v1/bookings", bookingBody(court, start, hours), uuid.NewString())
	if got != want || (code != "" && out["code"] != code) {
		h.t.Fatalf("book %s %dh = %d %v, want %d %s", start.Format("02 15:04"), hours, got, out, want, code)
	}
	return out
}

func (h *harness) count(q string, args ...any) string {
	h.t.Helper()
	return h.scalar("SELECT count(*)::text FROM "+q, args...)
}

func TestCreateBooking(t *testing.T) {
	h := newHarness(t)
	p, id := h.player()
	out := h.book(p, h.courts[0], wib(26, 10), 2, 201, "")
	court := out["court"].(obj)
	if out["status"] != "PENDING_PAYMENT" || out["kind"] != "ONLINE" || out["phase"] != nil ||
		court["name"] != "Court 1" || out["hours"].(float64) != 2 ||
		out["total_amount"].(float64) != 2*out["hourly_price"].(float64) ||
		out["hold_expires_at"] != wib(25, 8).Format(time.RFC3339) || out["payment"] != nil {
		t.Fatalf("booking = %v", out)
	}
	bid := out["id"].(string)
	if got := h.count(`booking_history WHERE booking_id=$1 AND to_status='PENDING_PAYMENT' AND actor_id=$2`, bid, id); got != "1" {
		t.Errorf("history rows = %s", got)
	}
	if got := h.count(`court_claims WHERE booking_id=$1 AND expires_at IS NOT NULL`, bid); got != "1" {
		t.Errorf("claims = %s", got)
	}
	// The response matches the contract.
	h.call(p, "GET", "/v1/bookings/"+bid, "", 200)
	// Availability no longer offers the two hours.
	av := h.call("", "GET", "/v1/availability?date=2026-12-26&court_id="+h.courts[0], "", 200)
	for _, s := range av["items"].([]any) {
		slot := s.(obj)
		taken := slot["hour"].(float64) == 10 || slot["hour"].(float64) == 11
		if slot["available"] == taken {
			t.Errorf("slot %v available=%v", slot["hour"], slot["available"])
		}
	}
}

func TestCreateBookingRules(t *testing.T) {
	h := newHarness(t)
	p, _ := h.player()
	c := h.courts[0]
	// Thursday 08:00: weekday 07-22, the weekend (26th, 27th) 07-23.
	for _, tc := range []struct {
		start  time.Time
		hours  int
		status int
		code   string
	}{
		{wib(24, 7), 1, 422, "IN_THE_PAST"},
		{wib(24, 9), 1, 422, "TOO_SOON"},
		{wib(24, 8).AddDate(0, 0, 31), 1, 422, "TOO_FAR"},
		{wib(24, 21), 2, 422, "OUTSIDE_OPENING_HOURS"},
		{wib(25, 6), 1, 422, "OUTSIDE_OPENING_HOURS"},
		{wib(26, 23), 1, 422, "OUTSIDE_OPENING_HOURS"},
		{wib(26, 23), 2, 422, "OUTSIDE_OPENING_HOURS"}, // over midnight
		{wib(25, 10).Add(30 * time.Minute), 1, 422, "VALIDATION_FAILED"},
		{wib(25, 10), 0, 422, "VALIDATION_FAILED"},
		{wib(25, 10), 4, 422, "VALIDATION_FAILED"},
	} {
		fresh, _ := h.player() // each player may ask 10 times a minute
		h.book(fresh, c, tc.start, tc.hours, tc.status, tc.code)
	}
	h.book(p, uuid.NewString(), wib(25, 10), 1, 404, "NOT_FOUND")
	h.exec(`UPDATE courts SET is_active=false WHERE id=$1`, h.courts[3])
	h.book(p, h.courts[3], wib(25, 10), 1, 404, "NOT_FOUND")
	if got := h.count("bookings"); got != "0" {
		t.Fatalf("bookings after refusals = %s", got)
	}
	// The last weekend hour and exactly 75 minutes ahead are allowed.
	h.book(p, c, wib(26, 22), 1, 201, "")
	h.clk.Set(wib(24, 7).Add(45 * time.Minute))
	out := h.book(p, c, wib(24, 9), 1, 201, "")
	if want := wib(24, 8).Format(time.RFC3339); out["hold_expires_at"] != want {
		t.Errorf("75 minutes ahead: hold ends %v, want %s", out["hold_expires_at"], want)
	}

	h.ids["unverified"] = auth.Identity{UserID: uuid.New(), Role: auth.RolePlayer, Status: "PENDING_VERIFICATION"}
	h.book("unverified", c, wib(27, 10), 1, 403, "EMAIL_NOT_VERIFIED")
	h.book("admin", c, wib(27, 10), 1, 403, "FORBIDDEN")
	if got, _ := h.send(p, "POST", "/v1/bookings", bookingBody(c, wib(27, 10), 1), ""); got != 400 {
		t.Errorf("missing Idempotency-Key = %d", got)
	}
}

func TestOverlapBlocksAndAdjacency(t *testing.T) {
	h := newHarness(t)
	a, _ := h.player()
	b, _ := h.player()
	c := h.courts[0]
	h.book(a, c, wib(25, 18), 2, 201, "")
	h.book(b, c, wib(25, 19), 2, 409, "SLOT_UNAVAILABLE")
	h.book(b, c, wib(25, 20), 1, 201, "")           // adjacent
	h.book(b, h.courts[1], wib(25, 19), 1, 201, "") // other court

	block := func(start, end time.Time, want int) {
		h.call("admin", "POST", "/v1/admin/courts/"+c+"/blocks", fmt.Sprintf(
			`{"starts_at":%q,"ends_at":%q,"reason":"maintenance"}`, start.Format(time.RFC3339), end.Format(time.RFC3339)), want)
	}
	block(wib(25, 18), wib(25, 19), 409) // booking first
	block(wib(25, 9), wib(25, 11), 201)
	h.book(a, c, wib(25, 10), 1, 409, "SLOT_UNAVAILABLE") // block first
}

func TestExpiredHoldIsReplaced(t *testing.T) {
	h := newHarness(t)
	a, aid := h.player()
	b, _ := h.player()
	old := h.book(a, h.courts[0], wib(27, 10), 1, 201, "")["id"].(string)
	h.clk.Advance(25 * time.Hour)
	h.book(b, h.courts[0], wib(27, 10), 1, 201, "")
	if got := h.scalar(`SELECT status FROM bookings WHERE id=$1`, old); got != "EXPIRED" {
		t.Errorf("old booking = %s", got)
	}
	if got := h.count(`booking_history WHERE booking_id=$1 AND to_status='EXPIRED' AND actor_type='SYSTEM'`, old); got != "1" {
		t.Errorf("history = %s", got)
	}
	if got := h.count(`email_deliveries WHERE template='payment_expired' AND user_id=$1 AND dedupe_key=$2`,
		aid, "payment_expired:"+old); got != "1" {
		t.Errorf("expiry email = %s", got)
	}
}

func TestSnapshotsSurviveVenueChanges(t *testing.T) {
	h := newHarness(t)
	a, _ := h.player()
	first := h.book(a, h.courts[0], wib(25, 21), 1, 201, "")
	h.exec(`UPDATE court_types SET hourly_price = hourly_price + 1000`)
	h.call("admin", "PUT", "/v1/admin/venue/hours/WEEKDAY", `{"open":"09:00","close":"17:00"}`, 200)
	again := h.call(a, "GET", "/v1/bookings/"+first["id"].(string), "", 200)
	if again["total_amount"] != first["total_amount"] || again["status"] != "PENDING_PAYMENT" || again["starts_at"] != first["starts_at"] {
		t.Errorf("existing booking changed: %v", again)
	}
	second := h.book(a, h.courts[1], wib(25, 10), 1, 201, "")
	if second["hourly_price"].(float64) != first["hourly_price"].(float64)+1000 {
		t.Errorf("new price = %v", second["hourly_price"])
	}
}

func TestIdempotency(t *testing.T) {
	h := newHarness(t)
	a, _ := h.player()
	other, _ := h.player()
	key, body := uuid.NewString(), bookingBody(h.courts[0], wib(25, 10), 1)
	code1, first := h.send(a, "POST", "/v1/bookings", body, key)
	h.clk.Advance(48 * time.Hour) // a replay is answered even when the rules now refuse the slot
	code2, second := h.send(a, "POST", "/v1/bookings", body, key)
	if code1 != 201 || code2 != 201 || first["id"] != second["id"] || first["hold_expires_at"] != second["hold_expires_at"] {
		t.Fatalf("replay: %d %v / %d %v", code1, first, code2, second)
	}
	if got := h.count("bookings"); got != "1" {
		t.Errorf("bookings = %s", got)
	}
	code, out := h.send(a, "POST", "/v1/bookings", bookingBody(h.courts[0], wib(28, 11), 1), key)
	if code != 422 || out["code"] != "IDEMPOTENCY_KEY_REUSED" {
		t.Errorf("reused key: %d %v", code, out)
	}
	// Keys belong to their user.
	if code, out := h.send(other, "POST", "/v1/bookings", bookingBody(h.courts[0], wib(28, 11), 1), key); code != 201 {
		t.Errorf("same key, other user: %d %v", code, out)
	}
	// A refused request does not use up its key.
	k := uuid.NewString()
	h.send(a, "POST", "/v1/bookings", bookingBody(h.courts[0], wib(28, 11), 1), k)
	if code, out := h.send(a, "POST", "/v1/bookings", bookingBody(h.courts[1], wib(28, 11), 1), k); code != 201 {
		t.Errorf("after a refusal: %d %v", code, out)
	}
}

// together runs n requests that start at the same moment.
func together(n int, f func(i int) (int, obj)) (codes []int, bodies []obj) {
	codes, bodies = make([]int, n), make([]obj, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			codes[i], bodies[i] = f(i)
		}()
	}
	close(start)
	wg.Wait()
	return codes, bodies
}

func TestConcurrentDuplicateKey(t *testing.T) {
	h := newHarness(t)
	a, _ := h.player()
	key, body := uuid.NewString(), bookingBody(h.courts[0], wib(25, 10), 1)
	codes, bodies := together(8, func(int) (int, obj) { return h.send(a, "POST", "/v1/bookings", body, key) })
	for i, c := range codes {
		if c != http.StatusCreated && bodies[i]["code"] != "REQUEST_IN_PROGRESS" {
			t.Errorf("request %d = %d %v", i, c, bodies[i])
		}
	}
	if got := h.count("bookings"); got != "1" {
		t.Errorf("bookings = %s", got)
	}
}

// Acceptance of M6: no double booking over at least 100 rounds.
func TestNoDoubleBooking(t *testing.T) {
	h := newHarness(t)
	const players, rounds = 20, 100
	for round := range rounds {
		tokens := make([]string, players)
		for i := range tokens {
			tokens[i], _ = h.player()
		}
		// A new slot each round; half the requests overlap it by one hour.
		start, court := wib(25, 9).AddDate(0, 0, round/8).Add(time.Duration(round%8)*time.Hour*1), h.courts[round%4]
		codes, bodies := together(players, func(i int) (int, obj) {
			return h.send(tokens[i], "POST", "/v1/bookings", bookingBody(court, start.Add(time.Duration(i%2)*time.Hour), 2), uuid.NewString())
		})
		won := 0
		for i, c := range codes {
			switch {
			case c == http.StatusCreated:
				won++
			case bodies[i]["code"] != "SLOT_UNAVAILABLE":
				t.Fatalf("round %d: %d %v", round, c, bodies[i])
			}
		}
		if won != 1 {
			t.Fatalf("round %d: %d bookings won", round, won)
		}
		h.exec(`DELETE FROM court_claims`) // free the courts for the next round
	}
	if got := h.count("bookings"); got != fmt.Sprint(rounds) {
		t.Errorf("bookings = %s", got)
	}
}

func TestHoldLimit(t *testing.T) {
	h := newHarness(t)
	for round := range 10 {
		a, id := h.player()
		day := 25 + round%3
		codes, bodies := together(4, func(i int) (int, obj) {
			return h.send(a, "POST", "/v1/bookings", bookingBody(h.courts[i], wib(day, 9+round), 1), uuid.NewString())
		})
		for i, c := range codes {
			if c != 201 && bodies[i]["code"] != "HOLD_LIMIT_REACHED" {
				t.Fatalf("round %d: %d %v", round, c, bodies[i])
			}
		}
		if got := h.count(`bookings WHERE user_id=$1`, id); got != "2" {
			t.Fatalf("round %d: unpaid holds = %s", round, got)
		}
	}
	// An expired hold that is not swept yet does not count.
	a, _ := h.player()
	h.book(a, h.courts[0], wib(29, 9), 1, 201, "")
	h.book(a, h.courts[0], wib(29, 10), 1, 201, "")
	h.book(a, h.courts[0], wib(29, 11), 1, 409, "HOLD_LIMIT_REACHED")
	h.clk.Advance(25 * time.Hour)
	h.book(a, h.courts[0], wib(29, 11), 1, 201, "")
}

func TestCreateBookingRateLimit(t *testing.T) {
	h := newHarness(t)
	a, _ := h.player()
	for i := range 10 {
		h.send(a, "POST", "/v1/bookings", bookingBody(h.courts[0], wib(25, 6), 1), fmt.Sprintf("%08d-0000-0000-0000-000000000000", i))
	}
	h.book(a, h.courts[0], wib(25, 10), 1, 429, "RATE_LIMITED")
}

func TestListAndOwnership(t *testing.T) {
	h := newHarness(t)
	a, aid := h.player()
	b, _ := h.player()
	one := h.book(a, h.courts[0], wib(25, 10), 1, 201, "")["id"].(string)
	two := h.book(a, h.courts[0], wib(28, 10), 1, 201, "")["id"].(string)
	theirs := h.book(b, h.courts[1], wib(25, 10), 1, 201, "")["id"].(string)

	list := func(token, path string, want ...string) {
		t.Helper()
		out := h.call(token, "GET", path, "", 200)
		var got []string
		for _, it := range out["items"].([]any) {
			got = append(got, it.(obj)["id"].(string))
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}
	list(a, "/v1/bookings", two, one) // newest start first
	list(a, "/v1/bookings?page=2&page_size=1", one)
	list(a, "/v1/bookings?from=2026-12-26&to=2026-12-28", two)
	list(a, "/v1/bookings?status=CONFIRMED")
	h.call(a, "GET", "/v1/bookings?status=NOPE", "", 422)
	h.call(a, "GET", "/v1/bookings?from=yesterday", "", 422)
	h.call(a, "GET", "/v1/bookings/"+theirs, "", 404)
	h.call(a, "POST", "/v1/bookings/"+theirs+"/cancel", "", 404)

	list("admin", "/v1/admin/bookings?user_id="+aid.String(), two, one)
	list("admin", "/v1/admin/bookings?court_id="+h.courts[1], theirs)
	list("admin", "/v1/admin/bookings?kind=WALK_IN")
	got := h.call("admin", "GET", "/v1/admin/bookings/"+theirs, "", 200)
	if got["user_id"] == nil {
		t.Errorf("admin view = %v", got)
	}
	if own := h.call(a, "GET", "/v1/bookings/"+one, "", 200); own["user_id"] != nil {
		t.Errorf("player view leaks admin fields: %v", own)
	}
	h.call(a, "GET", "/v1/admin/bookings", "", 403)
}

func walkInBody(court string, start time.Time, extra string) string {
	return fmt.Sprintf(`{"court_id":%q,"starts_at":%q,"hours":2,"customer_name":"Budi","payment_method":"cash"%s}`,
		court, start.Format(time.RFC3339), extra)
}

func TestWalkIn(t *testing.T) {
	h := newHarness(t)
	const path = "/v1/admin/bookings/walk-in"
	c := h.courts[0]
	h.call("admin", "POST", path, walkInBody(c, wib(24, 9), `,"confirm":false`), 422)
	h.call("admin", "POST", path, walkInBody(c, wib(24, 7), `,"confirm":true`), 422) // past
	// The lead-time rule does not apply.
	out := h.call("admin", "POST", path, walkInBody(c, wib(24, 9), `,"confirm":true,"customer_phone":"+6281234567890"`), 201)
	id := out["id"].(string)
	pay := out["payment"].(obj)
	if out["status"] != "CONFIRMED" || out["kind"] != "WALK_IN" || out["phase"] != "UPCOMING" || out["hold_expires_at"] != nil ||
		out["customer_name"] != "Budi" || out["customer_phone"] != "+6281234567890" || pay["status"] != "PAID" || pay["method"] != "cash" {
		t.Fatalf("walk-in = %v", out)
	}
	total := fmt.Sprint(int64(out["total_amount"].(float64)))
	for q, want := range map[string]string{
		`payments WHERE booking_id=$1 AND provider='OFFLINE' AND status='PAID' AND order_id IS NULL`:                                  "1",
		`payment_history h JOIN payments p ON p.id=h.payment_id WHERE p.booking_id=$1`:                                                "1",
		`ledger_entries WHERE booking_id=$1 AND entry_type='OFFLINE_PAYMENT_RECORDED' AND cash_delta=` + total + ` AND method='cash'`: "1",
		`audit_log WHERE target_id=$1 AND action='WALK_IN_CREATED'`:                                                                   "1",
		`booking_history WHERE booking_id=$1 AND to_status='CONFIRMED' AND actor_type='ADMIN'`:                                        "1",
		`court_claims WHERE booking_id=$1 AND expires_at IS NULL`:                                                                     "1",
		`bookings WHERE id=$1 AND position('6281234567890' in encode(customer_phone_enc,'escape'))=0`:                                 "1",
	} {
		if got := h.count(q, id); got != want {
			t.Errorf("%s = %s, want %s", q, got, want)
		}
	}
	h.call("admin", "POST", path, walkInBody(c, wib(24, 10), `,"confirm":true`), 409) // overlap
	h.call("admin", "POST", "/v1/admin/bookings/"+id+"/cancel", `{"reason":"mistake"}`, 409)
	if got := h.count("payments"); got != "1" {
		t.Errorf("payments after a refused walk-in = %s", got)
	}
	h.call("admin", "POST", path, `{"court_id":"`+c+`","starts_at":"2026-12-24T12:00:00+07:00","hours":1,"customer_name":" ","payment_method":"gold","confirm":true,"customer_phone":"x"}`, 422)
}

func TestCancel(t *testing.T) {
	h := newHarness(t)
	a, aid := h.player()
	hold := h.book(a, h.courts[0], wib(25, 10), 1, 201, "")["id"].(string)
	out := h.call(a, "POST", "/v1/bookings/"+hold+"/cancel", "", 200)
	if out["status"] != "CANCELLED" || out["hold_expires_at"] != nil || out["refund"] != nil {
		t.Fatalf("cancelled hold = %v", out)
	}
	h.call(a, "POST", "/v1/bookings/"+hold+"/cancel", "", 409)
	h.book(a, h.courts[0], wib(25, 10), 1, 201, "") // the slot is free again
	if got := h.count(`email_deliveries WHERE template='booking_cancelled'`); got != "0" {
		t.Errorf("a cancelled hold sends no email, got %s", got)
	}

	paid := h.book(a, h.courts[1], wib(25, 10), 1, 201, "")["id"].(string)
	if err := h.a.Bookings.Confirm(context.Background(), uuid.MustParse(paid), booking.ActorWebhook); err != nil {
		t.Fatal(err)
	}
	h.call("admin", "POST", "/v1/admin/bookings/"+paid+"/cancel", `{"reason":" "}`, 422)
	out = h.call("admin", "POST", "/v1/admin/bookings/"+paid+"/cancel", `{"reason":"court flooded"}`, 200)
	if out["status"] != "CANCELLED" {
		t.Fatalf("admin cancel = %v", out)
	}
	for q, want := range map[string]string{
		`audit_log WHERE target_id=$1 AND action='BOOKING_CANCELLED'`:                            "1",
		`booking_history WHERE booking_id=$1 AND from_status='CONFIRMED' AND actor_type='ADMIN'`: "1",
		`court_claims WHERE booking_id=$1`:                                                       "0",
		`bookings WHERE id=$1 AND cancel_reason='court flooded' AND cancelled_at IS NOT NULL`:    "1",
	} {
		if got := h.count(q, paid); got != want {
			t.Errorf("%s = %s, want %s", q, got, want)
		}
	}
	if got := h.count(`email_deliveries WHERE user_id=$1 AND dedupe_key=$2`, aid, "booking_cancelled:"+paid); got != "1" {
		t.Errorf("cancellation email = %s", got)
	}

	started := h.book(a, h.courts[2], wib(25, 10), 1, 201, "")["id"].(string)
	if err := h.a.Bookings.Confirm(context.Background(), uuid.MustParse(started), booking.ActorWebhook); err != nil {
		t.Fatal(err)
	}
	h.clk.Set(wib(25, 10))
	if got := h.call(a, "POST", "/v1/bookings/"+started+"/cancel", "", 409); got["code"] != "BOOKING_STARTED" {
		t.Errorf("cancel after start = %v", got)
	}
}

func TestConfirm(t *testing.T) {
	h := newHarness(t)
	a, _ := h.player()
	ctx := context.Background()
	id := h.book(a, h.courts[0], wib(27, 10), 1, 201, "")["id"].(string)
	if err := h.a.Bookings.Confirm(ctx, uuid.MustParse(id), booking.ActorWebhook); err != nil {
		t.Fatal(err)
	}
	out := h.call(a, "GET", "/v1/bookings/"+id, "", 200)
	if out["status"] != "CONFIRMED" || out["phase"] != "UPCOMING" || out["hold_expires_at"] != nil {
		t.Errorf("confirmed = %v", out)
	}
	if got := h.count(`court_claims WHERE booking_id=$1 AND expires_at IS NULL`, id); got != "1" {
		t.Errorf("permanent claim = %s", got)
	}
	if got := h.count(`email_deliveries WHERE dedupe_key=$1`, "booking_confirmed:"+id); got != "1" {
		t.Errorf("confirmation email = %s", got)
	}
	if err := h.a.Bookings.Confirm(ctx, uuid.MustParse(id), booking.ActorWebhook); err == nil {
		t.Error("confirming twice must fail")
	}
	late := h.book(a, h.courts[1], wib(27, 10), 1, 201, "")["id"].(string)
	h.clk.Advance(25 * time.Hour)
	if err := h.a.Bookings.Confirm(ctx, uuid.MustParse(late), booking.ActorWebhook); err == nil {
		t.Error("confirming after the deadline must fail")
	}
}

func TestExpireHolds(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a, _ := h.player()
	b, _ := h.player()
	old := h.book(a, h.courts[0], wib(27, 10), 1, 201, "")["id"].(string)
	h.clk.Advance(12 * time.Hour)
	young := h.book(b, h.courts[1], wib(27, 10), 1, 201, "")["id"].(string)
	h.clk.Advance(12 * time.Hour) // exactly the deadline of the first
	for i := range 2 {
		n, err := h.a.Bookings.ExpireHolds(ctx)
		if err != nil || n != 1-i {
			t.Fatalf("run %d expired %d, %v", i, n, err)
		}
	}
	if h.scalar(`SELECT status FROM bookings WHERE id=$1`, old) != "EXPIRED" ||
		h.scalar(`SELECT status FROM bookings WHERE id=$1`, young) != "PENDING_PAYMENT" {
		t.Error("wrong booking expired")
	}
	if got := h.count(`court_claims`); got != "1" {
		t.Errorf("claims = %s", got)
	}
	if got := h.count(`email_deliveries WHERE template='payment_expired'`); got != "1" {
		t.Errorf("emails = %s", got)
	}
}

func TestSendReminders(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a, _ := h.player()
	confirm := func(court int, start time.Time) string {
		id := h.book(a, h.courts[court], start, 1, 201, "")["id"].(string)
		if err := h.a.Bookings.Confirm(ctx, uuid.MustParse(id), booking.ActorWebhook); err != nil {
			t.Fatal(err)
		}
		return id
	}
	due := confirm(0, wib(26, 10)) // booked 50 h before
	confirm(1, wib(28, 10))        // not yet within 24 h
	h.clk.Set(wib(25, 12))
	confirm(2, wib(26, 11))                         // booked less than 24 h before
	h.book(a, h.courts[3], wib(26, 11), 1, 201, "") // unpaid
	for range 2 {
		if err := h.a.Bookings.SendReminders(ctx); err != nil {
			t.Fatal(err)
		}
	}
	got := h.scalar(`SELECT coalesce(string_agg(dedupe_key, ','), '') FROM email_deliveries WHERE template='booking_reminder'`)
	if got != "reminder:"+due {
		t.Errorf("reminders = %s", got)
	}
}

// Confirming rewrites the claim while others try to take the same time; they
// must lose cleanly.
func TestConfirmDuringCompetingBookings(t *testing.T) {
	h := newHarness(t)
	for round := range 60 {
		owner, _ := h.player()
		start := wib(25, 9).AddDate(0, 0, round/8).Add(time.Duration(round%8) * time.Hour)
		id := uuid.MustParse(h.book(owner, h.courts[0], start, 1, 201, "")["id"].(string))
		others := make([]string, 6)
		for i := range others {
			others[i], _ = h.player()
		}
		var confirmErr error
		codes, bodies := together(len(others)+1, func(i int) (int, obj) {
			if i == len(others) {
				confirmErr = h.a.Bookings.Confirm(context.Background(), id, booking.ActorWebhook)
				return 0, nil
			}
			return h.send(others[i], "POST", "/v1/bookings", bookingBody(h.courts[0], start, 1), uuid.NewString())
		})
		if confirmErr != nil {
			t.Fatalf("round %d: confirm: %v", round, confirmErr)
		}
		for i := range others {
			if bodies[i]["code"] != "SLOT_UNAVAILABLE" {
				t.Fatalf("round %d: %d %v", round, codes[i], bodies[i])
			}
		}
	}
}

// D-053: the desk may book the hour that is already running; online may not.
func TestLateWalkIn(t *testing.T) {
	h := newHarness(t)
	const path = "/v1/admin/bookings/walk-in"
	p, _ := h.player()
	h.clk.Set(wib(24, 10).Add(5 * time.Minute))
	h.book(p, h.courts[1], wib(24, 10), 1, 422, "IN_THE_PAST")
	if got := h.call("admin", "POST", path, walkInBody(h.courts[0], wib(24, 9), `,"confirm":true`), 422); got["code"] != "IN_THE_PAST" {
		t.Errorf("an hour that is over = %v", got)
	}
	out := h.call("admin", "POST", path, walkInBody(h.courts[0], wib(24, 10), `,"confirm":true`), 201)
	if out["phase"] != "IN_PROGRESS" || out["total_amount"].(float64) != 2*out["hourly_price"].(float64) {
		t.Errorf("late walk-in = %v", out)
	}
	// On the stroke of the next hour the previous one is over.
	h.clk.Set(wib(24, 11))
	h.call("admin", "POST", path, walkInBody(h.courts[1], wib(24, 10), `,"confirm":true`), 422)
}
