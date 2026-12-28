package app

import (
	"net/url"
	"testing"
)

// The desk must be able to see and find who booked online (audit C-05).
func TestAdminSeesAndFindsTheOnlineCustomer(t *testing.T) {
	h := newHarness(t)
	o := h.paid(0)
	h.call(o.player, "PATCH", "/v1/me", `{"phone":"+628123456789"}`, 200)
	email := o.player + "@example.test"

	check := func(where string, got obj) {
		t.Helper()
		// Lists mask the phone; the full number is on the user detail (LLD 04).
		if got["customer_name"] != "Dewi" || got["customer_email"] != email || got["customer_phone"] != "+62••••••789" {
			t.Errorf("%s: name %v, email %v, phone %v", where, got["customer_name"], got["customer_email"], got["customer_phone"])
		}
	}
	first := func(path string) obj {
		t.Helper()
		list := items(h.call("admin", "GET", path, "", 200))
		if len(list) != 1 {
			t.Fatalf("GET %s: %d items, want 1", path, len(list))
		}
		return list[0]
	}

	check("booking list", first("/v1/admin/bookings"))
	check("payment list", first(adminPayments))
	check("payment detail", h.call("admin", "GET", adminPayments+"/"+o.payment, "", 200)["payment"].(obj))

	// The reply of a late-payment review carries the same fields.
	late := h.late(1, "1000.00")
	h.call(late.player, "PATCH", "/v1/me", `{"phone":"+628123456789"}`, 200)
	reviewed := h.call("admin", "POST", adminPayments+"/"+late.payment+"/review", `{"action":"NO_REFUND","note":"ok"}`, 200)
	if reviewed["customer_email"] != late.player+"@example.test" {
		t.Errorf("review: email %v", reviewed["customer_email"])
	}

	// By part of the name or of the email, whatever the case.
	for _, q := range []string{email[:13]} {
		check("search "+q, first("/v1/admin/bookings?q="+url.QueryEscape(q)))
	}
	if got := items(h.call("admin", "GET", "/v1/admin/bookings?q=dew", "", 200)); len(got) != 2 {
		t.Errorf("search dew: %d items, want both players", len(got))
	}
	if got := items(h.call("admin", "GET", "/v1/admin/bookings?q=nobody", "", 200)); len(got) != 0 {
		t.Errorf("search nobody: %d items", len(got))
	}

	// A player does not get these fields.
	mine := h.call(o.player, "GET", "/v1/bookings/"+o.booking, "", 200)
	for _, field := range []string{"customer_name", "customer_email", "customer_phone"} {
		if _, ok := mine[field]; ok {
			t.Errorf("player view has %s", field)
		}
	}

	h.call("admin", "POST", "/v1/admin/bookings/"+o.booking+"/cancel", `{"reason":"r"}`, 200)
	refunded := first("/v1/admin/refunds")
	check("refund list", refunded)
	check("resolve", h.call("admin", "POST", "/v1/admin/refunds/"+refunded["id"].(string)+"/resolve", `{"reference":"TRF-1"}`, 200))
}
