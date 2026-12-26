package payment

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
)

// LLD 03 section 1.2: how a Midtrans status maps to ours.
func TestProviderStatus(t *testing.T) {
	for _, tc := range []struct {
		status, fraud string
		want          Status
	}{
		{"pending", "", Pending},
		{"settlement", "", Paid},
		{"settlement", "accept", Paid},
		{"settlement", "deny", ""},
		{"capture", "accept", Paid},
		{"capture", "challenge", ""},
		{"capture", "", ""},
		{"deny", "", Failed},
		{"failure", "", Failed},
		{"cancel", "", Cancelled},
		{"expire", "", Expired},
		{"refund", "", ""},
		{"partial_refund", "", ""},
		{"chargeback", "", ""},
		{"something new", "", ""},
	} {
		if got := providerStatus(tc.status, tc.fraud); got != tc.want {
			t.Errorf("%s/%s = %q, want %q", tc.status, tc.fraud, got, tc.want)
		}
	}
}

// PAID is terminal; nothing moves backwards; money arriving after a failed
// payment is still recorded.
func TestAllowedMoves(t *testing.T) {
	all := []Status{Pending, Paid, Failed, Cancelled, Expired}
	for _, from := range all {
		for _, to := range append(all, "") {
			want := (from == Pending && to != Pending && to != "") || (to == Paid && from != Paid)
			if got := moves(from, to); got != want {
				t.Errorf("%s -> %q = %v", from, to, got)
			}
		}
	}
}

func TestSignature(t *testing.T) {
	s := Sign("order-1", "200", "154600.00", "key")
	if len(s) != 128 {
		t.Fatalf("signature = %q", s)
	}
	n := Notification{OrderID: "order-1", StatusCode: "200", GrossAmount: "154600.00", SignatureKey: s}
	if !n.signedBy("key") {
		t.Error("own signature refused")
	}
	for name, bad := range map[string]func(n Notification) Notification{
		"amount": func(n Notification) Notification { n.GrossAmount = "1.00"; return n },
		"order":  func(n Notification) Notification { n.OrderID = "order-2"; return n },
		"status": func(n Notification) Notification { n.StatusCode = "201"; return n },
		"empty":  func(n Notification) Notification { n.SignatureKey = ""; return n },
	} {
		if bad(n).signedBy("key") {
			t.Errorf("tampered %s accepted", name)
		}
	}
	if n.signedBy("other") {
		t.Error("wrong key accepted")
	}
}

func TestRupiah(t *testing.T) {
	for in, want := range map[string]int64{"154600.00": 154600, "154600": 154600, "0.00": 0} {
		if got, ok := rupiah(in); !ok || got != want {
			t.Errorf("%q = %d %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "154600.50", "-1.00", "1e5", "abc", "1.0.0", "99999999999999999999"} {
		if got, ok := rupiah(in); ok {
			t.Errorf("%q accepted as %d", in, got)
		}
	}
}

func TestOrderID(t *testing.T) {
	id := uuid.MustParse("01a2a723-de2c-7d13-b5b4-00a45da10f4e")
	if got := orderID(id, 1); got != "LP-01a2a723de2c7d13b5b400a45da10f4e" {
		t.Errorf("first = %s", got)
	}
	if got := orderID(id, 3); got != "LP-01a2a723de2c7d13b5b400a45da10f4e-3" || len(got) > 50 {
		t.Errorf("third = %s", got)
	}
}

// The Midtrans deadline never passes the end of the hold (LLD 03 section 3.2).
func TestExpiry(t *testing.T) {
	created := time.Date(2026, 12, 24, 8, 0, 30, 0, clock.Jakarta)
	hold := created.Add(15 * time.Minute)
	e, ok := expiry(created, hold, created.Add(90*time.Second))
	if !ok || e.StartTime != "2026-12-24 08:00:30 +0700" || e.Minutes != 15 || e.PageMinutes != 13 {
		t.Errorf("expiry = %+v %v", e, ok)
	}
	if _, ok := expiry(created, hold, hold.Add(-59*time.Second)); ok {
		t.Error("under a minute left is not payable")
	}
}
