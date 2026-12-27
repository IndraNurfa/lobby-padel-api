package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/payment"
)

const webhook = "/v1/payments/midtrans/notification"

// order is a held booking with a started payment.
type order struct {
	player, booking, payment, id, amount string
}

// pay books court (index) on 27 December at 10:00 for a new player and starts
// the payment.
func (h *harness) pay(court int) order {
	h.t.Helper()
	token, _ := h.player()
	o := order{player: token, booking: h.book(token, h.courts[court], wib(27, 10), 1, 201, "")["id"].(string)}
	return h.start(o)
}

func (h *harness) start(o order) order {
	h.t.Helper()
	h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/payment", "", 200)
	row := `FROM payments WHERE booking_id=$1 AND status='PENDING'`
	o.payment = h.scalar(`SELECT id::text `+row, o.booking)
	o.id = h.scalar(`SELECT order_id `+row, o.booking)
	o.amount = h.scalar(`SELECT amount::text || '.00' `+row, o.booking)
	return o
}

// midtransNote is what Midtrans would send, signed with the signature secret key.
func midtransNote(o order, status, amount string) obj {
	code := map[string]string{"pending": "201", "deny": "202", "expire": "202"}[status]
	if code == "" {
		code = "200"
	}
	return obj{"order_id": o.id, "status_code": code, "gross_amount": amount,
		"signature_key": payment.Sign(o.id, code, amount, "test-signature"), "transaction_status": status,
		"transaction_id": "tx-" + o.id, "payment_type": "bank_transfer", "transaction_time": "2026-12-24 08:05:00"}
}

func (h *harness) notify(n obj, want int) {
	h.t.Helper()
	raw, err := json.Marshal(n)
	if err != nil {
		h.t.Fatal(err)
	}
	if got := h.hook(string(raw)); got != want {
		h.t.Fatalf("notification %v = %d, want %d", n["transaction_status"], got, want)
	}
}

