package app

// End-to-end tests of the M3 endpoints: real router, real PostgreSQL, and
// every response checked against api/openapi.yaml.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/db/seed"
	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

// testIdentity is the test-only identity provider (real auth arrives in M5):
// the Authorization header names one of two fixed identities.
type testIdentity map[string]auth.Identity

func (ti testIdentity) Authenticate(r *http.Request) (auth.Identity, error) {
	id, ok := ti[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		return auth.Identity{}, errors.New("unknown token")
	}
	return id, nil
}

type harness struct {
	t      *testing.T
	a      *API
	db     *sql.DB // superuser, for arranging and inspecting state
	clk    *clock.Fake
	spec   routers.Router
	venue  uuid.UUID
	admin  uuid.UUID
	courts []string // ids of Court 1..4
	ids    testIdentity
	env    map[string]string // to start other roles on the same data
	mid    *fakeMidtrans
}

func wib(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, clock.Jakarta) }

// newHarness starts at Thursday 24 December 2026, 08:00 venue time.
func newHarness(t *testing.T, authn ...auth.Authenticator) *harness {
	t.Helper()
	d := testdb.Open(t, true)
	h := &harness{t: t, db: d.Connect(t, d.AdminURL), clk: clock.NewFake(wib(24, 8))}
	res, err := seed.Init(context.Background(), d.Connect(t, d.AppURL))
	if err != nil {
		t.Fatal(err)
	}
	h.venue, h.admin = res.VenueID, uuid.New()
	h.exec(`INSERT INTO users (id, venue_id, email, full_name, password_hash, role, status)
		VALUES ($1,$2,'admin@example.test','Admin','x','ADMIN','ACTIVE')`, h.admin, h.venue)

	h.ids = testIdentity{
		"admin":  {UserID: h.admin, VenueID: h.venue, Role: auth.RoleAdmin, Status: auth.StatusActive},
		"player": {UserID: uuid.New(), Role: auth.RolePlayer, Status: auth.StatusActive},
	}
	var a auth.Authenticator = h.ids
	if len(authn) > 0 {
		a = authn[0]
	}
	mr := miniredis.RunT(t)
	h.env = env(d.AppURL, "redis://"+mr.Addr()+"/0")
	h.mid = newFakeMidtrans(t)
	h.env["MIDTRANS_BASE_URL"], h.env["MIDTRANS_API_URL"] = h.mid.url, h.mid.url
	h.a, err = NewAPI(context.Background(), load(t, h.env),
		testLogger(&bytes.Buffer{}), "test", WithClock(h.clk), WithAuthenticator(a))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.a.ln.Close(); _ = h.a.metLn.Close(); h.a.closeOne() })

	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	spec.Servers = nil
	if h.spec, err = gorillamux.NewRouter(spec); err != nil {
		t.Fatal(err)
	}
	rows, err := h.db.Query(`SELECT id::text FROM courts ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		h.courts = append(h.courts, id)
	}
	return h
}

func (h *harness) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Exec(q, args...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) scalar(q string, args ...any) string {
	h.t.Helper()
	var s string
	if err := h.db.QueryRow(q, args...).Scan(&s); err != nil {
		h.t.Fatalf("%s: %v", q, err)
	}
	return s
}

type obj = map[string]any

// call performs a request, checks the status and the contract, and decodes.
func (h *harness) call(token, method, path, body string, want int) obj {
	h.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.a.Router.ServeHTTP(rec, req)
	if rec.Code != want {
		h.t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
	route, params, err := h.spec.FindRoute(req)
	if err != nil {
		h.t.Fatalf("%s %s is not in the contract: %v", method, path, err)
	}
	in := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route},
		Status:                 rec.Code, Header: rec.Header(),
		Options: &openapi3filter.Options{IncludeResponseStatus: true},
	}
	in.Body = io.NopCloser(strings.NewReader(rec.Body.String()))
	if err := openapi3filter.ValidateResponse(context.Background(), in); err != nil {
		h.t.Errorf("%s %s violates the contract: %v", method, path, err)
	}
	out := obj{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			h.t.Fatal(err)
		}
	}
	return out
}

func items(o obj) []obj {
	var out []obj
	list, _ := o["items"].([]any)
	for _, i := range list {
		out = append(out, i.(obj))
	}
	return out
}

// open lists the available hours of one court on a date.
func (h *harness) open(date, court string) []int {
	h.t.Helper()
	var out []int
	for _, s := range items(h.call("", "GET", "/v1/availability?date="+date+"&court_id="+court, "", 200)) {
		if s["available"] == true {
			out = append(out, int(s["hour"].(float64)))
		}
	}
	return out
}

// claim books [start, start+hours) on a court the way the booking core will.
func (h *harness) claim(court string, start time.Time, hours int, holdExpires *time.Time) string {
	h.t.Helper()
	b, end := uuid.NewString(), start.Add(time.Duration(hours)*time.Hour)
	status := "CONFIRMED"
	if holdExpires != nil {
		status = "PENDING_PAYMENT"
	}
	h.exec(`INSERT INTO bookings (id, venue_id, court_id, user_id, kind, status, starts_at, ends_at, hours,
		hourly_price_snapshot, total_amount, hold_expires_at, created_by)
		VALUES ($1,$2,$3,$4,'ONLINE',$5,$6,$7,$8::int,1000,1000*$8::int,$9,$4)`,
		b, h.venue, court, h.admin, status, start, end, hours, holdExpires)
	h.exec(`INSERT INTO court_claims (id, venue_id, court_id, kind, booking_id, during, expires_at)
		VALUES ($1,$2,$3,'BOOKING',$4,tstzrange($5,$6,'[)'),$7)`,
		uuid.NewString(), h.venue, court, b, start, end, holdExpires)
	return b
}

func (h *harness) audited(action string) int {
	h.t.Helper()
	var n int
	if err := h.db.QueryRow(`SELECT count(*) FROM audit_log WHERE action=$1 AND actor_id=$2 AND actor_label='ADMIN'
		AND venue_id=$3 AND request_id IS NOT NULL`, action, h.admin, h.venue).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func TestPublicVenueAndCourts(t *testing.T) {
	h := newHarness(t)
	v := h.call("", "GET", "/v1/venue", "", 200)
	if v["name"] != "Lobby Padel" || v["timezone"] != "Asia/Jakarta" || v["weekday"].(obj)["open"] != "07:00" ||
		v["weekend"].(obj)["close"] != "23:00" || v["min_online_lead_minutes"] != 75.0 {
		t.Errorf("venue: %v", v)
	}
	c := h.call("", "GET", "/v1/courts", "", 200)
	got := items(c)
	if c["total"] != 4.0 || got[0]["name"] != "Court 1" || got[0]["type_name"] != "Outdoor" || got[3]["hourly_price"] != 350000.0 {
		t.Errorf("courts: %v", c)
	}
	p := h.call("", "GET", "/v1/courts?page=2&page_size=3", "", 200)
	if len(items(p)) != 1 || p["total"] != 4.0 {
		t.Errorf("page 2: %v", p)
	}
	h.call("", "GET", "/v1/courts?page_size=101", "", 422)
}

func TestAvailabilityFollowsConfiguredHours(t *testing.T) {
	h := newHarness(t)
	// Friday: 07-22. Saturday: 07-23.
	if got := h.open("2026-12-25", h.courts[0]); len(got) != 15 || got[0] != 7 || got[14] != 21 {
		t.Errorf("Friday: %v", got)
	}
	if got := h.open("2026-12-26", h.courts[0]); len(got) != 16 || got[15] != 22 {
		t.Errorf("Saturday: %v", got)
	}
	all := h.call("", "GET", "/v1/availability?date=2026-12-25", "", 200)
	first := items(all)[0]
	if len(items(all)) != 60 || first["starts_at"] != "2026-12-25T07:00:00+07:00" {
		t.Errorf("all courts: %d %v", len(items(all)), first)
	}
}

// Today at 08:00, the 75-minute lead time makes 10:00 the first bookable hour.
func TestAvailabilityClosesPastAndTooSoonSlots(t *testing.T) {
	h := newHarness(t)
	if got := h.open("2026-12-24", h.courts[0]); got[0] != 10 {
		t.Errorf("first open hour today = %d, want 10", got[0])
	}
}

func TestAvailabilityIgnoresExpiredHolds(t *testing.T) {
	h := newHarness(t)
	past, future := wib(24, 7), wib(24, 20)
	h.claim(h.courts[0], wib(25, 9), 2, nil)      // confirmed
	h.claim(h.courts[0], wib(25, 12), 1, &future) // live hold
	h.claim(h.courts[0], wib(25, 14), 1, &past)   // expired, not yet swept
	got := h.open("2026-12-25", h.courts[0])
	for hour, want := range map[int]bool{8: true, 9: false, 10: false, 11: true, 12: false, 14: true} {
		if contains(got, hour) != want {
			t.Errorf("hour %d available = %v, want %v", hour, !want, want)
		}
	}
	if !contains(h.open("2026-12-25", h.courts[1]), 9) {
		t.Error("another court must stay free")
	}
}

func TestAvailabilityRejectsBadQueries(t *testing.T) {
	h := newHarness(t)
	for _, q := range []string{"date=tomorrow", "date=2026-12-22", "date=2027-01-24", ""} {
		want := 422
		if q == "" {
			want = 400
		}
		h.call("", "GET", "/v1/availability?"+q, "", want)
	}
	h.call("", "GET", "/v1/availability?date=2026-12-23", "", 200) // yesterday
	h.call("", "GET", "/v1/availability?date=2027-01-23", "", 200) // today + 30
	h.call("", "GET", "/v1/availability?date=2026-12-25&court_id="+uuid.NewString(), "", 404)
	h.call("", "GET", "/v1/availability?date=2026-12-25&court_id=nope", "", 400)
}

func TestAdminRoutesRequireAnAdmin(t *testing.T) {
	h := newHarness(t)
	for _, r := range [][2]string{
		{"GET", "/v1/admin/venue"}, {"PATCH", "/v1/admin/venue"}, {"PUT", "/v1/admin/venue/hours/WEEKDAY"},
		{"GET", "/v1/admin/court-types"}, {"POST", "/v1/admin/court-types"}, {"GET", "/v1/admin/courts"},
		{"POST", "/v1/admin/courts"}, {"DELETE", "/v1/admin/blocks/" + uuid.NewString()},
	} {
		h.call("", r[0], r[1], "", 401)
		h.call("player", r[0], r[1], "", 403)
	}
	// Without a configured identity provider (production before M5) every
	// admin route is closed.
	closed := newHarness(t, nil)
	closed.call("admin", "GET", "/v1/admin/venue", "", 401)
}

func TestAdminChangesVenueSettings(t *testing.T) {
	h := newHarness(t)
	got := h.call("admin", "PATCH", "/v1/admin/venue", `{"hold_window_minutes":120,"max_advance_days":10}`, 200)
	if got["hold_window_minutes"] != 120.0 || got["max_advance_days"] != 10.0 || got["refund_cutoff_hours"] != 24.0 {
		t.Errorf("settings: %v", got)
	}
	if h.audited("VENUE_SETTINGS_CHANGED") != 1 {
		t.Error("missing audit row")
	}
	old := h.scalar(`SELECT details->'hold_window_minutes'->>'old' FROM audit_log WHERE action='VENUE_SETTINGS_CHANGED'`)
	if old != "1440" {
		t.Errorf("audit old value = %s", old)
	}
	h.call("", "GET", "/v1/availability?date=2027-01-05", "", 422) // beyond 10 days now
	for _, bad := range []string{
		`{"hold_window_minutes":5}`, `{"max_booking_hours":4}`, `{"max_advance_days":0}`,
		`{"min_online_lead_minutes":30}`, // the hold would end before it starts
		`{}`,
	} {
		h.call("admin", "PATCH", "/v1/admin/venue", bad, 422)
	}
	h.call("admin", "PATCH", "/v1/admin/venue", `{"nope":1}`, 400)
}

func TestHoursChangeLeavesBookingsIntact(t *testing.T) {
	h := newHarness(t)
	b := h.claim(h.courts[0], wib(25, 9), 1, nil)
	h.call("admin", "PUT", "/v1/admin/venue/hours/WEEKDAY", `{"open":"12:00","close":"24:00"}`, 200)
	if got := h.open("2026-12-25", h.courts[0]); len(got) != 12 || got[0] != 12 || got[11] != 23 {
		t.Errorf("new hours: %v", got)
	}
	if s := h.scalar(`SELECT status FROM bookings WHERE id=$1`, b); s != "CONFIRMED" {
		t.Errorf("booking = %s", s)
	}
	if h.scalar(`SELECT count(*)::text FROM court_claims`) != "1" {
		t.Error("claim must stay")
	}
	if h.audited("HOURS_CHANGED") != 1 {
		t.Error("missing audit row")
	}
	for _, bad := range []string{`{"open":"12:30","close":"20:00"}`, `{"open":"20:00","close":"12:00"}`, `{"open":"7","close":"25:00"}`} {
		h.call("admin", "PUT", "/v1/admin/venue/hours/WEEKDAY", bad, 422)
	}
	h.call("admin", "PUT", "/v1/admin/venue/hours/HOLIDAY", `{"open":"07:00","close":"22:00"}`, 404)
}

func TestAdminManagesCourtTypesAndCourts(t *testing.T) {
	h := newHarness(t)
	ct := h.call("admin", "POST", "/v1/admin/court-types", `{"name":"Panoramic","hourly_price":400000}`, 201)
	id := ct["id"].(string)
	h.call("admin", "POST", "/v1/admin/court-types", `{"name":"Panoramic","hourly_price":1}`, 422) // duplicate
	h.call("admin", "POST", "/v1/admin/court-types", `{"name":"  ","hourly_price":-1}`, 422)
	h.call("admin", "PATCH", "/v1/admin/court-types/"+id, `{"hourly_price":450000}`, 200)
	if h.audited("COURT_TYPE_CREATED") != 1 || h.audited("PRICE_CHANGED") != 1 {
		t.Error("missing court type audit rows")
	}
	if p := h.scalar(`SELECT (details->'hourly_price'->>'old')||'>'||(details->'hourly_price'->>'new') FROM audit_log WHERE action='PRICE_CHANGED'`); p != "400000>450000" {
		t.Errorf("price audit: %s", p)
	}

	c := h.call("admin", "POST", "/v1/admin/courts", `{"name":"Court 5","court_type_id":"`+id+`"}`, 201)
	court := c["id"].(string)
	if c["hourly_price"] != 450000.0 {
		t.Errorf("court: %v", c)
	}
	h.call("admin", "POST", "/v1/admin/courts", `{"name":"Court 5","court_type_id":"`+id+`"}`, 422)
	h.call("admin", "POST", "/v1/admin/courts", `{"name":"Court 6","court_type_id":"`+uuid.NewString()+`"}`, 422)

	booked := h.claim(court, wib(25, 9), 1, nil)
	h.call("admin", "PATCH", "/v1/admin/courts/"+court, `{"is_active":false}`, 200)
	if h.audited("COURT_CREATED") != 1 || h.audited("COURT_DEACTIVATED") != 1 {
		t.Error("missing court audit rows")
	}
	if h.call("", "GET", "/v1/courts", "", 200)["total"] != 4.0 {
		t.Error("a deactivated court must not be public")
	}
	if h.call("admin", "GET", "/v1/admin/courts", "", 200)["total"] != 5.0 {
		t.Error("admin sees every court")
	}
	h.call("", "GET", "/v1/availability?date=2026-12-25&court_id="+court, "", 404)
	if h.scalar(`SELECT status FROM bookings WHERE id=$1`, booked) != "CONFIRMED" {
		t.Error("existing bookings stay")
	}
	h.call("admin", "PATCH", "/v1/admin/court-types/"+id, `{"is_active":false}`, 200)
	if h.audited("COURT_TYPE_DEACTIVATED") != 1 {
		t.Error("missing audit row")
	}
	h.call("admin", "PATCH", "/v1/admin/courts/"+uuid.NewString(), `{"name":"x"}`, 404)
	if h.call("admin", "GET", "/v1/admin/court-types", "", 200)["total"] != 3.0 {
		t.Error("court types list")
	}
}

func TestMaintenanceBlocks(t *testing.T) {
	h := newHarness(t)
	court := h.courts[0]
	url := "/v1/admin/courts/" + court + "/blocks"
	body := func(from, to string) string {
		return `{"starts_at":"2026-12-25T` + from + `+07:00","ends_at":"2026-12-25T` + to + `+07:00","reason":"Repair"}`
	}
	h.claim(court, wib(25, 9), 1, nil)
	p := h.call("admin", "POST", url, body("09:00:00", "11:00:00"), 409)
	if p["code"] != "SLOT_UNAVAILABLE" {
		t.Errorf("conflict: %v", p)
	}
	if h.scalar(`SELECT count(*)::text FROM court_blocks`) != "0" {
		t.Error("a refused block must leave nothing behind")
	}

	future := wib(24, 20)
	h.claim(court, wib(25, 12), 1, &future)
	h.call("admin", "POST", url, body("12:00:00", "13:00:00"), 409) // a live hold also conflicts

	// An expired hold is released by the block's own transaction.
	past := wib(24, 7)
	stale := h.claim(court, wib(25, 14), 1, &past)
	b := h.call("admin", "POST", url, body("14:00:00", "16:00:00"), 201)
	if s := h.scalar(`SELECT status FROM bookings WHERE id=$1`, stale); s != "EXPIRED" {
		t.Errorf("stale hold = %s", s)
	}
	if s := h.scalar(`SELECT from_status||'>'||to_status||' '||actor_type FROM booking_history WHERE booking_id=$1`, stale); s != "PENDING_PAYMENT>EXPIRED SYSTEM" {
		t.Errorf("history = %s", s)
	}
	if got := h.open("2026-12-25", court); contains(got, 14) || contains(got, 15) || !contains(got, 16) {
		t.Errorf("blocked hours: %v", got)
	}
	h.call("admin", "POST", url, body("15:00:00", "17:00:00"), 409) // overlaps the block
	if h.call("admin", "GET", url, "", 200)["total"] != 1.0 {
		t.Error("list blocks")
	}

	id := b["id"].(string)
	h.call("admin", "DELETE", "/v1/admin/blocks/"+id, "", 204)
	h.call("admin", "DELETE", "/v1/admin/blocks/"+id, "", 404)
	if !contains(h.open("2026-12-25", court), 14) || h.call("admin", "GET", url, "", 200)["total"] != 0.0 {
		t.Error("removing a block frees the slots")
	}
	if h.audited("BLOCK_CREATED") != 1 || h.audited("BLOCK_REMOVED") != 1 {
		t.Error("missing block audit rows")
	}

	for _, bad := range []string{
		body("14:30:00", "16:00:00"), body("16:00:00", "14:00:00"),
		`{"starts_at":"2026-12-23T10:00:00+07:00","ends_at":"2026-12-23T11:00:00+07:00","reason":"past"}`,
		strings.Replace(body("18:00:00", "19:00:00"), "Repair", " ", 1),
	} {
		h.call("admin", "POST", url, bad, 422)
	}
	h.call("admin", "POST", "/v1/admin/courts/"+uuid.NewString()+"/blocks", body("18:00:00", "19:00:00"), 404)
}
