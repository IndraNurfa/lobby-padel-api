package app

// End-to-end tests of accounts and sessions (LLD 09, "Auth and sessions"):
// real router, PostgreSQL, Redis, and every response checked against the
// contract. Email links are read from the queued tasks.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers/gorillamux"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/IndraNurfa/lobby-padel-api/db/seed"
	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

type authHarness struct {
	*harness
	mr   *miniredis.Miniredis
	logs *bytes.Buffer
	url  string // app-role database URL
}

// newAuthHarness uses the real identity module as authenticator.
func newAuthHarness(t *testing.T) *authHarness {
	t.Helper()
	d := testdb.Open(t, true)
	h := &authHarness{harness: &harness{t: t, db: d.Connect(t, d.AdminURL), clk: clock.NewFake(wib(24, 8))},
		mr: miniredis.RunT(t), logs: &bytes.Buffer{}, url: d.AppURL}
	res, err := seed.Init(context.Background(), d.Connect(t, d.AppURL))
	if err != nil {
		t.Fatal(err)
	}
	h.venue = res.VenueID
	h.a, err = NewAPI(context.Background(), load(t, env(d.AppURL, "redis://"+h.mr.Addr()+"/0")),
		testLogger(h.logs), "test", WithClock(h.clk))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.a.closeOne)
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	if h.spec, err = gorillamux.NewRouter(spec); err != nil {
		t.Fatal(err)
	}
	return h
}

const goodPassword = "kopi-susu-pagi"

// emailToken returns the token of the newest queued secret email.
func (h *authHarness) emailToken(template string) string {
	h.t.Helper()
	insp := asynq.NewInspector(asynq.RedisClientOpt{Addr: h.mr.Addr()})
	defer func() { _ = insp.Close() }()
	tasks, err := insp.ListPendingTasks("critical", asynq.PageSize(100))
	if err != nil {
		h.t.Fatal(err)
	}
	token := ""
	for _, task := range tasks {
		var p struct{ Template, Token string }
		if json.Unmarshal(task.Payload, &p) == nil && p.Template == template {
			token = p.Token
		}
	}
	if token == "" {
		h.t.Fatalf("no %s email was queued", template)
	}
	return token
}

type pair struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	User    struct{ ID, Role, Status string }
}

func (h *authHarness) register(email string) {
	h.t.Helper()
	h.clk.Advance(time.Hour) // stay clear of the per-IP register limit
	h.do("POST", "/v1/auth/register", "", 202, map[string]any{"email": email, "full_name": "Dewi", "password": goodPassword}, nil)
}

func (h *authHarness) login(email, password string, want int) (p pair) {
	h.t.Helper()
	var out any = &p
	if want != 200 {
		out = nil
	}
	h.do("POST", "/v1/auth/login", "", want, map[string]any{"email": email, "password": password}, out)
	return p
}

// player registers, verifies and logs in.
func (h *authHarness) player(email string) pair {
	h.t.Helper()
	h.register(email)
	h.do("POST", "/v1/auth/verify-email", "", 204, map[string]any{"token": h.emailToken("verify_email")}, nil)
	return h.login(email, goodPassword, 200)
}

func (h *authHarness) refresh(token string, want int) (p pair) {
	h.t.Helper()
	var out any = &p
	if want != 200 {
		out = nil
	}
	h.do("POST", "/v1/auth/refresh", "", want, map[string]any{"refresh_token": token}, out)
	return p
}

func (h *authHarness) me(access string, want int) []byte {
	h.t.Helper()
	return h.do("GET", "/v1/me", access, want, nil, nil)
}

// do sends a request, checks status and contract, decodes into out and
// returns the raw body.
func (h *authHarness) do(method, path, token string, want int, body, out any) []byte {
	h.t.Helper()
	var reader io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequestWithContext(context.Background(), method, "http://localhost:8080"+path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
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
	in.SetBodyBytes(rec.Body.Bytes())
	if err := openapi3filter.ValidateResponse(context.Background(), in); err != nil {
		h.t.Errorf("%s %s violates the contract: %v", method, path, err)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			h.t.Fatal(err)
		}
	}
	return rec.Body.Bytes()
}

func (h *authHarness) serve(req *http.Request) int {
	rec := httptest.NewRecorder()
	h.a.Router.ServeHTTP(rec, req)
	return rec.Code
}