// hook posts a raw notification; it is safe to use from goroutines.
func (h *harness) hook(body string) int {
	req := httptest.NewRequest(http.MethodPost, webhook, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.a.Router.ServeHTTP(rec, req)
	return rec.Code
}

// state is "payment status/review reason/booking status".
func (h *harness) state(o order) string {
	h.t.Helper()
	return h.scalar(`SELECT p.status || '/' || coalesce(p.review_reason,'-') || '/' || b.status
		FROM payments p JOIN bookings b ON b.id = p.booking_id WHERE p.id=$1`, o.payment)
}

func (h *harness) want(o order, state string) {
	h.t.Helper()
	if got := h.state(o); got != state {
		h.t.Errorf("state = %s, want %s", got, state)
	}
}

func TestPayAndSettle(t *testing.T) {
	h := newHarness(t)
	o := h.pay(0)
	again := h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/payment", "", 200)
	if again["snap_token"] != "tok-"+o.id || again["redirect_url"] != "https://pay.example.test/"+o.id ||
		again["expires_at"] != "2026-12-25T08:00:00+07:00" {
		t.Errorf("checkout = %v", again)
	}
	if o.id != "LP-"+strings.ReplaceAll(o.booking, "-", "") {
		t.Errorf("order id = %s", o.id)
	}
	if len(h.mid.created) != 1 {
		t.Fatalf("create calls = %d", len(h.mid.created))
	}
	sent, _ := json.Marshal(h.mid.created[0])
	for _, part := range []string{
		`"start_time":"2026-12-24 08:00:00 +0700"`, `"expiry":{"duration":1440,`, `"page_expiry":{"duration":1440,"unit":"minutes"}`,
		`"bca_va"`, `"gopay"`, `"shopeepay"`, `"other_qris"`,
		`"finish":"http://localhost:3000/bookings/` + o.booking + `"`,
	} {
		if !strings.Contains(string(sent), part) {
			t.Errorf("request lacks %s: %s", part, sent)
		}
	}
	if strings.Contains(string(sent), "example.test") && strings.Contains(string(sent), "customer") {
		t.Errorf("personal data sent: %s", sent)
	}
	if got := h.mid.auth["/snap/v1/transactions"]; got != "Basic "+base64.StdEncoding.EncodeToString([]byte("test:")) {
		t.Errorf("authorization = %q", got)
	}

	h.notify(midtransNote(o, "pending", o.amount), 200)
	h.want(o, "PENDING/-/PENDING_PAYMENT")
	h.notify(midtransNote(o, "settlement", o.amount), 200)
	h.want(o, "PAID/-/CONFIRMED")
	h.notify(midtransNote(o, "settlement", o.amount), 200) // repeated
	h.notify(midtransNote(o, "expire", o.amount), 200)     // out of order
	h.want(o, "PAID/-/CONFIRMED")
	for table, want := range map[string]string{
		`ledger_entries WHERE entry_type='PAYMENT_RECEIVED' AND cash_delta > 0 AND payment_id IS NOT NULL`: "1",
		`email_deliveries WHERE template='booking_confirmed'`:                                              "1",
		`payment_history`: "2",
		`payment_events WHERE processed_at IS NOT NULL`:                        "3",
		`court_claims WHERE expires_at IS NULL`:                                "1",
		`booking_history WHERE actor_type='WEBHOOK' AND to_status='CONFIRMED'`: "1",
	} {
		if got := h.count(table); got != want {
			t.Errorf("%s = %s, want %s", table, got, want)
		}
	}

	view := h.call(o.player, "GET", "/v1/bookings/"+o.booking, "", 200)["payment"].(obj)
	if view["status"] != "PAID" || view["method"] != "bank_transfer" {
		t.Errorf("booking payment = %v", view)
	}
	list := h.call(o.player, "GET", "/v1/payments", "", 200)
	item := list["items"].([]any)[0].(obj)
	if list["total"] != 1.0 || item["booking_id"] != o.booking || item["status"] != "PAID" || item["paid_at"] == nil {
		t.Errorf("history = %v", list)
	}
	other, _ := h.player()
	if got := h.call(other, "GET", "/v1/payments", "", 200)["total"]; got != 0.0 {
		t.Errorf("another player sees %v payments", got)
	}
}

func TestStartPaymentRules(t *testing.T) {
	h := newHarness(t)
	o := h.pay(0)
	other, _ := h.player()
	h.call(other, "POST", "/v1/bookings/"+o.booking+"/payment", "", 404)
	h.notify(midtransNote(o, "settlement", o.amount), 200)
	if got := h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/payment", "", 409)["code"]; got != "BOOKING_NOT_PAYABLE" {
		t.Errorf("confirmed: %v", got)
	}
	late := h.book(other, h.courts[1], wib(27, 10), 1, 201, "")["id"].(string)
	h.clk.Advance(24 * time.Hour) // exactly the deadline
	h.call(other, "POST", "/v1/bookings/"+late+"/payment", "", 409)
}

func TestMidtransFailureStartsAFreshAttempt(t *testing.T) {
	h := newHarness(t)
	token, _ := h.player()
	o := order{player: token, booking: h.book(token, h.courts[0], wib(27, 10), 1, 201, "")["id"].(string)}
	for _, status := range []int{500, 400} {
		h.mid.set(func() { h.mid.fail = status })
		if got := h.call(token, "POST", "/v1/bookings/"+o.booking+"/payment", "", 502)["code"]; got != "PAYMENT_PROVIDER_ERROR" {
			t.Errorf("%d: %v", status, got)
		}
	}
	h.mid.set(func() { h.mid.fail = 0 })
	o = h.start(o)
	if !strings.HasSuffix(o.id, "-3") {
		t.Errorf("order id = %s", o.id)
	}
	if got := h.count(`payments WHERE status='FAILED'`); got != "2" {
		t.Errorf("failed attempts = %s", got)
	}
}

