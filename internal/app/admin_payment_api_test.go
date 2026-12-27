package app

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
)

const adminPayments = "/v1/admin/payments"

// listed returns the ids of an admin payment list, in order, and its total.
func (h *harness) listed(query string) ([]string, int) {
	h.t.Helper()
	out := h.call("admin", "GET", adminPayments+query, "", 200)
	ids := []string{}
	for _, i := range items(out) {
		ids = append(ids, i["id"].(string))
	}
	return ids, int(out["total"].(float64))
}

// threePayments makes, oldest first: a late Midtrans payment that needs
// review, an offline walk-in payment and a pending Midtrans payment.
func (h *harness) threePayments() (late order, offline string, pending order) {
	h.t.Helper()
	late = h.pay(0)
	h.notify(midtransNote(late, "settlement", "1000.00"), 200)
	walkIn := h.call("admin", "POST", "/v1/admin/bookings/walk-in",
		walkInBody(h.courts[1], wib(24, 9), `,"confirm":true`), 201)
	offline = walkIn["payment"].(obj)["id"].(string)
	pending = h.pay(2)
	// Fixed times around midnight in the venue: in UTC the first two are both
	// on the 23rd.
	for id, at := range map[string]string{
		late.payment:    "2026-12-23T23:30:00+07:00",
		offline:         "2026-12-24T00:30:00+07:00",
		pending.payment: "2026-12-25T00:00:00+07:00",
	} {
		h.exec(`UPDATE payments SET created_at=$2 WHERE id=$1`, id, at)
	}
	return late, offline, pending
}

func TestAdminListPayments(t *testing.T) {
	h := newHarness(t)
	if ids, total := h.listed(""); len(ids) != 0 || total != 0 {
		t.Fatalf("empty list = %v, %d", ids, total)
	}
	late, offline, pending := h.threePayments()

	for query, want := range map[string][]string{
		"":                                  {pending.payment, offline, late.payment},
		"?status=PAID":                      {offline, late.payment},
		"?status=PENDING":                   {pending.payment},
		"?status=EXPIRED":                   {},
		"?provider=MIDTRANS":                {pending.payment, late.payment},
		"?provider=OFFLINE":                 {offline},
		"?review_status=NEEDS_REVIEW":       {late.payment},
		"?review_status=NONE":               {pending.payment, offline},
		"?from=2026-12-24":                  {pending.payment, offline},
		"?to=2026-12-23":                    {late.payment},
		"?from=2026-12-24&to=2026-12-24":    {offline},
		"?status=PAID&provider=MIDTRANS":    {late.payment},
		"?from=2026-12-26":                  {},
		"?status=&provider=&review_status=": {pending.payment, offline, late.payment},
	} {
		if ids, total := h.listed(query); !slices.Equal(ids, want) || total != len(want) {
			t.Errorf("%q = %v (total %d), want %v", query, ids, total, want)
		}
	}
	if ids, total := h.listed("?page=2&page_size=1"); !slices.Equal(ids, []string{offline}) || total != 3 {
		t.Errorf("second page = %v, total %d", ids, total)
	}
	if ids, total := h.listed("?page=9"); len(ids) != 0 || total != 3 {
		t.Errorf("page past the end = %v, total %d", ids, total)
	}

	all := items(h.call("admin", "GET", adminPayments, "", 200))
	p, o, l := all[0], all[1], all[2]
	if p["order_id"] != pending.id || p["provider"] != "MIDTRANS" || p["method"] != nil || p["paid_at"] != nil ||
		p["is_late"] != false || p["review_reason"] != nil || p["booking_id"] != pending.booking {
		t.Errorf("pending = %v", p)
	}
	if o["order_id"] != nil || o["provider"] != "OFFLINE" || o["method"] != "cash" || o["paid_at"] == nil {
		t.Errorf("offline = %v", o)
	}
	if l["is_late"] != true || l["review_status"] != "NEEDS_REVIEW" || l["review_reason"] != "AMOUNT_MISMATCH" ||
		l["review_note"] != nil || l["reviewed_by"] != nil || l["reviewed_at"] != nil ||
		l["created_at"] != "2026-12-23T23:30:00+07:00" {
		t.Errorf("late = %v", l)
	}
}

