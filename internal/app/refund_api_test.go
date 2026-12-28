package app

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/IndraNurfa/lobby-padel-api/internal/identity"
	"github.com/IndraNurfa/lobby-padel-api/internal/notification"
)

// paid books and pays one hour on 27 December at 10:00.
func (h *harness) paid(court int) order {
	h.t.Helper()
	o := h.pay(court)
	h.notify(midtransNote(o, "settlement", o.amount), 200)
	return o
}

func (h *harness) refundOf(o order) string {
	h.t.Helper()
	return h.scalar(`SELECT coalesce((SELECT status || '/' || reason || '/' || amount FROM refunds WHERE booking_id=$1), '-')`, o.booking)
}

// invariant is liability in the ledger against the pending refunds.
func (h *harness) invariant() {
	h.t.Helper()
	got := h.scalar(`SELECT (SELECT coalesce(sum(refund_liability_delta),0) FROM ledger_entries)::text || '=' ||
		(SELECT coalesce(sum(amount),0) FROM refunds WHERE status='REFUND_PENDING')::text`)
	want := h.scalar(`SELECT s::text || '=' || s::text FROM
		(SELECT coalesce(sum(amount),0) s FROM refunds WHERE status='REFUND_PENDING') x`)
	if got != want {
		h.t.Errorf("ledger liability and pending refunds differ: %s", got)
	}
}

// The player's refund needs strictly more than 24 hours before the start.
func TestPlayerCancelCutoff(t *testing.T) {
	h := newHarness(t)
	early, exact, late := h.paid(0), h.paid(1), h.paid(2)
	cancel := func(o order) obj {
		return h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/cancel", "", 200)
	}

	h.clk.Advance(wib(26, 10).Add(-time.Minute).Sub(h.clk.Now())) // 24h01m before
	out := cancel(early)
	if r, _ := out["refund"].(obj); r["status"] != "REFUND_PENDING" {
		t.Errorf("24h01m: refund = %v", out["refund"])
	}
	h.clk.Advance(time.Minute) // exactly 24h
	cancel(exact)
	h.clk.Advance(time.Minute) // 23h59m
	cancel(late)

	for o, want := range map[*order]string{
		&early: "REFUND_PENDING/PLAYER_CANCEL/" + early.amount[:len(early.amount)-3],
		&exact: "NOT_ELIGIBLE/PLAYER_CANCEL/" + exact.amount[:len(exact.amount)-3],
		&late:  "NOT_ELIGIBLE/PLAYER_CANCEL/" + late.amount[:len(late.amount)-3],
	} {
		if got := h.refundOf(*o); got != want {
			t.Errorf("refund = %s, want %s", got, want)
		}
	}
	if got := h.count(`ledger_entries WHERE entry_type='REFUND_OWED'`); got != "1" {
		t.Errorf("owed entries = %s, want 1", got)
	}
	got := h.call(late.player, "GET", "/v1/bookings/"+late.booking, "", 200)
	if r, _ := got["refund"].(obj); r["status"] != "NOT_ELIGIBLE" {
		t.Errorf("view = %v", got["refund"])
	}
	h.invariant()
}

func TestAdminCancelAlwaysOwesAndUnpaidOwesNothing(t *testing.T) {
	h := newHarness(t)
	o, held := h.paid(0), h.pay(1)
	h.clk.Advance(wib(27, 9).Sub(h.clk.Now()))
	h.call("admin", "POST", "/v1/admin/bookings/"+o.booking+"/cancel", `{"reason":"court repair"}`, 200)
	if got := h.refundOf(o); got != "REFUND_PENDING/ADMIN_CANCEL/"+o.amount[:len(o.amount)-3] {
		t.Errorf("refund = %s", got)
	}
	h.clk.Advance(wib(24, 9).Sub(h.clk.Now()))
	h.call("admin", "POST", "/v1/admin/bookings/"+held.booking+"/cancel", `{"reason":"court repair"}`, 200)
	if got := h.refundOf(held); got != "-" {
		t.Errorf("unpaid hold: refund = %s", got)
	}
	h.invariant()
}