func TestConcurrentPaymentStarts(t *testing.T) {
	h := newHarness(t)
	token, _ := h.player()
	id := h.book(token, h.courts[0], wib(27, 10), 1, 201, "")["id"].(string)
	codes, bodies := together(6, func(int) (int, obj) {
		return h.send(token, "POST", "/v1/bookings/"+id+"/payment", "", "")
	})
	for i, c := range codes {
		if c != 200 && bodies[i]["code"] != "REQUEST_IN_PROGRESS" {
			t.Errorf("start = %d %v", c, bodies[i])
		}
	}
	if !slices.Contains(codes, 200) || len(h.mid.created) != 1 || h.count(`payments`) != "1" {
		t.Errorf("codes %v, %d create calls, %s payments", codes, len(h.mid.created), h.count(`payments`))
	}
}

// While one request is talking to Midtrans another must not open a second
// page; a request that died is replaced after a while.
func TestPaymentStartInFlight(t *testing.T) {
	h := newHarness(t)
	token, _ := h.player()
	path := "/v1/bookings/" + h.book(token, h.courts[0], wib(27, 10), 1, 201, "")["id"].(string) + "/payment"
	gate, entered := make(chan struct{}), make(chan struct{}, 4)
	h.mid.set(func() { h.mid.gate, h.mid.entered = gate, entered })
	first := make(chan int, 1)
	go func() {
		code, _ := h.send(token, "POST", path, "", "")
		first <- code
	}()
	<-entered
	second := make(chan obj, 1)
	go func() {
		_, body := h.send(token, "POST", path, "", "")
		second <- body
	}()
	select {
	case body := <-second:
		if body["code"] != "REQUEST_IN_PROGRESS" {
			t.Errorf("second start = %v", body)
		}
	case <-entered:
		t.Error("a second payment page was requested")
	}
	close(gate)
	if code := <-first; code != 200 {
		t.Errorf("first start = %d", code)
	}

	// As if the server stopped between storing the attempt and the answer.
	h.mid.set(func() { h.mid.gate = nil })
	h.exec(`UPDATE payments SET snap_token = NULL, snap_redirect_url = NULL`)
	h.clk.Advance(31 * time.Second)
	h.call(token, "POST", path, "", 200)
	if got := h.count(`payments WHERE status='FAILED'`); got != "1" || len(h.mid.created) != 2 {
		t.Errorf("failed = %s, create calls = %d", got, len(h.mid.created))
	}
}

func TestWebhookRefusals(t *testing.T) {
	h := newHarness(t)
	o := h.pay(0)
	forged := midtransNote(o, "settlement", o.amount)
	forged["gross_amount"] = "1.00"
	h.notify(forged, 401)
	h.notify(midtransNote(order{id: "LP-unknown"}, "settlement", o.amount), 404)
	if got := h.hook(`{"order_id":`); got != 400 {
		t.Errorf("malformed = %d", got)
	}
	if got := h.hook(`{"pad":"` + strings.Repeat("x", 70_000) + `"}`); got != 400 {
		t.Errorf("oversized = %d", got)
	}
	h.want(o, "PENDING/-/PENDING_PAYMENT")
	for _, typ := range []string{"WEBHOOK_SIGNATURE_INVALID", "WEBHOOK_UNKNOWN_ORDER"} {
		if got := h.count(`system_events WHERE type=$1 AND severity='WARN'`, typ); got != "1" {
			t.Errorf("%s = %s", typ, got)
		}
	}
}