func TestAdminListPaymentsRejectsBadQueries(t *testing.T) {
	h := newHarness(t)
	out := h.call("admin", "GET",
		adminPayments+"?status=paid&provider=STRIPE&review_status=DONE&from=24-12-2026&to=nope", "", 422)
	var fields []string
	for _, e := range out["errors"].([]any) {
		fields = append(fields, e.(obj)["field"].(string))
	}
	slices.Sort(fields)
	if want := []string{"from", "provider", "review_status", "status", "to"}; !slices.Equal(fields, want) {
		t.Errorf("fields = %v, want %v", fields, want)
	}
	h.call("admin", "GET", adminPayments+"?page=0", "", 422)
	h.call("admin", "GET", adminPayments+"?page_size=101", "", 422)
}

func TestAdminGetPayment(t *testing.T) {
	h := newHarness(t)
	late, offline, pending := h.threePayments()

	out := h.call("admin", "GET", adminPayments+"/"+late.payment, "", 200)
	p := out["payment"].(obj)
	if p["id"] != late.payment || p["order_id"] != late.id || p["status"] != "PAID" || p["review_reason"] != "AMOUNT_MISMATCH" {
		t.Errorf("payment = %v", p)
	}
	history := out["history"].([]any)
	if len(history) != 2 {
		t.Fatalf("history = %v", history)
	}
	first, second := history[0].(obj), history[1].(obj)
	if first["from_status"] != nil || first["to_status"] != "PENDING" || first["source"] != "SYSTEM" ||
		first["midtrans_status"] != nil || first["note"] != nil {
		t.Errorf("first = %v", first)
	}
	if second["from_status"] != "PENDING" || second["to_status"] != "PAID" || second["source"] != "WEBHOOK" ||
		second["midtrans_status"] != "settlement" {
		t.Errorf("second = %v", second)
	}

	// Oldest first is by time, not by insertion. History is append-only, so add
	// an entry dated before the others.
	h.exec(`INSERT INTO payment_history (id, payment_id, to_status, source, note, created_at)
		VALUES ($1,$2,'PENDING','SYSTEM','earliest','2020-01-01T00:00:00Z')`, uuid.NewString(), late.payment)
	history = h.call("admin", "GET", adminPayments+"/"+late.payment, "", 200)["history"].([]any)
	if len(history) != 3 || history[0].(obj)["note"] != "earliest" {
		t.Errorf("history with an older entry = %v", history)
	}

	desk := h.call("admin", "GET", adminPayments+"/"+offline, "", 200)
	if desk["payment"].(obj)["provider"] != "OFFLINE" || len(desk["history"].([]any)) != 1 {
		t.Errorf("offline = %v", desk)
	}
	if h.call("admin", "GET", adminPayments+"/"+uuid.NewString(), "", 404)["code"] != "NOT_FOUND" {
		t.Error("an absent payment is not NOT_FOUND")
	}

	// Nothing that would let someone use the payment page, and no raw events.
	for _, path := range []string{adminPayments, adminPayments + "/" + pending.payment, adminPayments + "/" + late.payment} {
		raw, err := json.Marshal(h.call("admin", "GET", path, "", 200))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"tok-", "pay.example.test", "snap", "signature", "payload", "tx-"} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("%s returns %q: %s", path, secret, raw)
			}
		}
	}
}

func TestAdminPaymentsAreForTheVenueAdmin(t *testing.T) {
	h := newHarness(t)
	o := h.pay(0)
	for _, path := range []string{adminPayments, adminPayments + "/" + o.payment} {
		h.call("", "GET", path, "", 401)
		h.call(o.player, "GET", path, "", 403)
	}
	h.ids["elsewhere"] = auth.Identity{UserID: uuid.New(), VenueID: uuid.New(), Role: auth.RoleAdmin, Status: auth.StatusActive}
	if out := h.call("elsewhere", "GET", adminPayments, "", 200); out["total"] != 0.0 || len(items(out)) != 0 {
		t.Errorf("another venue sees %v", out)
	}
	h.call("elsewhere", "GET", adminPayments+"/"+o.payment, "", 404)
}