func TestRegisterVerifyLoginAndProfile(t *testing.T) {
	h := newAuthHarness(t)
	h.register("Dewi@Example.Test")
	verify := h.emailToken("verify_email")

	pending := h.login("dewi@example.test", goodPassword, 200)
	if pending.User.Status != "PENDING_VERIFICATION" || pending.User.Role != "PLAYER" {
		t.Errorf("user = %+v", pending.User)
	}
	h.me(pending.Access, 200)
	// Pending users cannot change their profile to ACTIVE-only things, nor reach admin routes.
	h.do("GET", "/v1/admin/venue", pending.Access, 403, nil, nil)
	if body := h.do("PATCH", "/v1/me", pending.Access, 403, map[string]any{"full_name": "X"}, nil); !bytes.Contains(body, []byte("EMAIL_NOT_VERIFIED")) {
		t.Errorf("unverified: %s", body)
	}

	h.do("POST", "/v1/auth/verify-email", "", 204, map[string]any{"token": verify}, nil)
	h.do("POST", "/v1/auth/verify-email", "", 410, map[string]any{"token": verify}, nil) // single use
	h.do("PATCH", "/v1/me", pending.Access, 200, map[string]any{"full_name": "Dewi L", "phone": "+6281234567890"}, nil)
	body := string(h.me(pending.Access, 200))
	if !strings.Contains(body, `"status":"ACTIVE"`) || !strings.Contains(body, "Dewi L") ||
		strings.Contains(body, "81234567890") || !strings.Contains(body, "890") {
		t.Errorf("profile: %s", body)
	}
	if h.scalar(`SELECT position(convert_to('81234567','UTF8') in phone_enc)::text FROM users WHERE email='dewi@example.test'`) != "0" {
		t.Error("the phone number must be stored encrypted")
	}

	// Registering the same address again looks identical and mails a notice.
	h.register("dewi@example.test")
	h.register("dewi@example.test")
	if got := h.scalar(`SELECT count(*)::text FROM email_deliveries WHERE template='already_registered'`); got != "2" {
		t.Errorf("already_registered emails = %s", got) // one per hour
	}
	if h.scalar(`SELECT count(*)::text FROM users`) != "1" {
		t.Error("no second account")
	}

	for name, body := range map[string]map[string]any{
		"weak password": {"email": "a@example.test", "full_name": "A", "password": "Password123!"},
		"bad email":     {"email": "not-an-email", "full_name": "A", "password": goodPassword},
		"no name":       {"email": "a@example.test", "full_name": " ", "password": goodPassword},
		"bad phone":     {"email": "a@example.test", "full_name": "A", "password": goodPassword, "phone": "abc"},
	} {
		h.clk.Advance(time.Hour)
		if code := h.do("POST", "/v1/auth/register", "", 422, body, nil); !bytes.Contains(code, []byte("errors")) {
			t.Errorf("%s: %s", name, code)
		}
	}
	h.do("POST", "/v1/auth/register", "", 400, map[string]any{"email": "a@example.test", "full_name": "A",
		"password": goodPassword, "role": "ADMIN"}, nil)

	for _, secret := range []string{goodPassword, pending.Access, pending.Refresh, verify} {
		if strings.Contains(h.logs.String(), secret) {
			t.Error("a password or token reached the logs")
		}
	}
}

func TestLoginDoesNotRevealWhoExists(t *testing.T) {
	h := newAuthHarness(t)
	h.register("dewi@example.test")
	strip := func(b []byte) string {
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		delete(m, "request_id")
		delete(m, "instance")
		out, _ := json.Marshal(m)
		return string(out)
	}
	wrong := h.do("POST", "/v1/auth/login", "", 401, map[string]any{"email": "dewi@example.test", "password": "nope-nope-nope"}, nil)
	unknown := h.do("POST", "/v1/auth/login", "", 401, map[string]any{"email": "who@example.test", "password": "nope-nope-nope"}, nil)
	if strip(wrong) != strip(unknown) {
		t.Errorf("%s != %s", wrong, unknown)
	}
}

func TestRefreshRotatesAndDetectsReuse(t *testing.T) {
	h := newAuthHarness(t)
	first := h.player("dewi@example.test")
	second := h.refresh(first.Refresh, 200)
	h.me(first.Access, 401) // the old access token dies at once
	h.me(second.Access, 200)

	h.clk.Advance(5 * time.Second)
	h.refresh(first.Refresh, 409) // two tabs racing: nothing is revoked
	h.me(second.Access, 200)

	h.clk.Advance(6 * time.Second)
	h.refresh(first.Refresh, 401) // replayed later: the session dies
	h.me(second.Access, 401)
	h.refresh(second.Refresh, 401)
	if h.scalar(`SELECT revoked_reason FROM sessions`) != "REUSE_DETECTED" ||
		h.scalar(`SELECT count(*)::text FROM system_events WHERE type='REFRESH_REUSE_DETECTED'`) != "1" {
		t.Error("reuse must revoke and be recorded")
	}
	h.refresh("never-issued", 401)

	third := h.login("dewi@example.test", goodPassword, 200)
	h.clk.Advance(6 * time.Minute)
	h.me(third.Access, 401) // expired
	h.clk.Advance(8 * 24 * time.Hour)
	h.refresh(third.Refresh, 401) // refresh tokens last 7 days
}

