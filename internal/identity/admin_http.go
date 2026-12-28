package identity

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

func venueTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.In(clock.Jakarta)
	return &v
}

// adminUser shows an account with the given phone, which the caller has
// masked unless the screen is the account's detail.
func adminUser(a Account, phone string) api.AdminUser {
	u := api.AdminUser{Id: a.ID, Email: a.Email, FullName: a.FullName, Role: a.Role, Status: a.Status,
		SuspendedReason: a.SuspendedReason, SuspendedAt: venueTime(a.SuspendedAt),
		EmailVerifiedAt: venueTime(a.EmailVerifiedAt), LastLoginAt: venueTime(a.LastLoginAt),
		CreatedAt: a.CreatedAt.In(clock.Jakarta)}
	if phone != "" {
		u.Phone = &phone
	}
	return u
}

// AdminListUsers implements GET /v1/admin/users.
func (h Handler) AdminListUsers(c *gin.Context, q api.AdminListUsersParams) {
	page, err := httpx.ParsePage(q.Page, q.PageSize)
	var items []Account
	var total int
	if err == nil {
		items, total, err = h.s.AdminList(c.Request.Context(),
			AccountFilter{Status: deref(q.Status), Role: deref(q.Role), Q: deref(q.Q)}, page)
	}
	out := api.AdminUserList{Items: []api.AdminUser{}, Page: page.Number, PageSize: page.Size, Total: total}
	for _, a := range items {
		out.Items = append(out.Items, adminUser(a, h.s.MaskedPhone(a.User)))
	}
	done(c, http.StatusOK, out, err)
}

// AdminGetUser implements GET /v1/admin/users/{id}.
func (h Handler) AdminGetUser(c *gin.Context, userID uuid.UUID) {
	a, err := h.s.AdminAccount(c.Request.Context(), userID)
	var phone string
	if err == nil {
		phone, err = h.s.phone(a.User)
	}
	done(c, http.StatusOK, adminUser(a, phone), err)
}

// AdminSuspendUser implements POST /v1/admin/users/{id}/suspend.
func (h Handler) AdminSuspendUser(c *gin.Context, userID uuid.UUID) {
	if in, ok := bind[api.UserSuspend](c); ok {
		a, err := h.s.AdminSuspend(c.Request.Context(), userID, in.Reason)
		done(c, http.StatusOK, adminUser(a, h.s.MaskedPhone(a.User)), err)
	}
}

// AdminReactivateUser implements POST /v1/admin/users/{id}/reactivate.
func (h Handler) AdminReactivateUser(c *gin.Context, userID uuid.UUID) {
	a, err := h.s.AdminReactivate(c.Request.Context(), userID)
	done(c, http.StatusOK, adminUser(a, h.s.MaskedPhone(a.User)), err)
}

// AdminRevokeUserSessions implements POST /v1/admin/users/{id}/revoke-sessions.
func (h Handler) AdminRevokeUserSessions(c *gin.Context, userID uuid.UUID) {
	done(c, http.StatusNoContent, nil, h.s.AdminRevokeSessions(c.Request.Context(), userID))
}
