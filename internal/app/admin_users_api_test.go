package app

// Admin user management (LLD 04 section 2.5): list, detail, suspend,
// reactivate and session revocation.

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

const playerPhone = "+6281234567890"

type adminUsers struct {
	*authHarness
	admin, dewi, budi pair
}

type userView struct {
	ID              string  `json:"id"`
	Email           string  `json:"email"`
	FullName        string  `json:"full_name"`
	Phone           *string `json:"phone"`
	Role            string  `json:"role"`
	Status          string  `json:"status"`
	SuspendedReason *string `json:"suspended_reason"`
	SuspendedAt     *string `json:"suspended_at"`
	EmailVerifiedAt *string `json:"email_verified_at"`
	LastLoginAt     *string `json:"last_login_at"`
}

type userPage struct {
	Items    []userView `json:"items"`
	Page     int        `json:"page"`
	PageSize int        `json:"page_size"`
	Total    int        `json:"total"`
}

// newAdminUsers makes an admin, a verified player with a phone (dewi) and an
// unverified one (budi). Registering moves the clock, so logins come last.
func newAdminUsers(t *testing.T) *adminUsers {
	t.Helper()
	h := &adminUsers{authHarness: newAuthHarness(t)}
	h.player("admin@example.test")
	h.exec(`UPDATE users SET role='ADMIN', venue_id=$1 WHERE email='admin@example.test'`, h.venue)
	dewi := h.player("dewi@example.test")
	h.do("PATCH", "/v1/me", dewi.Access, 200, map[string]any{"full_name": "Dewi Lestari", "phone": playerPhone}, nil)
	h.register("budi@example.test")
	h.admin = h.login("admin@example.test", goodPassword, 200)
	h.dewi = h.login("dewi@example.test", goodPassword, 200)
	h.budi = h.login("budi@example.test", goodPassword, 200)
	return h
}

// otherAdmin adds an administrator of a second venue.
func (h *adminUsers) otherAdmin() string {
	h.t.Helper()
	venue := uuid.NewString()
	h.exec(`INSERT INTO venues (id, name) VALUES ($1, 'Elsewhere')`, venue)
	id, err := h.a.Identity.CreateAdmin(h.t.Context(), uuid.MustParse(venue), "else@example.test", "Else", goodPassword)
	if err != nil {
		h.t.Fatal(err)
	}
	return id.String()
}

func (h *adminUsers) list(query string) (p userPage, raw string) {
	h.t.Helper()
	raw = string(h.do("GET", "/v1/admin/users"+query, h.admin.Access, 200, nil, &p))
	return p, raw
}

func emails(p userPage) string {
	var out []string
	for _, u := range p.Items {
		out = append(out, strings.TrimSuffix(u.Email, "@example.test"))
	}
	return strings.Join(out, ",")
}

func TestAdminListUsers(t *testing.T) {
	h := newAdminUsers(t)
	h.otherAdmin()

	all, raw := h.list("")
	if emails(all) != "budi,dewi,admin" || all.Total != 3 || all.Page != 1 || all.PageSize != 20 {
		t.Fatalf("list = %s (%+v)", emails(all), all)
	}
	if strings.Contains(raw, "81234567") || all.Items[1].Phone == nil || *all.Items[1].Phone != "+62••••••890" {
		t.Errorf("phones must be masked in lists: %s", raw)
	}
	if strings.Contains(raw, "password") || strings.Contains(raw, "argon2") {
		t.Errorf("password data leaked: %s", raw)
	}

	for query, want := range map[string]string{
		"?status=PENDING_VERIFICATION": "budi",
		"?status=ACTIVE":               "dewi,admin",
		"?status=SUSPENDED":            "",
		"?role=ADMIN":                  "admin",
		"?role=PLAYER":                 "budi,dewi",
		"?q=lestari":                   "dewi",
		"?q=BUDI@":                     "budi",
		"?q=%25":                       "",
		"?q=_":                         "",
		"?q=lestari&role=ADMIN":        "",
		"?q=lestari&role=PLAYER":       "dewi",
		"?page_size=2":                 "budi,dewi",
		"?page_size=2&page=2":          "admin",
		"?page=9":                      "",
	} {
		if got, _ := h.list(query); emails(got) != want {
			t.Errorf("%s = %q, want %q", query, emails(got), want)
		}
	}
	if p, _ := h.list("?page_size=2&page=2"); p.Total != 3 || p.Page != 2 || p.PageSize != 2 {
		t.Errorf("page = %+v", p)
	}
	for _, query := range []string{"?status=GONE", "?role=ROOT", "?page=0", "?page_size=101",
		"?q=" + strings.Repeat("a", 255), "?q=a%00b"} {
		h.do("GET", "/v1/admin/users"+query, h.admin.Access, 422, nil, nil)
	}
	h.do("GET", "/v1/admin/users", "", 401, nil, nil)
	h.do("GET", "/v1/admin/users", h.dewi.Access, 403, nil, nil)
}