func TestLatePayments(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	mismatch := h.pay(0)
	h.notify(midtransNote(mismatch, "settlement", "1000.00"), 200)
	h.want(mismatch, "PAID/AMOUNT_MISMATCH/PENDING_PAYMENT")

	cancelled := h.pay(1)
	h.call("admin", "POST", "/v1/admin/bookings/"+cancelled.booking+"/cancel", `{"reason":"court repair"}`, 200)
	h.notify(midtransNote(cancelled, "settlement", cancelled.amount), 200)
	h.want(cancelled, "PAID/BOOKING_NOT_PENDING/CANCELLED")

	gaveUp := h.pay(2)
	h.notify(midtransNote(gaveUp, "expire", gaveUp.amount), 200)
	h.want(gaveUp, "EXPIRED/-/PENDING_PAYMENT")
	h.notify(midtransNote(gaveUp, "settlement", gaveUp.amount), 200)
	h.want(gaveUp, "PAID/PAYMENT_NOT_PENDING/PENDING_PAYMENT")

	overdue := h.pay(3) // deadline passes, sweeper has not run for it
	h.clk.Advance(25 * time.Hour)
	h.notify(midtransNote(overdue, "settlement", overdue.amount), 200)
	h.want(overdue, "PAID/HOLD_EXPIRED/PENDING_PAYMENT")
	if _, err := h.a.Bookings.ExpireHolds(ctx); err != nil {
		t.Fatal(err)
	}

	for table, want := range map[string]string{
		`payments WHERE is_late AND review_status='NEEDS_REVIEW'`:                 "4",
		`ledger_entries WHERE entry_type='PAYMENT_RECEIVED'`:                      "4",
		`ledger_entries WHERE cash_delta = 1000`:                                  "1",
		`email_deliveries WHERE template='payment_late'`:                          "4",
		`email_deliveries WHERE template='booking_confirmed'`:                     "0",
		`system_events WHERE type='PAYMENT_LATE' AND severity='WARN'`:             "4",
		`system_events WHERE type='PAYMENT_AMOUNT_MISMATCH' AND severity='ERROR'`: "1",
	} {
		if got := h.count(table); got != want {
			t.Errorf("%s = %s, want %s", table, got, want)
		}
	}
}

func TestFailedPaymentAllowsAnotherAttempt(t *testing.T) {
	h := newHarness(t)
	o := h.pay(0)
	h.notify(midtransNote(o, "deny", o.amount), 200)
	h.want(o, "FAILED/-/PENDING_PAYMENT")
	second := h.start(o)
	if second.id != o.id+"-2" {
		t.Errorf("order id = %s", second.id)
	}
	h.notify(midtransNote(second, "settlement", second.amount), 200)
	h.want(second, "PAID/-/CONFIRMED")
	h.notify(midtransNote(second, "refund", second.amount), 200)
	h.notify(midtransNote(second, "refund", second.amount), 200) // repeated
	h.want(second, "PAID/-/CONFIRMED")
	if got := h.count(`system_events WHERE type='MIDTRANS_REFUND_NOTIFICATION'`); got != "1" {
		t.Errorf("refund events = %s", got)
	}
}

func TestConcurrentDuplicateNotifications(t *testing.T) {
	h := newHarness(t)
	o := h.pay(0)
	raw, _ := json.Marshal(midtransNote(o, "settlement", o.amount))
	codes, _ := together(8, func(int) (int, obj) { return h.hook(string(raw)), nil })
	for _, c := range codes {
		if c != 200 {
			t.Errorf("codes = %v", codes)
			break
		}
	}
	h.want(o, "PAID/-/CONFIRMED")
	got := fmt.Sprint(h.count(`ledger_entries`), h.count(`email_deliveries WHERE template='booking_confirmed'`), h.count(`payment_history`))
	if got != "112" {
		t.Errorf("ledger, emails, history = %s", got)
	}
}