func TestRevocationTakesEffectOnTheNextRequest(t *testing.T) {
	h := newAuthHarness(t)
	h.player("other@example.test") // first: registering moves the clock
	a := h.player("dewi@example.test")
	b := h.login("dewi@example.test", goodPassword, 200)
	c := h.login("dewi@example.test", goodPassword, 200)
	other := h.login("other@example.test", goodPassword, 200)

	var list struct {
		Items []struct {
			ID      string
			Current bool
		}
	}
	h.do("GET", "/v1/me/sessions", a.Access, 200, nil, &list)
	if len(list.Items) != 3 {
		t.Fatalf("sessions = %+v", list)
	}
	var bID string
	h.do("GET", "/v1/me/sessions", b.Access, 200, nil, &list)
	for _, s := range list.Items {
		if s.Current {
			bID = s.ID
		}
	}
	h.do("DELETE", "/v1/me/sessions/"+bID, other.Access, 404, nil, nil) // not theirs
	h.do("DELETE", "/v1/me/sessions/"+uuid.NewString(), a.Access, 404, nil, nil)
	h.do("DELETE", "/v1/me/sessions/"+bID, a.Access, 204, nil, nil)
	h.me(b.Access, 401)

	h.do("POST", "/v1/auth/logout", c.Access, 204, nil, nil)
	h.me(c.Access, 401)
	h.refresh(c.Refresh, 401)
	h.me(a.Access, 200)

	d := h.login("dewi@example.test", goodPassword, 200)
	h.do("POST", "/v1/auth/logout-all", a.Access, 204, nil, nil)
	h.me(a.Access, 401)
	h.me(d.Access, 401)
}

func TestPasswordChangeAndReset(t *testing.T) {
	h := newAuthHarness(t)
	a := h.player("dewi@example.test")
	b := h.login("dewi@example.test", goodPassword, 200)

	h.do("POST", "/v1/me/password", a.Access, 422, map[string]any{"current_password": "wrong-one-here", "new_password": "es-jeruk-siang"}, nil)
	h.do("POST", "/v1/me/password", a.Access, 422, map[string]any{"current_password": goodPassword, "new_password": "qwertyuiop"}, nil)
	h.do("POST", "/v1/me/password", a.Access, 204, map[string]any{"current_password": goodPassword, "new_password": "es-jeruk-siang"}, nil)
	// Every login ends, this one included (D-052).
	h.me(a.Access, 401)
	h.me(b.Access, 401)
	h.refresh(a.Refresh, 401)
	h.refresh(b.Refresh, 401)
	h.login("dewi@example.test", goodPassword, 401)
	c := h.login("dewi@example.test", "es-jeruk-siang", 200)

	h.do("POST", "/v1/auth/password/forgot", "", 202, map[string]any{"email": "nobody@example.test"}, nil)
	h.do("POST", "/v1/auth/password/forgot", "", 202, map[string]any{"email": "dewi@example.test"}, nil)
	older := h.emailToken("reset_password")
	h.do("POST", "/v1/auth/password/forgot", "", 202, map[string]any{"email": "dewi@example.test"}, nil)
	var newest string
	insp := asynq.NewInspector(asynq.RedisClientOpt{Addr: h.mr.Addr()})
	defer func() { _ = insp.Close() }()
	tasks, err := insp.ListPendingTasks("critical", asynq.PageSize(100))
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		var p struct{ Template, Token string }
		if json.Unmarshal(task.Payload, &p) == nil && p.Template == "reset_password" && p.Token != older {
			newest = p.Token
		}
	}
	h.do("POST", "/v1/auth/password/reset", "", 410, map[string]any{"token": older, "new_password": "air-putih-malam"}, nil)
	h.do("POST", "/v1/auth/password/reset", "", 422, map[string]any{"token": newest, "new_password": "aaaaaaaa"}, nil)
	h.do("POST", "/v1/auth/password/reset", "", 204, map[string]any{"token": newest, "new_password": "air-putih-malam"}, nil)
	h.do("POST", "/v1/auth/password/reset", "", 410, map[string]any{"token": newest, "new_password": "air-putih-malam"}, nil)
	h.me(c.Access, 401)
	h.login("dewi@example.test", "air-putih-malam", 200)
	if h.scalar(`SELECT count(*)::text FROM system_events WHERE type='PASSWORD_RESET_COMPLETED'`) != "1" {
		t.Error("reset must be recorded")
	}
}

func TestResendReplacesTheOldLink(t *testing.T) {
	h := newAuthHarness(t)
	h.register("dewi@example.test")
	old := h.emailToken("verify_email")
	s := h.login("dewi@example.test", goodPassword, 200)
	for range 3 {
		h.do("POST", "/v1/auth/resend-verification", s.Access, 202, nil, nil)
	}
	h.do("POST", "/v1/auth/resend-verification", s.Access, 429, nil, nil)
	h.do("POST", "/v1/auth/verify-email", "", 410, map[string]any{"token": old}, nil)
}