func TestAdminGetUser(t *testing.T) {
	h := newAdminUsers(t)
	other := h.otherAdmin()

	var u userView
	h.do("GET", "/v1/admin/users/"+h.dewi.User.ID, h.admin.Access, 200, nil, &u)
	if u.Phone == nil || *u.Phone != playerPhone {
		t.Errorf("phone must be unmasked in the detail: %+v", u.Phone)
	}
	if u.Email != "dewi@example.test" || u.FullName != "Dewi Lestari" || u.Role != "PLAYER" || u.Status != "ACTIVE" ||
		u.EmailVerifiedAt == nil || u.LastLoginAt == nil || u.SuspendedAt != nil || u.SuspendedReason != nil {
		t.Errorf("user = %+v", u)
	}
	var b userView
	h.do("GET", "/v1/admin/users/"+h.budi.User.ID, h.admin.Access, 200, nil, &b)
	if b.Phone != nil || b.EmailVerifiedAt != nil || b.Status != "PENDING_VERIFICATION" {
		t.Errorf("user = %+v", b)
	}
	h.do("GET", "/v1/admin/users/"+uuid.NewString(), h.admin.Access, 404, nil, nil)
	h.do("GET", "/v1/admin/users/"+other, h.admin.Access, 404, nil, nil)
	h.do("GET", "/v1/admin/users/"+h.dewi.User.ID, h.dewi.Access, 403, nil, nil)
}

