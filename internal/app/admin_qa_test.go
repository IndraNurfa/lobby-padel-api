package app

// Adversarial tests of the M9 admin features (LLD 04 section 2.5, LLD 02
// section 5, LLD 05): who may call, what another venue's admin may see, the
// contract at the edges, hostile input, and the money figures agreeing.

import (
	"context"
	"encoding/csv"
	"fmt"
	"math"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
)

// adminRoutes is every /v1/admin route the router really serves, so that a new
// one cannot be left out of the sweeps.
func (h *harness) adminRoutes() (out [][2]string) {
	h.t.Helper()
	for _, r := range h.a.Router.Routes() {
		if strings.HasPrefix(r.Path, "/v1/admin/") {
			out = append(out, [2]string{r.Method, r.Path})
		}
	}
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[1]+a[0], b[1]+b[0]) })
	if len(out) < 38 {
		h.t.Fatalf("only %d admin routes found", len(out))
	}
	return out
}

// request is one request with a raw Authorization header.
func (h *harness) request(authorization, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.a.Router.ServeHTTP(rec, req)
	return rec
}

// digest is a fingerprint of everything an admin route can change.
func (h *harness) digest() string {
	h.t.Helper()
	var out []string
	for _, table := range []string{"venues", "venue_hours", "court_types", "courts", "court_blocks", "court_claims",
		"bookings", "booking_history", "payments", "payment_history", "refunds", "ledger_entries", "audit_log"} {
		out = append(out, table+":"+h.scalar(`SELECT count(*)::text || '/' ||
			md5(coalesce(string_agg(x::text, ',' ORDER BY x::text), '')) FROM `+table+` x`))
	}
	out = append(out, "users:"+h.scalar(`SELECT md5(string_agg(id::text || status || role, ',' ORDER BY id)) FROM users`))
	return strings.Join(out, "\n")
}

// adminData is one of each thing an admin route can name, in the harness venue.
type adminData struct {
	courtType, court, block, walkIn, player string
	paid, late                              order
	pendingRefund, doneRefund               string
}

func (h *harness) adminData() (d adminData) {
	h.t.Helper()
	d.courtType = h.call("admin", "POST", "/v1/admin/court-types", `{"name":"SecretType","hourly_price":123000}`, 201)["id"].(string)
	d.court = h.courts[0]
	d.block = h.call("admin", "POST", "/v1/admin/courts/"+d.court+"/blocks",
		`{"starts_at":"2026-12-28T10:00:00+07:00","ends_at":"2026-12-28T11:00:00+07:00","reason":"SecretBlock"}`, 201)["id"].(string)
	d.walkIn = h.call("admin", "POST", "/v1/admin/bookings/walk-in",
		walkInBody(h.courts[1], wib(27, 15), `,"confirm":true`), 201)["id"].(string)
	d.paid = h.qaPaid(0, 8)

	refund := func(o order) string {
		h.call("admin", "POST", adminCancelPath(o), qaReason, 200)
		return h.scalar(`SELECT id::text FROM refunds WHERE booking_id=$1`, o.booking)
	}
	d.pendingRefund = refund(h.qaPaid(0, 9))
	d.doneRefund = refund(h.qaPaid(0, 10))
	h.call("admin", "POST", "/v1/admin/refunds/"+d.doneRefund+"/resolve", `{"reference":"SecretRef"}`, 200)
	d.late = h.qaPay(0, 11)
	h.notify(midtransNote(d.late, "settlement", "1234.00"), 200)
	d.player = h.scalar(`SELECT user_id::text FROM bookings WHERE id=$1`, d.paid.booking)
	return d
}

// secondVenue adds an empty venue with its own admin, who calls as "b".
func (h *harness) secondVenue() (venue, admin uuid.UUID) {
	h.t.Helper()
	venue, admin = uuid.New(), uuid.New()
	h.exec(`INSERT INTO venues (id, name, created_at) VALUES ($1,'Venue B', now() + interval '1 day')`, venue)
	h.exec(`INSERT INTO users (id, venue_id, email, full_name, password_hash, role, status)
		VALUES ($1,$2,'venue-b@example.test','Admin B','x','ADMIN','ACTIVE')`, admin, venue)
	h.ids["b"] = auth.Identity{UserID: admin, VenueID: venue, Role: auth.RoleAdmin, Status: auth.StatusActive}
	return venue, admin
}

// fill puts a value in every parameter of a route.
func fill(route, id string) string {
	return strings.NewReplacer(":id", id, ":day_type", "WEEKDAY").Replace(route)
}

// ---- who may call ----