func TestLoginLimitsAndRedisDown(t *testing.T) {
	h := newAuthHarness(t)
	s := h.player("dewi@example.test")
	for range 5 {
		h.login("dewi@example.test", "wrong-wrong-wrong", 401)
	}
	h.login("dewi@example.test", goodPassword, 429)
	h.login("dewi@example.test", goodPassword, 429)
	if got := h.scalar(`SELECT count(*)::text FROM system_events WHERE type='RATE_LIMIT_LOCKOUT'`); got != "1" {
		t.Errorf("lockout events = %s, want one per window", got)
	}
	h.clk.Advance(15 * time.Minute)
	s = h.login("dewi@example.test", goodPassword, 200)

	h.mr.Close()
	h.login("dewi@example.test", goodPassword, 503)
	h.do("POST", "/v1/auth/register", "", 503, map[string]any{"email": "x@example.test", "full_name": "X", "password": goodPassword}, nil)
	h.do("POST", "/v1/auth/password/forgot", "", 503, map[string]any{"email": "dewi@example.test"}, nil)
	h.me(s.Access, 200) // sessions live in PostgreSQL: reads keep working
	h.do("GET", "/v1/venue", "", 200, nil, nil)
}

// Every route has a declared audience, and the guard enforces it.
func TestAuthorizationCoversEveryRoute(t *testing.T) {
	h := newAuthHarness(t)
	h.player("player@example.test")
	h.register("pending@example.test")
	h.player("admin@example.test")
	h.exec(`UPDATE users SET role='ADMIN', venue_id=$1 WHERE email='admin@example.test'`, h.venue)
	// Log everyone in after the last registration, which moves the clock.
	player := h.login("player@example.test", goodPassword, 200)
	pending := h.login("pending@example.test", goodPassword, 200)
	admin := h.login("admin@example.test", goodPassword, 200)
	h.do("GET", "/v1/admin/venue", admin.Access, 200, nil, nil)
	h.do("GET", "/v1/admin/venue", player.Access, 403, nil, nil)
	// The database role wins over the one inside the token.
	h.exec(`UPDATE users SET role='PLAYER', venue_id=NULL WHERE email='admin@example.test'`)
	h.do("GET", "/v1/admin/venue", admin.Access, 403, nil, nil)
	h.exec(`UPDATE users SET role='ADMIN', venue_id=$1 WHERE email='admin@example.test'`, h.venue)

	for _, r := range h.a.Router.Routes() {
		access, ok := audience(r.Method, r.Path)
		if !ok {
			t.Errorf("%s %s has no declared audience", r.Method, r.Path)
			continue
		}
		if r.Method != http.MethodGet || strings.Contains(r.Path, ":") {
			continue // writes are covered by the flows above
		}
		want := map[string]bool{ // who is let through
			"":             access.Allows("", ""),
			pending.Access: access.Allows("PLAYER", "PENDING_VERIFICATION"),
			player.Access:  access.Allows("PLAYER", "ACTIVE"),
			admin.Access:   access.Allows("ADMIN", "ACTIVE"),
		}
		for token, allowed := range want {
			req, err := http.NewRequestWithContext(context.Background(), r.Method, "http://localhost:8080"+r.Path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			code := h.serve(req)
			if denied := code == 401 || code == 403; denied == allowed {
				t.Errorf("%s %s: status %d, allowed should be %v", r.Method, r.Path, code, allowed)
			}
		}
	}
}

func TestSuspensionEndsEverySession(t *testing.T) {
	h := newAuthHarness(t)
	admin := h.player("admin@example.test")
	h.exec(`UPDATE users SET role='ADMIN', venue_id=$1 WHERE email='admin@example.test'`, h.venue)
	a := h.player("dewi@example.test")
	uid := uuid.MustParse(a.User.ID)
	if err := h.a.Identity.Suspend(context.Background(), uuid.MustParse(admin.User.ID), h.venue, uid, "abuse"); err != nil {
		t.Fatal(err)
	}
	h.me(a.Access, 401)
	h.refresh(a.Refresh, 401)
	h.login("dewi@example.test", goodPassword, 403)
	h.login("dewi@example.test", "wrong-wrong-wrong", 401)
	if h.scalar(`SELECT count(*)::text FROM audit_log WHERE action='user.suspend'`) != "1" {
		t.Error("suspension must be audited")
	}
	if err := h.a.Identity.Reactivate(context.Background(), uuid.MustParse(admin.User.ID), h.venue, uid); err != nil {
		t.Fatal(err)
	}
	h.login("dewi@example.test", goodPassword, 200)
}