func TestReconcile(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	missed, unused := h.pay(0), h.pay(1)
	due := func() int {
		ids, err := h.a.Payments.Due(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(ids)
	}
	run := func(o order) {
		if err := h.a.Payments.Reconcile(ctx, uuid.MustParse(o.payment)); err != nil {
			t.Fatal(err)
		}
	}
	if n := due(); n != 0 {
		t.Errorf("due at once = %d", n)
	}
	h.clk.Advance(3 * time.Minute)
	if n := due(); n != 2 {
		t.Errorf("due after 3 minutes = %d", n)
	}
	h.mid.set(func() { h.mid.statuses[missed.id] = midtransNote(missed, "settlement", missed.amount) })
	run(missed)
	run(missed)
	run(unused)
	h.want(missed, "PAID/-/CONFIRMED")
	h.want(unused, "PENDING/-/PENDING_PAYMENT")
	if got := h.count(`system_events WHERE type='RECONCILIATION_FIXED'`); got != "1" {
		t.Errorf("fixed events = %s", got)
	}
	if got := h.count(`payment_history WHERE source='RECONCILIATION' AND to_status='PAID'`); got != "1" {
		t.Errorf("history = %s", got)
	}
	h.mid.set(func() { h.mid.fail = 500 })
	if err := h.a.Payments.Reconcile(ctx, uuid.MustParse(unused.payment)); err == nil {
		t.Error("a provider outage must be retried")
	}
	h.mid.set(func() { h.mid.fail = 0 })

	h.clk.Set(wib(25, 9).Add(-time.Second)) // just under an hour past the deadline
	run(unused)
	h.want(unused, "PENDING/-/PENDING_PAYMENT")
	h.clk.Advance(2 * time.Second)
	run(unused)
	h.want(unused, "EXPIRED/-/PENDING_PAYMENT")
	if got := h.count(`payment_history WHERE source='SYSTEM' AND to_status='EXPIRED'`); got != "1" {
		t.Errorf("history = %s", got)
	}
}

func TestCancelAsksMidtransToCancel(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	o := h.pay(0)
	h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/cancel", "", 200)
	if got := h.count(`outbox_events WHERE event_type='booking.cancelled' AND payload->>'payment_id' = $1`, o.payment); got != "1" {
		t.Fatalf("outbox = %s", got)
	}
	id := uuid.MustParse(o.payment)
	// Never used at Midtrans: nothing to cancel, which is success.
	if err := h.a.Payments.CancelProvider(ctx, id); err != nil {
		t.Fatal(err)
	}
	h.mid.set(func() { h.mid.statuses[o.id] = midtransNote(o, "pending", o.amount) })
	if err := h.a.Payments.CancelProvider(ctx, id); err != nil {
		t.Fatal(err)
	}
	h.mid.set(func() { h.mid.fail = 500 })
	if err := h.a.Payments.CancelProvider(ctx, id); err == nil {
		t.Error("an outage must be retried")
	}
	if len(h.mid.cancels) != 2 || h.mid.cancels[1] != o.id {
		t.Errorf("cancel calls = %v", h.mid.cancels)
	}
}

// Since 28 October 2026 Midtrans signs with the Signature Secret Key, so a
// notification signed with the server key is not from Midtrans.
func TestPaymentServerKeyDoesNotSign(t *testing.T) {
	h := newHarness(t)
	body := `{"order_id":"LP-x","status_code":"200","gross_amount":"1.00","transaction_status":"settlement","signature_key":"` +
		payment.Sign("LP-x", "200", "1.00", "test") + `"}`
	if got := h.hook(body); got != http.StatusUnauthorized {
		t.Fatalf("signed with the server key = %d, want 401", got)
	}
}

// Midtrans takes a 200 as delivered; its documentation suggests answering "OK".
func TestWebhookAnswersOK(t *testing.T) {
	h := newHarness(t)
	o := h.pay(0)
	raw, err := json.Marshal(midtransNote(o, "pending", "250000.00"))
	if err != nil {
		t.Fatal(err)
	}
	for _, delivery := range []string{"first", "repeat"} {
		rec := httptest.NewRecorder()
		h.a.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, webhook, strings.NewReader(string(raw))))
		if rec.Code != http.StatusOK || rec.Body.String() != "OK" {
			t.Errorf("%s delivery = %d %q, want 200 OK", delivery, rec.Code, rec.Body.String())
		}
	}
}

// The signature covers status_code but not transaction_status, so a genuine
// pending, denied or expired notification edited to "settlement" still verifies.
func TestEditedStatusDoesNotConfirm(t *testing.T) {
	h := newHarness(t)
	o := h.pay(0)
	for _, real := range []string{"pending", "deny", "expire"} {
		forged := midtransNote(o, real, o.amount)
		forged["transaction_status"] = "settlement"
		h.notify(forged, 200)
		h.want(o, "PENDING/-/PENDING_PAYMENT")
	}
	h.notify(midtransNote(o, "settlement", o.amount), 200)
	h.want(o, "PAID/-/CONFIRMED")
}