func TestResolveRefund(t *testing.T) {
	h := newHarness(t)
	o := h.paid(0)
	h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/cancel", "", 200)

	list := items(h.call("admin", "GET", "/v1/admin/refunds", "", 200))
	if len(list) != 1 || list[0]["status"] != "REFUND_PENDING" || list[0]["booking_id"] != o.booking {
		t.Fatalf("pending = %v", list)
	}
	path := "/v1/admin/refunds/" + list[0]["id"].(string) + "/resolve"
	h.call(o.player, "POST", path, `{"reference":"MT-1"}`, 403)
	h.call("admin", "POST", path, `{"reference":"  "}`, 422)

	// Two admins press the button together: one wins.
	codes := make(chan int, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- h.status("admin", "POST", path, `{"reference":"MT-1","note":"sent"}`)
		}()
	}
	wg.Wait()
	if a, b := <-codes, <-codes; a+b != 200+409 {
		t.Fatalf("codes = %d, %d", a, b)
	}
	h.call("admin", "POST", path, `{"reference":"MT-2"}`, 409)

	if got := h.scalar(`SELECT status || '/' || reference || '/' || note || '/' || (resolved_by=$1)::text FROM refunds`, h.admin); got != "REFUNDED/MT-1/sent/true" {
		t.Errorf("refund = %s", got)
	}
	price := o.amount[:len(o.amount)-3]
	if got := h.scalar(`SELECT cash_delta::text || '/' || refund_liability_delta::text FROM ledger_entries
		WHERE entry_type='REFUND_PAID'`); got != "-"+price+"/-"+price {
		t.Errorf("paid entry = %s", got)
	}
	if got := h.scalar(`SELECT sum(cash_delta)::text FROM ledger_entries`); got != "0" {
		t.Errorf("net cash = %s", got)
	}
	if h.audited("REFUND_MARKED_PAID") != 1 || h.count(`email_deliveries WHERE template='refund_completed'`) != "1" {
		t.Error("audit entry or email missing")
	}
	if got := items(h.call("admin", "GET", "/v1/admin/refunds", "", 200)); len(got) != 0 {
		t.Errorf("still pending: %v", got)
	}
	if got := items(h.call("admin", "GET", "/v1/admin/refunds?status=REFUNDED", "", 200)); len(got) != 1 {
		t.Errorf("refunded = %v", got)
	}
	h.call("admin", "GET", "/v1/admin/refunds?status=nope", "", 422)
	h.invariant()
}

// status performs a request and only returns the code; safe in goroutines.
func (h *harness) status(token, method, path, body string) int {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.a.Router.ServeHTTP(rec, req)
	return rec.Code
}

// The cancellation email says what happens to the money.
func TestRefundEmails(t *testing.T) {
	h := newHarness(t)
	o := h.paid(0)
	h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/cancel", "", 200)
	n, err := h.a.Bookings.Notice(t.Context(), uuid.MustParse(o.booking))
	if err != nil || n.Refund == nil || n.Refund.Status != "REFUND_PENDING" {
		t.Fatalf("notice = %+v, %v", n.Refund, err)
	}
}

// The ledger endpoints through the router, and a correction of a payment: it
// lowers the money received, it is not a refund (view v_revenue_daily).
func TestLedgerThroughTheAPI(t *testing.T) {
	h := newHarness(t)
	o := h.paid(0)
	price := float64(250000)
	h.exec(`INSERT INTO ledger_entries (id, venue_id, entry_type, cash_delta, reverses_entry_id, note, occurred_at)
		SELECT $1, venue_id, 'REVERSAL', -cash_delta, id, 'typo', occurred_at FROM ledger_entries WHERE booking_id=$2`,
		uuid.NewString(), o.booking)

	sum := h.call("admin", "GET", "/v1/admin/ledger/summary", "", 200)
	if sum["cash_in"] != 0.0 || sum["refunds_paid"] != 0.0 || sum["net_cash"] != 0.0 {
		t.Errorf("after a reversal of %v: %v", price, sum)
	}
	if got := items(h.call("admin", "GET", "/v1/admin/ledger?entry_type=REVERSAL", "", 200)); len(got) != 1 {
		t.Errorf("ledger = %v", got)
	}
	h.call(o.player, "GET", "/v1/admin/ledger", "", 403)
	h.call(o.player, "GET", "/v1/admin/ledger/export.csv", "", 403)
}

type capturedMail struct{ sent []notification.Message }

func (c *capturedMail) Send(_ context.Context, m notification.Message) error {
	c.sent = append(c.sent, m)
	return nil
}

