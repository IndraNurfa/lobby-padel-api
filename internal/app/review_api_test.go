package app

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/google/uuid"
)

// late pays a booking with the wrong amount, which flags the payment.
func (h *harness) late(court int, amount string) order {
	h.t.Helper()
	o := h.pay(court)
	h.notify(midtransNote(o, "settlement", amount), 200)
	return o
}

func TestReviewLatePayment(t *testing.T) {
	h := newHarness(t)
	owed, kept, normal := h.late(0, "1000.00"), h.late(1, "2000.00"), h.paid(2)
	review := func(who string, o order, body string, want int) obj {
		return h.call(who, "POST", "/v1/admin/payments/"+o.payment+"/review", body, want)
	}

	review(owed.player, owed, `{"action":"REFUND_OWED","note":"x"}`, 403)
	review("admin", owed, `{"action":"REFUND_OWED","note":" "}`, 422)
	review("admin", owed, `{"action":"MAYBE","note":"x"}`, 422)
	review("admin", order{payment: uuid.NewString()}, `{"action":"NO_REFUND","note":"x"}`, 404)
	review("admin", normal, `{"action":"NO_REFUND","note":"x"}`, 409)

	out := review("admin", owed, `{"action":"REFUND_OWED","note":"paid too little"}`, 200)
	if out["review_status"] != "RESOLVED_REFUND" || out["review_note"] != "paid too little" || out["reviewed_by"] != h.admin.String() {
		t.Errorf("owed = %v", out)
	}
	review("admin", owed, `{"action":"REFUND_OWED","note":"again"}`, 409)
	// The amount is what arrived, not what was asked.
	if got := h.refundOf(owed); got != "REFUND_PENDING/LATE_PAYMENT/1000" {
		t.Errorf("refund = %s", got)
	}

	if out = review("admin", kept, `{"action":"NO_REFUND","note":"agreed by phone"}`, 200); out["review_status"] != "RESOLVED_NO_REFUND" {
		t.Errorf("kept = %v", out)
	}
	if got := h.refundOf(kept); got != "-" {
		t.Errorf("no refund expected: %s", got)
	}
	if got := h.count(`ledger_entries WHERE entry_type='REFUND_OWED'`); got != "1" {
		t.Errorf("owed entries = %s", got)
	}
	if h.audited("PAYMENT_REVIEWED") != 2 {
		t.Error("audit entries missing")
	}
	h.invariant()
}

// A broken ledger is reported; a healthy one is not.
func TestLedgerInvariantCheck(t *testing.T) {
	h := newHarness(t)
	o := h.paid(0)
	h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/cancel", "", 200)
	s, err := NewScheduler(t.Context(), load(t, h.env), testLogger(&bytes.Buffer{}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.deps.close()
	broken := `system_events WHERE type='LEDGER_INVARIANT_BROKEN' AND severity='ERROR'`
	if err := s.deps.checkLedger(t.Context()); err != nil || h.count(broken) != "0" {
		t.Fatalf("healthy ledger: %v, events %s", err, h.count(broken))
	}
	h.exec(`UPDATE refunds SET amount = amount + 1`)
	if err := s.deps.checkLedger(t.Context()); err != nil || h.count(broken) != "1" {
		t.Fatalf("broken ledger: %v, events %s", err, h.count(broken))
	}
}

// Any order of cancellations, reviews and resolutions keeps the ledger equal
// to the pending refunds. The seed is fixed so a failure can be repeated.
func TestRefundScenariosKeepTheLedgerBalanced(t *testing.T) {
	h := newHarness(t)
	rng := rand.New(rand.NewPCG(8, 2026))
	for court := range 4 {
		var o order
		late := rng.IntN(2) == 0
		if late {
			o = h.late(court, "1500.00")
		} else {
			o = h.paid(court)
		}
		h.invariant()
		switch {
		case late && rng.IntN(2) == 0:
			h.call("admin", "POST", "/v1/admin/payments/"+o.payment+"/review", `{"action":"REFUND_OWED","note":"n"}`, 200)
		case late:
			h.call("admin", "POST", "/v1/admin/payments/"+o.payment+"/review", `{"action":"NO_REFUND","note":"n"}`, 200)
		case rng.IntN(2) == 0:
			h.call(o.player, "POST", "/v1/bookings/"+o.booking+"/cancel", "", 200)
		default:
			h.call("admin", "POST", "/v1/admin/bookings/"+o.booking+"/cancel", `{"reason":"r"}`, 200)
		}
		h.invariant()
		for _, r := range items(h.call("admin", "GET", "/v1/admin/refunds", "", 200)) {
			if rng.IntN(2) == 0 {
				h.call("admin", "POST", "/v1/admin/refunds/"+r["id"].(string)+"/resolve", `{"reference":"R"}`, 200)
				h.invariant()
			}
		}
	}
	sum := h.call("admin", "GET", "/v1/admin/ledger/summary", "", 200)
	if want := h.count(`refunds WHERE status='REFUND_PENDING'`); (sum["outstanding_refunds"] == 0.0) != (want == "0") {
		t.Errorf("summary = %v with %s pending", sum, want)
	}
	net := fmt.Sprintf("%.0f", sum["cash_in"].(float64)-sum["refunds_paid"].(float64))
	if want := h.scalar(`SELECT sum(cash_delta)::text FROM ledger_entries`); net != want {
		t.Errorf("net = %s, ledger %s", net, want)
	}
}

// A review takes the booking before the payment, as a notification does, so
// the two cannot deadlock.
func TestReviewLocksTheBookingFirst(t *testing.T) {
	h := newHarness(t)
	o := h.late(0, "1000.00")
	tx, err := h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`SELECT 1 FROM bookings WHERE id=$1 FOR UPDATE`, o.booking); err != nil {
		t.Fatal(err)
	}
	code := make(chan int, 1)
	go func() {
		code <- h.status("admin", "POST", "/v1/admin/payments/"+o.payment+"/review", `{"action":"REFUND_OWED","note":"n"}`)
	}()
	for i := 0; h.count(`pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'`) == "0"; i++ {
		if i > 200 {
			t.Fatal("the review never waited")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := tx.Exec(`SELECT 1 FROM payments WHERE id=$1 FOR UPDATE NOWAIT`, o.payment); err != nil {
		t.Errorf("the waiting review already holds the payment: %v", err)
	}
	_ = tx.Rollback()
	if got := <-code; got != 200 {
		t.Errorf("review = %d", got)
	}
}