func TestAdminSuspendAndReactivateUser(t *testing.T) {
	h := newAdminUsers(t)
	other := h.otherAdmin()
	base := "/v1/admin/users/" + h.dewi.User.ID
	reason := map[string]any{"reason": "  abusive messages  "}
	second := h.login("dewi@example.test", goodPassword, 200)

	h.do("POST", base+"/suspend", h.dewi.Access, 403, reason, nil)
	h.do("POST", base+"/suspend", h.admin.Access, 422, map[string]any{"reason": "  "}, nil)
	h.do("POST", base+"/suspend", h.admin.Access, 422, map[string]any{"reason": strings.Repeat("a", 501)}, nil)
	h.do("POST", base+"/suspend", h.admin.Access, 400, map[string]any{"reason": "x", "status": "ACTIVE"}, nil)
	h.do("POST", "/v1/admin/users/"+h.admin.User.ID+"/suspend", h.admin.Access, 403, reason, nil)
	h.do("POST", "/v1/admin/users/"+uuid.NewString()+"/suspend", h.admin.Access, 404, reason, nil)
	h.do("POST", "/v1/admin/users/"+other+"/suspend", h.admin.Access, 404, reason, nil)
	h.me(h.dewi.Access, 200)

	var u userView
	raw := string(h.do("POST", base+"/suspend", h.admin.Access, 200, reason, &u))
	if u.Status != "SUSPENDED" || u.SuspendedReason == nil || *u.SuspendedReason != "abusive messages" || u.SuspendedAt == nil {
		t.Errorf("suspended = %+v", u)
	}
	if strings.Contains(raw, "81234567") {
		t.Errorf("only the detail shows the phone: %s", raw)
	}
	// Every session ends at once.
	h.me(h.dewi.Access, 401)
	h.me(second.Access, 401)
	h.refresh(h.dewi.Refresh, 401)
	h.login("dewi@example.test", goodPassword, 403)
	h.me(h.budi.Access, 200)
	if got := h.scalar(`SELECT count(*)::text FROM sessions WHERE user_id=$1 AND revoked_reason='SUSPENDED'`, h.dewi.User.ID); got == "0" {
		t.Error("sessions must be revoked, not only refused")
	}
	h.do("POST", base+"/suspend", h.admin.Access, 404, reason, nil) // already suspended
	if p, _ := h.list("?status=SUSPENDED"); emails(p) != "dewi" {
		t.Errorf("suspended list = %s", emails(p))
	}

	h.do("POST", base+"/reactivate", h.budi.Access, 403, nil, nil)
	var back userView
	h.do("POST", base+"/reactivate", h.admin.Access, 200, nil, &back)
	if back.Status != "ACTIVE" || back.SuspendedAt != nil || back.SuspendedReason != nil {
		t.Errorf("reactivated = %+v", back)
	}
	h.me(h.dewi.Access, 401) // old sessions stay dead
	h.login("dewi@example.test", goodPassword, 200)
	h.do("POST", base+"/reactivate", h.admin.Access, 404, nil, nil) // not suspended
	h.do("POST", "/v1/admin/users/"+other+"/reactivate", h.admin.Access, 404, nil, nil)

	// An account that never verified goes back to pending.
	budi := "/v1/admin/users/" + h.budi.User.ID
	h.do("POST", budi+"/suspend", h.admin.Access, 200, reason, nil)
	h.do("POST", budi+"/reactivate", h.admin.Access, 200, nil, &back)
	if back.Status != "PENDING_VERIFICATION" {
		t.Errorf("reactivated unverified = %+v", back)
	}

	if got := h.scalar(`SELECT string_agg(action || ':' || n, ',' ORDER BY action) FROM
		(SELECT action, count(*)::text n FROM audit_log WHERE actor_id=$1 AND venue_id=$2 AND target_type='user'
		GROUP BY action) x`, h.admin.User.ID, h.venue); got != "user.reactivate:2,user.suspend:2" {
		t.Errorf("audit = %s", got)
	}
}

func TestAdminRevokeUserSessions(t *testing.T) {
	h := newAdminUsers(t)
	other := h.otherAdmin()
	path := "/v1/admin/users/" + h.dewi.User.ID + "/revoke-sessions"
	second := h.login("dewi@example.test", goodPassword, 200)

	h.do("POST", path, h.dewi.Access, 403, nil, nil)
	h.do("POST", "/v1/admin/users/"+uuid.NewString()+"/revoke-sessions", h.admin.Access, 404, nil, nil)
	h.do("POST", "/v1/admin/users/"+other+"/revoke-sessions", h.admin.Access, 404, nil, nil)
	h.me(h.dewi.Access, 200)

	h.do("POST", path, h.admin.Access, 204, nil, nil)
	h.me(h.dewi.Access, 401)
	h.me(second.Access, 401)
	h.refresh(second.Refresh, 401)
	h.me(h.budi.Access, 200)
	h.me(h.admin.Access, 200)
	if got := h.scalar(`SELECT status FROM users WHERE id=$1`, h.dewi.User.ID); got != "ACTIVE" {
		t.Errorf("status = %s", got)
	}
	h.login("dewi@example.test", goodPassword, 200)
	h.do("POST", path, h.admin.Access, 204, nil, nil)
	h.do("POST", path, h.admin.Access, 204, nil, nil) // nothing left is not an error
	if got := h.scalar(`SELECT string_agg(details->>'sessions', ',' ORDER BY id) FROM audit_log
		WHERE action='user.revoke_sessions' AND actor_id=$1 AND target_id=$2`, h.admin.User.ID, h.dewi.User.ID); !strings.HasSuffix(got, ",1,0") {
		t.Errorf("audit = %s", got)
	}
	if got := h.scalar(`SELECT count(*)::text FROM sessions WHERE revoked_reason='ADMIN'`); got == "0" {
		t.Error("revocation reason must be ADMIN")
	}
}