func TestQAAdminRoutesRefuseEveryoneElse(t *testing.T) {
	h := newHarness(t)
	d := h.adminData()
	as := func(name, role, status string) {
		h.ids[name] = auth.Identity{UserID: uuid.New(), VenueID: h.venue, Role: role, Status: status}
	}
	as("unverified player", auth.RolePlayer, "PENDING_VERIFICATION")
	as("unverified admin", auth.RoleAdmin, "PENDING_VERIFICATION")
	as("suspended player", auth.RolePlayer, "SUSPENDED")
	as("suspended admin", auth.RoleAdmin, "SUSPENDED")
	as("no role", "", auth.StatusActive)

	before := h.digest()
	ids := []string{d.paid.booking, d.late.payment, d.pendingRefund, d.doneRefund, d.court, d.courtType, d.block,
		d.player, h.admin.String()}
	for _, r := range h.adminRoutes() {
		targets := []string{fill(r[1], ids[0])}
		if strings.Contains(r[1], ":id") {
			targets = targets[:0]
			for _, id := range ids {
				targets = append(targets, fill(r[1], id))
			}
		}
		for _, path := range targets {
			for _, header := range []string{"", "Bearer ", "Bearer nope", "Basic YWRtaW46YWRtaW4=", "admin-is-not-a-token"} {
				if rec := h.request(header, r[0], path, "{}"); rec.Code != 401 {
					t.Errorf("%q %s %s = %d, want 401", header, r[0], path, rec.Code)
				}
			}
			for _, who := range []string{"player", d.paid.player, "unverified player", "unverified admin",
				"suspended player", "suspended admin", "no role"} {
				rec := h.request("Bearer "+who, r[0], path, "{}")
				if rec.Code != 403 || !strings.Contains(rec.Header().Get("Content-Type"), "problem+json") {
					t.Errorf("%s: %s %s = %d, want a 403 problem", who, r[0], path, rec.Code)
				}
			}
		}
	}
	// Spellings the router might tidy up must not get round the guard.
	for _, path := range []string{"/v1/admin/users/", "/v1/Admin/users", "/V1/ADMIN/USERS", "//v1/admin/users",
		"/v1//admin/users", "/v1/bookings/../admin/users", "/v1/%61dmin/users", "/v1/admin%2Fusers"} {
		rec := h.request("", "GET", path, "")
		if rec.Code < 300 {
			t.Errorf("anonymous GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	for _, method := range []string{"HEAD", "OPTIONS", "TRACE"} {
		if rec := h.request("", method, "/v1/admin/users", ""); rec.Code < 300 && rec.Body.Len() > 0 {
			t.Errorf("anonymous %s = %d: %s", method, rec.Code, rec.Body.String())
		}
	}
	if after := h.digest(); after != before {
		t.Errorf("refused calls changed data:\n%s\n---\n%s", before, after)
	}
}

// The same with real accounts and sessions of the identity module.
func TestQAAdminRoutesRefuseRealAccountsThatLostTheirRight(t *testing.T) {
	h := newAdminUsers(t)
	// Registering moves the clock past the token lifetime: everyone logs in after.
	suspendedPlayer := h.player("sus@example.test")
	h.admin = h.login("admin@example.test", goodPassword, 200)
	h.dewi = h.login("dewi@example.test", goodPassword, 200)
	h.budi = h.login("budi@example.test", goodPassword, 200)
	admin := func(email string) pair {
		if _, err := h.a.Identity.CreateAdmin(t.Context(), h.venue, email, "Extra", goodPassword); err != nil {
			t.Fatal(err)
		}
		return h.login(email, goodPassword, 200)
	}
	pending, suspended := admin("pending@example.test"), admin("gone@example.test")
	demoted, revoked := admin("demoted@example.test"), admin("revoked@example.test")
	routes := h.adminRoutes()
	for _, p := range []pair{pending, suspended, demoted, revoked} {
		h.do("GET", "/v1/admin/users", p.Access, 200, nil, nil)
	}
	h.exec(`UPDATE users SET status='PENDING_VERIFICATION', email_verified_at=NULL WHERE email='pending@example.test'`)
	h.exec(`UPDATE users SET status='SUSPENDED', suspended_at=now(), suspended_reason='x' WHERE email='gone@example.test'`)
	h.exec(`UPDATE users SET role='PLAYER', venue_id=NULL WHERE email='demoted@example.test'`)
	h.do("POST", "/v1/admin/users/"+revoked.User.ID+"/revoke-sessions", h.admin.Access, 204, nil, nil)
	h.do("POST", "/v1/admin/users/"+suspendedPlayer.User.ID+"/suspend", h.admin.Access, 200,
		map[string]any{"reason": "qa"}, nil)

	for _, c := range []struct {
		who   string
		token string
		want  []int
	}{
		{"anonymous", "", []int{401}},
		{"player", h.dewi.Access, []int{403}},
		{"unverified player", h.budi.Access, []int{403}},
		{"unverified admin", pending.Access, []int{403}},
		{"suspended admin", suspended.Access, []int{401, 403}},
		{"demoted admin", demoted.Access, []int{403}},
		{"revoked admin", revoked.Access, []int{401}},
		{"suspended player", suspendedPlayer.Access, []int{401, 403}},
		{"refresh token as access token", h.admin.Refresh, []int{401}},
	} {
		header := ""
		if c.token != "" {
			header = "Bearer " + c.token
		}
		for _, r := range routes {
			path := fill(r[1], h.dewi.User.ID)
			if rec := h.request(header, r[0], path, "{}"); !slices.Contains(c.want, rec.Code) {
				t.Errorf("%s: %s %s = %d, want %v: %s", c.who, r[0], path, rec.Code, c.want, rec.Body.String())
			}
		}
	}
	h.me(h.dewi.Access, 200) // none of the above reached the revoke route
}

// ---- another venue ----

func TestQAOtherVenueAdminCannotTouchByID(t *testing.T) {
	h := newHarness(t)
	d := h.adminData()
	h.secondVenue()
	block := `{"starts_at":"2026-12-29T10:00:00+07:00","ends_at":"2026-12-29T11:00:00+07:00","reason":"b"}`
	admin := h.admin.String()
	calls := map[string][]struct{ id, body string }{
		"GET /v1/admin/bookings/:id":               {{d.paid.booking, ""}, {d.walkIn, ""}},
		"POST /v1/admin/bookings/:id/cancel":       {{d.paid.booking, qaReason}, {d.walkIn, qaReason}},
		"GET /v1/admin/payments/:id":               {{d.paid.payment, ""}, {d.late.payment, ""}},
		"POST /v1/admin/payments/:id/review":       {{d.late.payment, qaOwed}, {d.late.payment, qaNone}},
		"POST /v1/admin/refunds/:id/resolve":       {{d.pendingRefund, qaRef}, {d.doneRefund, qaRef}},
		"POST /v1/admin/refunds/:id/reverse":       {{d.doneRefund, qaReason}, {d.pendingRefund, qaReason}},
		"PATCH /v1/admin/court-types/:id":          {{d.courtType, `{"hourly_price":1}`}},
		"PATCH /v1/admin/courts/:id":               {{d.court, `{"is_active":false}`}},
		"GET /v1/admin/courts/:id/blocks":          {{d.court, ""}},
		"POST /v1/admin/courts/:id/blocks":         {{d.court, block}},
		"DELETE /v1/admin/blocks/:id":              {{d.block, ""}},
		"GET /v1/admin/users/:id":                  {{admin, ""}},
		"POST /v1/admin/users/:id/suspend":         {{admin, qaReason}},
		"POST /v1/admin/users/:id/reactivate":      {{admin, ""}},
		"POST /v1/admin/users/:id/revoke-sessions": {{admin, ""}},
	}
	before := h.digest()
	for _, r := range h.adminRoutes() {
		if !strings.Contains(r[1], ":id") {
			continue
		}
		key := r[0] + " " + r[1]
		if len(calls[key]) == 0 {
			t.Errorf("%s has no cross-venue case", key)
		}
		for _, c := range calls[key] {
			rec := h.request("Bearer b", r[0], fill(r[1], c.id), c.body)
			if rec.Code != 404 {
				t.Errorf("venue B: %s with %s = %d, want 404: %s", key, c.id, rec.Code, rec.Body.String())
			}
		}
	}
	// Ids of venue A inside a body.
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/v1/admin/courts", `{"name":"B1","court_type_id":"` + d.courtType + `"}`},
		{"POST", "/v1/admin/bookings/walk-in", walkInBody(d.court, wib(27, 18), `,"confirm":true`)},
	} {
		if rec := h.request("Bearer b", c.method, c.path, c.body); rec.Code != 404 && rec.Code != 422 {
			t.Errorf("venue B: %s %s = %d: %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	if after := h.digest(); after != before {
		t.Errorf("venue B changed data:\n%s\n---\n%s", before, after)
	}

	// Venue B's own opening hours and settings must leave venue A's alone.
	hours := `SELECT string_agg(day_type || open_time::text || close_time::text, ',' ORDER BY day_type) FROM venue_hours WHERE venue_id=$1`
	was := h.scalar(hours, h.venue)
	h.call("b", "PUT", "/v1/admin/venue/hours/WEEKDAY", `{"open":"01:00","close":"02:00"}`, 200)
	if now := h.scalar(hours, h.venue); now != was {
		t.Errorf("venue A hours: %s -> %s", was, now)
	}
	h.call("b", "PATCH", "/v1/admin/venue", `{"max_advance_days":1}`, 404)
}

// Every admin list and report, called by the admin of a venue with no data.
func TestQAOtherVenueAdminSeesNothingInLists(t *testing.T) {
	h := newHarness(t)
	d := h.adminData()
	_, adminB := h.secondVenue()

	secrets := []string{d.courtType, d.court, d.block, d.walkIn, d.paid.booking, d.paid.payment, d.late.payment,
		d.pendingRefund, d.doneRefund, h.admin.String(), h.venue.String(), "SecretType", "SecretBlock", "SecretRef", "Budi"}
	leaks := func(path, body string) {
		t.Helper()
		for _, s := range secrets {
			if strings.Contains(body, s) {
				t.Errorf("venue B reads %q of venue A at %s", s, path)
				return
			}
		}
	}
	for _, path := range []string{
		"/v1/admin/bookings", "/v1/admin/bookings?court_id=" + d.court, "/v1/admin/bookings?user_id=" + d.player,
		"/v1/admin/bookings?q=Budi", "/v1/admin/bookings?payment_status=PAID",
		"/v1/admin/payments", "/v1/admin/payments?review_status=NEEDS_REVIEW",
		"/v1/admin/refunds", "/v1/admin/refunds?status=REFUNDED", "/v1/admin/courts", "/v1/admin/court-types",
		"/v1/admin/ledger", "/v1/admin/audit-log", "/v1/admin/audit-log?actor_id=" + h.admin.String(),
	} {
		out := h.call("b", "GET", path, "", 200)
		if len(items(out)) != 0 || out["total"] != 0.0 {
			t.Errorf("venue B: %s = %v", path, out)
		}
	}
	leaks("ledger export", h.qaBody("b", "/v1/admin/ledger/export.csv"))
	if got := h.call("b", "GET", "/v1/admin/ledger/summary", "", 200); got["cash_in"] != 0.0 ||
		got["refunds_paid"] != 0.0 || got["net_cash"] != 0.0 || got["outstanding_refunds"] != 0.0 || len(rows(got)) != 0 {
		t.Errorf("venue B ledger summary = %v", got)
	}
	got := h.call("b", "GET", apiPath+"summary?from=2026-12-01&to=2026-12-31", "", 200)
	for k, v := range got {
		if n, ok := v.(float64); ok && n != 0 {
			t.Errorf("venue B analytics summary %s = %v", k, n)
		}
	}
	for _, name := range []string{"bookings", "revenue", "utilization", "cancellations", "peak-hours"} {
		path := apiPath + name + "?from=2026-12-01&to=2026-12-31"
		leaks(path, h.qaBody("b", path))
		for _, r := range rows(h.call("b", "GET", path, "", 200)) {
			for k, v := range r {
				if n, ok := v.(float64); ok && n != 0 {
					t.Errorf("venue B analytics %s %s = %v", name, k, n)
				}
			}
		}
	}
	// Players belong to no venue; the admins of venue A must stay hidden.
	users := items(h.call("b", "GET", "/v1/admin/users?page_size=100", "", 200))
	for _, u := range users {
		if u["role"] == "ADMIN" && u["id"] != adminB.String() {
			t.Errorf("venue B sees admin %v", u["email"])
		}
	}
	if out := h.call("b", "GET", "/v1/admin/users?q=admin@example.test", "", 200); out["total"] != 0.0 {
		t.Errorf("venue B finds the admin of A: %v", out)
	}
	// System events have no venue by design (one venue, LLD 02): only logged.
	t.Logf("system events visible to venue B: %v", h.call("b", "GET", "/v1/admin/system-events", "", 200)["total"])
}

// PATCH /v1/admin/venue refuses the admin of another venue; reading must too.
func TestQAOtherVenueAdminCannotReadVenueSettings(t *testing.T) {
	h := newHarness(t)
	h.secondVenue()
	h.call("admin", "PATCH", "/v1/admin/venue", `{"max_unpaid_holds":7}`, 200)
	rec := h.request("Bearer b", "GET", "/v1/admin/venue", "")
	body := rec.Body.String()
	if rec.Code == 200 && !strings.Contains(body, `"Venue B"`) {
		t.Errorf("venue B admin reads the settings of another venue: %s", body)
	}
}

// ---- the contract at the edges ----

var qaPaged = []string{"/v1/admin/bookings", "/v1/admin/payments", "/v1/admin/refunds", "/v1/admin/court-types",
	"/v1/admin/courts", "/v1/admin/courts/{court}/blocks", "/v1/admin/users", "/v1/admin/audit-log",
	"/v1/admin/system-events", "/v1/admin/ledger"}

func (h *harness) qaPagination() {
	h.t.Helper()
	for _, path := range qaPaged {
		path = strings.ReplaceAll(path, "{court}", h.courts[0])
		all := h.call("admin", "GET", path, "", 200)
		if all["page"] != 1.0 || all["page_size"] != 20.0 {
			h.t.Errorf("%s defaults = %v/%v", path, all["page"], all["page_size"])
		}
		if _, ok := all["items"].([]any); !ok {
			h.t.Errorf("%s items = %v, want an array", path, all["items"])
		}
		far := h.call("admin", "GET", path+"?page=1000000&page_size=100", "", 200)
		if len(items(far)) != 0 || far["total"] != all["total"] {
			h.t.Errorf("%s far page: %d items, total %v want %v", path, len(items(far)), far["total"], all["total"])
		}
		one := h.call("admin", "GET", path+"?page_size=1", "", 200)
		if len(items(one)) > 1 || one["total"] != all["total"] {
			h.t.Errorf("%s page_size=1: %v", path, one)
		}
		for _, q := range []string{"page=0", "page=-1", "page=1000001", "page=9223372036854775807",
			"page_size=0", "page_size=-1", "page_size=101", "page_size=2147483648"} {
			h.call("admin", "GET", path+"?"+q, "", 422)
		}
		for _, q := range []string{"page=99999999999999999999", "page=abc", "page=1.5", "page_size=1e2"} {
			h.call("admin", "GET", path+"?"+q, "", 400)
		}
	}
}

func (h *harness) qaEveryGet() {
	h.t.Helper()
	for _, path := range qaPaged {
		h.call("admin", "GET", strings.ReplaceAll(path, "{court}", h.courts[0]), "", 200)
	}
	for _, path := range []string{"/v1/admin/venue", "/v1/admin/ledger/summary",
		"/v1/admin/ledger/summary?group_by=method", "/v1/admin/ledger/export.csv",
		"/v1/admin/users/" + h.admin.String()} {
		if strings.HasSuffix(path, ".csv") {
			if rec := h.request("Bearer admin", "GET", path, ""); rec.Code != 200 ||
				!strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
				h.t.Errorf("%s = %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
			}
			continue
		}
		h.call("admin", "GET", path, "", 200)
	}
	for _, name := range []string{"summary", "bookings", "revenue", "utilization", "cancellations", "peak-hours"} {
		for _, q := range []string{"", "?granularity=week", "?granularity=month",
			"?from=2024-01-01&to=2024-12-31", "?from=0001-01-01&to=0001-01-02", "?from=9999-12-30&to=9999-12-31"} {
			h.call("admin", "GET", apiPath+name+q, "", 200)
		}
	}
}

func TestQAAdminGetsOnEmptyData(t *testing.T) {
	h := newHarness(t)
	h.qaEveryGet()
	h.qaPagination()
	// A venue with no courts and no opening hours.
	h.secondVenue()
	h.ids["admin"] = h.ids["b"]
	h.admin = h.ids["b"].UserID
	for _, path := range []string{"/v1/admin/courts", "/v1/admin/court-types", "/v1/admin/bookings",
		"/v1/admin/ledger/summary", apiPath + "summary", apiPath + "utilization", apiPath + "peak-hours"} {
		h.call("admin", "GET", path, "", 200)
	}
}

func TestQAAdminGetsWithData(t *testing.T) {
	h := newHarness(t)
	d := h.adminData()
	h.qaEveryGet()
	h.qaPagination()
	for _, path := range []string{"/v1/admin/bookings/" + d.paid.booking, "/v1/admin/bookings/" + d.walkIn,
		"/v1/admin/payments/" + d.paid.payment, "/v1/admin/payments/" + d.late.payment,
		"/v1/admin/users/" + d.player, "/v1/admin/courts/" + d.court + "/blocks"} {
		h.call("admin", "GET", path, "", 200)
	}
}

// ---- hostile input ----

var qaHostile = []string{"\x00", "a\x00b", "\xff\xfe", "\xed\xa0\x80", "' OR 1=1 --", `"; DROP TABLE users; --`,
	"%", "_", `\`, "${jndi:x}", "?", "@venue", ":from", "0", "-1", "99999999999999999999", "NaN", "infinity",
	"today", "epoch", "0000-00-00", "0000-01-01", "0000-12-31", "0001-01-01", "9999-12-31", "10000-01-01",
	"-0001-01-01", "+2026-01-01", "2026-02-30", "2026-13-01", "2026-12-24T00:00:00Z", " 2026-12-24 ",
	"\t\r\n", "🎾", "ＡＤＭＩＮ", strings.Repeat("a", 10000), strings.Repeat("%", 300), "null", "[]", "{}", "a,b"}

// qaFilters lists the query parameters of every admin GET, from the contract.
func qaFilters(t *testing.T) map[string][]string {
	t.Helper()
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for path, item := range spec.Paths.Map() {
		if !strings.HasPrefix(path, "/v1/admin/") || item.Get == nil {
			continue
		}
		for _, p := range item.Get.Parameters {
			if p.Value.In == "query" {
				out[path] = append(out[path], p.Value.Name)
			}
		}
	}
	return out
}

func TestQAHostileFiltersNeverFail(t *testing.T) {
	h := newHarness(t)
	h.adminData()
	sent := 0
	try := func(path string) {
		if sent++; sent%200 == 0 {
			h.clk.Advance(time.Minute) // a new window of the general API limit
		}
		rec := h.request("Bearer admin", "GET", path, "")
		if rec.Code != 200 && rec.Code != 400 && rec.Code != 422 && rec.Code != 404 {
			shown := path
			if len(shown) > 160 {
				shown = shown[:160] + "..."
			}
			t.Errorf("GET %s = %d: %s", shown, rec.Code, rec.Body.String())
		}
	}
	for path, params := range qaFilters(t) {
		path = strings.ReplaceAll(path, "{id}", h.courts[0])
		for _, p := range params {
			for _, v := range qaHostile {
				try(path + "?" + p + "=" + url.QueryEscape(v))
			}
			try(path + "?" + p + "=a&" + p + "=%00")
			try(path + "?" + p + "[]=1")
			try(path + "?" + p + "=%zz")
		}
		// Extreme values together, where one filter depends on another.
		for _, v := range []string{"0001-01-01", "9999-12-31", "0000-01-01"} {
			try(path + "?from=" + v + "&to=" + v)
		}
	}
	for _, path := range []string{"/v1/admin/bookings/", "/v1/admin/payments/", "/v1/admin/users/"} {
		for _, id := range []string{"nope", "%00", "%ff", "00000000-0000-0000-0000-000000000000",
			"urn:uuid:00000000-0000-0000-0000-000000000000", "'%3B--", strings.Repeat("a", 5000)} {
			try(path + id)
		}
	}
	t.Logf("%d hostile requests", sent)
}

// A NUL character in the text of an admin action is the caller's mistake.
func TestQAHostileBodiesNeverFail(t *testing.T) {
	h := newHarness(t)
	d := h.adminData()
	refund := func(id, action string) string { return "/v1/admin/refunds/" + id + "/" + action }
	nul := `"a\u0000b"`
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/v1/admin/court-types", `{"name":` + nul + `,"hourly_price":1}`},
		{"PATCH", "/v1/admin/court-types/" + d.courtType, `{"name":` + nul + `}`},
		{"POST", "/v1/admin/courts", `{"name":` + nul + `,"court_type_id":"` + d.courtType + `"}`},
		{"PATCH", "/v1/admin/courts/" + d.court, `{"name":` + nul + `}`},
		{"POST", "/v1/admin/courts/" + d.court + "/blocks",
			`{"starts_at":"2026-12-29T10:00:00+07:00","ends_at":"2026-12-29T11:00:00+07:00","reason":` + nul + `}`},
		{"POST", "/v1/admin/bookings/walk-in", strings.Replace(walkInBody(h.courts[2], wib(27, 18), `,"confirm":true`),
			"Budi", `a\u0000b`, 1)},
		{"POST", adminCancelPath(d.paid), `{"reason":` + nul + `}`},
		{"POST", reviewPath(d.late), `{"action":"NO_REFUND","note":` + nul + `}`},
		{"POST", refund(d.pendingRefund, "resolve"), `{"reference":` + nul + `}`},
		{"POST", refund(d.pendingRefund, "resolve"), `{"reference":"ok","note":` + nul + `}`},
		{"POST", refund(d.doneRefund, "reverse"), `{"reason":` + nul + `}`},
		{"POST", "/v1/admin/users/" + d.player + "/suspend", `{"reason":` + nul + `}`},
	} {
		rec := h.request("Bearer admin", c.method, c.path, c.body)
		// Every target exists and could take the action, so only the text is wrong.
		if rec.Code != 400 && rec.Code != 422 {
			t.Errorf("%s %s with a NUL character = %d, want 400 or 422: %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	h.reversibleMoney()
}

// ---- the figures agree ----

// reversibleMoney is the money invariant when payouts may have been reversed:
// money() of M8 counts REFUND_PAID entries and knows no reversal.
func (h *harness) reversibleMoney() {
	h.t.Helper()
	h.invariant()
	if l, p, err := refund.CheckInvariant(context.Background(), h.a.store); err != nil || l != p {
		h.t.Errorf("CheckInvariant = %d, %d, %v", l, p, err)
	}
	if got := h.count(`refunds r WHERE
		(SELECT coalesce(sum(refund_liability_delta),0) FROM ledger_entries l WHERE l.refund_id=r.id)
			<> CASE WHEN r.status='REFUND_PENDING' THEN r.amount ELSE 0 END
		OR (SELECT coalesce(sum(cash_delta),0) FROM ledger_entries l WHERE l.refund_id=r.id)
			<> CASE WHEN r.status='REFUNDED' THEN -r.amount ELSE 0 END`); got != "0" {
		h.t.Errorf("refunds whose ledger rows do not match their status: %s", got)
	}
}

func num(o obj, k string) int64 {
	f, _ := o[k].(float64)
	return int64(math.Round(f))
}

func total(o obj, k string) (n int64) {
	for _, r := range rows(o) {
		n += num(r, k)
	}
	return n
}

// agree checks the dashboard against the ledger endpoints for one range and
// returns received, refunded and net.
func (h *harness) agree(from, to string) [3]int64 {
	h.t.Helper()
	h.clk.Advance(time.Minute) // a new window of the general API limit
	q := "?from=" + from + "&to=" + to
	get := func(path string) obj { return h.call("admin", "GET", path, "", 200) }
	sum := get(apiPath + "summary" + q)
	led := get("/v1/admin/ledger/summary" + q)
	money := [3]int64{num(sum, "cash_received"), num(sum, "cash_refunded"), num(sum, "net_cash")}
	want := func(label string, got, want [3]int64) {
		h.t.Helper()
		if got != want {
			h.t.Errorf("%s..%s %s = %v, want %v (received, refunded, net)", from, to, label, got, want)
		}
	}
	want("ledger summary", [3]int64{num(led, "cash_in"), num(led, "refunds_paid"), num(led, "net_cash")}, money)
	want("ledger summary rows", [3]int64{total(led, "cash_in"), total(led, "refunds_paid"), total(led, "net_cash")}, money)
	byMethod := get("/v1/admin/ledger/summary" + q + "&group_by=method")
	want("ledger summary by method", [3]int64{total(byMethod, "cash_in"), total(byMethod, "refunds_paid"), total(byMethod, "net_cash")}, money)
	if money[2] != money[0]-money[1] {
		h.t.Errorf("%s..%s net is not received minus refunded: %v", from, to, money)
	}
	for _, g := range []string{"day", "week", "month"} {
		rev := get(apiPath + "revenue" + q + "&granularity=" + g)
		want("revenue by "+g, [3]int64{total(rev, "received"), total(rev, "refunded"), total(rev, "net")}, money)
		b := get(apiPath + "bookings" + q + "&granularity=" + g)
		if total(b, "confirmed") != num(sum, "bookings_confirmed") || total(b, "cancelled") != num(sum, "bookings_cancelled") {
			h.t.Errorf("%s..%s bookings by %s = %d/%d, summary %v/%v", from, to, g, total(b, "confirmed"),
				total(b, "cancelled"), sum["bookings_confirmed"], sum["bookings_cancelled"])
		}
		u := get(apiPath + "utilization" + q + "&granularity=" + g)
		if total(u, "booked_hours") != num(sum, "hours_booked") {
			h.t.Errorf("%s..%s utilization by %s hours = %d, summary %v", from, to, g, total(u, "booked_hours"), sum["hours_booked"])
		}
		c := get(apiPath + "cancellations" + q + "&granularity=" + g)
		for part, key := range map[string]string{"cancelled": "cancellation_rate", "expired": "expiry_rate"} {
			r := 0.0
			if n := total(c, "created"); n > 0 {
				r = float64(total(c, part)) / float64(n)
			}
			if math.Abs(r-sum[key].(float64)) > 1e-9 {
				h.t.Errorf("%s..%s %s by %s = %v, summary %v", from, to, key, g, r, sum[key])
			}
		}
		avail := total(u, "available_hours")
		if avail > 0 && math.Abs(float64(total(u, "booked_hours"))/float64(avail)-sum["utilization_rate"].(float64)) > 1e-9 {
			h.t.Errorf("%s..%s utilization_rate by %s", from, to, g)
		}
	}
	if p := get(apiPath + "peak-hours" + q); total(p, "bookings") != num(sum, "bookings_confirmed") {
		h.t.Errorf("%s..%s peak hours = %d, summary %v", from, to, total(p, "bookings"), sum["bookings_confirmed"])
	}
	// Day by day, the two sources give the same rows.
	daily := map[string][2]int64{}
	for _, r := range rows(led) {
		daily[r["key"].(string)] = [2]int64{num(r, "cash_in"), num(r, "refunds_paid")}
	}
	for _, r := range rows(get(apiPath + "revenue" + q)) {
		day := r["period"].(string)
		if got := [2]int64{num(r, "received"), num(r, "refunded")}; got != daily[day] {
			h.t.Errorf("revenue of %s = %v, ledger %v", day, got, daily[day])
		}
	}
	// The entries themselves, listed and exported.
	var listed, exported int64
	for _, e := range items(get("/v1/admin/ledger" + q + "&page_size=100")) {
		listed += num(e, "cash_delta")
	}
	lines, err := csv.NewReader(strings.NewReader(h.qaBody("admin", "/v1/admin/ledger/export.csv"+q))).ReadAll()
	if err != nil {
		h.t.Fatal(err)
	}
	col := slices.Index(lines[0], "cash_delta")
	for _, l := range lines[1:] {
		n, err := strconv.ParseInt(l[col], 10, 64)
		if err != nil {
			h.t.Fatal(err)
		}
		exported += n
	}
	if listed != money[2] || exported != money[2] {
		h.t.Errorf("%s..%s entries net: listed %d, exported %d, summary %d", from, to, listed, exported, money[2])
	}
	return money
}

func TestQAFiguresAgreeThroughResolveAndReverse(t *testing.T) {
	h := newHarness(t)
	const d24, d25, d26, d27 = "2026-12-24", "2026-12-25", "2026-12-26", "2026-12-27"
	ranges := [][2]string{{d24, d24}, {d25, d25}, {d26, d26}, {d27, d27}, {d24, d26}, {d25, d26}, {d24, d27},
		{"2026-12-01", "2027-01-31"}}
	check := func(stage string) {
		t.Helper()
		t.Log(stage)
		for _, r := range ranges {
			h.agree(r[0], r[1])
		}
		h.reversibleMoney()
		owed := h.scalar(`SELECT coalesce(sum(amount),0)::text FROM refunds WHERE status='REFUND_PENDING'`)
		got := h.call("admin", "GET", "/v1/admin/ledger/summary", "", 200)
		if fmt.Sprint(num(got, "outstanding_refunds")) != owed {
			t.Errorf("%s: outstanding = %v, pending refunds %s", stage, got["outstanding_refunds"], owed)
		}
	}
	nextDay := func(day int) { h.clk.Advance(wib(day, 0).Sub(h.clk.Now())) } // exactly local midnight

	// Thursday 24: two online payments, a walk-in, a late payment, two cancellations.
	a, b := h.qaPaid(0, 8), h.qaPaid(0, 9)
	h.qaPaid(0, 10)
	h.call("admin", "POST", "/v1/admin/bookings/walk-in", walkInBody(h.courts[1], wib(27, 15), `,"confirm":true`), 201)
	late := h.qaPay(2, 8)
	h.notify(midtransNote(late, "settlement", "1234.00"), 200)
	for _, o := range []order{a, b} {
		h.call("admin", "POST", adminCancelPath(o), qaReason, 200)
	}
	refundOf := func(o order) string { return h.scalar(`SELECT id::text FROM refunds WHERE payment_id=$1`, o.payment) }
	h.call("admin", "POST", reviewPath(late), qaOwed, 200)
	ids := []string{refundOf(a), refundOf(b), refundOf(late)}
	check("refunds pending")
	start := h.agree(d24, d27)

	resolve := func(id string) { h.call("admin", "POST", "/v1/admin/refunds/"+id+"/resolve", qaRef, 200) }
	reverse := func(id string) { h.call("admin", "POST", "/v1/admin/refunds/"+id+"/reverse", qaReason, 200) }

	nextDay(25)
	for _, id := range ids {
		resolve(id)
	}
	check("resolved on the 25th")
	resolved := h.agree(d24, d27)

	nextDay(26)
	for _, id := range ids {
		reverse(id)
	}
	check("reversed on the 26th")
	if got := h.agree(d24, d27); got != start {
		t.Errorf("after reversing everything = %v, want %v", got, start)
	}
	// The correction lowers the refunded side on its own date.
	paidOut := resolved[1] - start[1]
	if got := h.agree(d25, d25); got != [3]int64{0, paidOut, -paidOut} {
		t.Errorf("the 25th = %v, want %d refunded", got, paidOut)
	}
	if got := h.agree(d26, d26); got != [3]int64{0, -paidOut, paidOut} {
		t.Errorf("the 26th = %v, want %d taken back", got, paidOut)
	}

	nextDay(27)
	for _, id := range ids {
		resolve(id)
	}
	check("paid again on the 27th")
	if got := h.agree(d24, d27); got != resolved {
		t.Errorf("after paying again = %v, want %v", got, resolved)
	}
	// Twice more, on the same day.
	reverse(ids[0])
	resolve(ids[0])
	reverse(ids[0])
	check("toggled")
}

// A settlement one second before and one at local midnight fall on two days in
// both sources.
func TestQAFiguresAgreeAroundMidnight(t *testing.T) {
	h := newHarness(t)
	a, b := h.qaPay(0, 8), h.qaPay(0, 9)
	h.clk.Advance(wib(25, 0).Add(-time.Second).Sub(h.clk.Now()))
	h.notify(midtransNote(a, "settlement", a.amount), 200)
	h.clk.Advance(time.Second)
	h.notify(midtransNote(b, "settlement", b.amount), 200)
	first, second := h.agree("2026-12-24", "2026-12-24"), h.agree("2026-12-25", "2026-12-25")
	if first[0] == 0 || first[0] != second[0] {
		t.Errorf("24th %v, 25th %v", first, second)
	}
}