// The completion email names the amount and the transfer reference, so the
// player can find the money in their statement.
func TestRefundCompletedEmailHasTheReference(t *testing.T) {
	h := newHarness(t)
	o := h.paid(0)
	h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/cancel", "", 200)
	id := items(h.call("admin", "GET", "/v1/admin/refunds", "", 200))[0]["id"].(string)
	h.call("admin", "POST", "/v1/admin/refunds/"+id+"/resolve", `{"reference":"TRF-889","note":"internal only"}`, 200)

	d, err := newJobDeps(t.Context(), load(t, h.env), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	box := &capturedMail{}
	mail := notification.NewService(notification.Config{Store: d.store, Events: d.events, Clock: h.clk, Mailer: box})
	bookingEmails(mail, d.bookings, d.payments, identity.New(identity.Config{Store: d.store}),
		newRefunds(d.store, h.clk, mail), "http://web.test")
	mux := asynq.NewServeMux()
	mail.Register(mux)
	payload := h.scalar(`SELECT payload::text FROM outbox_events WHERE event_type=$1 AND payload->>'delivery_id' =
		(SELECT id::text FROM email_deliveries WHERE template='refund_completed')`, notification.EventEmailRequested)
	task, _ := notification.EmailTask([]byte(payload))
	if err := mux.ProcessTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if len(box.sent) != 1 {
		t.Fatalf("sent = %d", len(box.sent))
	}
	for _, body := range []string{box.sent[0].Text, box.sent[0].HTML} {
		if !strings.Contains(body, "Reference: TRF-889") || !strings.Contains(body, "250,000") || strings.Contains(body, "internal only") {
			t.Errorf("body = %s", body)
		}
	}

	// A second payment that is undone before its email went out: no email may
	// claim the money was sent.
	h.call("admin", "POST", "/v1/admin/refunds/"+id+"/reverse", `{"reason":"bounced"}`, 200)
	h.call("admin", "POST", "/v1/admin/refunds/"+id+"/resolve", `{"reference":"TRF-890"}`, 200)
	h.call("admin", "POST", "/v1/admin/refunds/"+id+"/reverse", `{"reason":"bounced again"}`, 200)
	again := h.scalar(`SELECT payload::text FROM outbox_events WHERE event_type=$1 AND payload->>'delivery_id' =
		(SELECT id::text FROM email_deliveries WHERE dedupe_key='refund_completed:' || $2 || ':1')`,
		notification.EventEmailRequested, id)
	task, _ = notification.EmailTask([]byte(again))
	_ = mux.ProcessTask(t.Context(), task)
	if len(box.sent) != 1 {
		t.Errorf("sent = %d after a reversal", len(box.sent))
	}
}

// A refund marked paid by mistake (the transfer failed) is undone: it waits
// again, the ledger gets a REVERSAL, and it can be paid once more.
func TestReverseRefund(t *testing.T) {
	h := newHarness(t)
	o := h.paid(0)
	h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/cancel", "", 200)
	id := items(h.call("admin", "GET", "/v1/admin/refunds", "", 200))[0]["id"].(string)
	path := "/v1/admin/refunds/" + id
	h.call("admin", "POST", path+"/reverse", `{"reason":"not paid yet"}`, 409)
	h.call("admin", "POST", path+"/resolve", `{"reference":"TRF-1"}`, 200)

	h.call(o.player, "POST", path+"/reverse", `{"reason":"x"}`, 403)
	h.call("admin", "POST", path+"/reverse", `{"reason":" "}`, 422)
	h.call("admin", "POST", "/v1/admin/refunds/"+uuid.NewString()+"/reverse", `{"reason":"x"}`, 404)
	out := h.call("admin", "POST", path+"/reverse", `{"reason":"transfer bounced"}`, 200)
	if out["status"] != "REFUND_PENDING" || out["reference"] != nil || out["resolved_by"] != nil {
		t.Errorf("reversed = %v", out)
	}
	h.call("admin", "POST", path+"/reverse", `{"reason":"again"}`, 409)
	h.invariant()

	price := o.amount[:len(o.amount)-3]
	if got := h.scalar(`SELECT r.cash_delta || '/' || r.refund_liability_delta || '/' || r.note || '/' || p.entry_type
		FROM ledger_entries r JOIN ledger_entries p ON p.id = r.reverses_entry_id WHERE r.entry_type='REVERSAL'`); got != price+"/"+price+"/transfer bounced/REFUND_PAID" {
		t.Errorf("reversal entry = %s", got)
	}
	if h.audited("REFUND_REVERSED") != 1 {
		t.Error("audit entry missing")
	}
	sum := h.call("admin", "GET", "/v1/admin/ledger/summary", "", 200)
	if sum["refunds_paid"] != 0.0 || sum["outstanding_refunds"] != 250000.0 {
		t.Errorf("summary = %v", sum)
	}

	// Paid for real, then undone again: each reversal points at its own payment.
	h.call("admin", "POST", path+"/resolve", `{"reference":"TRF-2"}`, 200)
	if got := h.count(`email_deliveries WHERE template='refund_completed'`); got != "2" {
		t.Errorf("completion emails = %s, want one per payment", got)
	}
	h.call("admin", "POST", path+"/reverse", `{"reason":"bounced again"}`, 200)
	if got := h.count(`(SELECT DISTINCT reverses_entry_id FROM ledger_entries WHERE entry_type='REVERSAL') x`); got != "2" {
		t.Errorf("distinct reversed entries = %s", got)
	}
	h.invariant()
}
