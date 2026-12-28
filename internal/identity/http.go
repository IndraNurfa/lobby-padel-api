package identity

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

// Authenticator adapts the service to the route guard.
type Authenticator struct{ S *Service }

var _ auth.Authenticator = Authenticator{}

// Authenticate reads the bearer token of a request.
func (a Authenticator) Authenticate(r *http.Request) (auth.Identity, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return auth.Identity{}, errUnauthenticated
	}
	return a.S.Authenticate(r.Context(), token)
}

// Handler serves the auth and account operations of the contract.
type Handler struct{ s *Service }

// NewHandler returns a Handler.
func NewHandler(s *Service) Handler { return Handler{s} }

// done writes status with an optional body, or err as problem+json.
func done(c *gin.Context, status int, v any, err error) {
	switch {
	case err != nil:
		httpx.Fail(c, err)
	case v == nil:
		c.Status(status)
		c.Writer.WriteHeaderNow()
	default:
		// Tokens and profiles must never be cached.
		c.Header("Cache-Control", "no-store")
		c.JSON(status, v)
	}
}

// bind reads the body, answering the error itself.
func bind[T any](c *gin.Context) (T, bool) {
	var v T
	if err := httpx.BindJSON(c, &v); err != nil {
		httpx.Fail(c, err)
		return v, false
	}
	return v, true
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (h Handler) profile(u User) api.Profile {
	p := api.Profile{Id: u.ID, Email: openapi_types.Email(u.Email), FullName: u.FullName,
		Role: api.ProfileRole(u.Role), Status: api.ProfileStatus(u.Status)}
	if m := h.s.MaskedPhone(u); m != "" {
		p.Phone = &m
	}
	return p
}

func (h Handler) pair(t Tokens) api.TokenPair {
	return api.TokenPair{AccessToken: t.Access, AccessExpiresAt: t.AccessExpiresAt,
		RefreshToken: t.Refresh, RefreshExpiresAt: t.RefreshExpiresAt, User: h.profile(t.User)}
}

// request bodies are read as plain strings so the service, not the decoder,
// reports field errors.
type credentials struct {
	Email    string  `json:"email"`
	Password string  `json:"password"`
	FullName string  `json:"full_name"`
	Phone    *string `json:"phone"`
}

// Register implements POST /v1/auth/register.
func (h Handler) Register(c *gin.Context) {
	in, ok := bind[credentials](c)
	if !ok {
		return
	}
	err := h.s.Register(c.Request.Context(), Registration{Email: in.Email, FullName: in.FullName,
		Password: in.Password, Phone: deref(in.Phone)}, c.ClientIP())
	done(c, http.StatusAccepted, nil, err)
}

// VerifyEmail implements POST /v1/auth/verify-email.
func (h Handler) VerifyEmail(c *gin.Context) {
	if in, ok := bind[api.TokenRequest](c); ok {
		done(c, http.StatusNoContent, nil, h.s.VerifyEmail(c.Request.Context(), in.Token, c.ClientIP()))
	}
}

// ResendVerification implements POST /v1/auth/resend-verification.
func (h Handler) ResendVerification(c *gin.Context) {
	id := auth.FromContext(c.Request.Context())
	done(c, http.StatusAccepted, nil, h.s.ResendVerification(c.Request.Context(), id.UserID))
}

// Login implements POST /v1/auth/login.
func (h Handler) Login(c *gin.Context) {
	in, ok := bind[struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}](c)
	if !ok {
		return
	}
	t, err := h.s.Login(c.Request.Context(), in.Email, in.Password,
		Client{IP: c.ClientIP(), UserAgent: c.Request.UserAgent()})
	done(c, http.StatusOK, h.pair(t), err)
}

// Refresh implements POST /v1/auth/refresh.
func (h Handler) Refresh(c *gin.Context) {
	if in, ok := bind[api.RefreshRequest](c); ok {
		t, err := h.s.Refresh(c.Request.Context(), in.RefreshToken)
		done(c, http.StatusOK, h.pair(t), err)
	}
}

// Logout implements POST /v1/auth/logout.
func (h Handler) Logout(c *gin.Context) {
	ctx := c.Request.Context()
	done(c, http.StatusNoContent, nil, h.s.Logout(ctx, auth.FromContext(ctx)))
}

// LogoutAll implements POST /v1/auth/logout-all.
func (h Handler) LogoutAll(c *gin.Context) {
	ctx := c.Request.Context()
	done(c, http.StatusNoContent, nil, h.s.LogoutAll(ctx, auth.FromContext(ctx)))
}

// ForgotPassword implements POST /v1/auth/password/forgot.
func (h Handler) ForgotPassword(c *gin.Context) {
	in, ok := bind[struct {
		Email string `json:"email"`
	}](c)
	if ok {
		done(c, http.StatusAccepted, nil, h.s.ForgotPassword(c.Request.Context(), in.Email, c.ClientIP()))
	}
}

// ResetPassword implements POST /v1/auth/password/reset.
func (h Handler) ResetPassword(c *gin.Context) {
	if in, ok := bind[api.ResetPasswordRequest](c); ok {
		done(c, http.StatusNoContent, nil, h.s.ResetPassword(c.Request.Context(), in.Token, in.NewPassword, c.ClientIP()))
	}
}

// GetMe implements GET /v1/me.
func (h Handler) GetMe(c *gin.Context) {
	ctx := c.Request.Context()
	u, err := h.s.Profile(ctx, auth.FromContext(ctx).UserID)
	done(c, http.StatusOK, h.profile(u), err)
}

// UpdateMe implements PATCH /v1/me.
func (h Handler) UpdateMe(c *gin.Context) {
	if in, ok := bind[api.ProfileUpdate](c); ok {
		ctx := c.Request.Context()
		u, err := h.s.UpdateProfile(ctx, auth.FromContext(ctx).UserID, in.FullName, in.Phone)
		done(c, http.StatusOK, h.profile(u), err)
	}
}

// ChangePassword implements POST /v1/me/password.
func (h Handler) ChangePassword(c *gin.Context) {
	if in, ok := bind[api.ChangePasswordRequest](c); ok {
		ctx := c.Request.Context()
		done(c, http.StatusNoContent, nil,
			h.s.ChangePassword(ctx, auth.FromContext(ctx), in.CurrentPassword, in.NewPassword))
	}
}

// ListSessions implements GET /v1/me/sessions.
func (h Handler) ListSessions(c *gin.Context) {
	ctx := c.Request.Context()
	id := auth.FromContext(ctx)
	sessions, err := h.s.Sessions(ctx, id.UserID)
	out := api.SessionList{Items: []api.Session{}}
	for _, s := range sessions {
		out.Items = append(out.Items, api.Session{Id: s.ID, UserAgent: s.UserAgent,
			CreatedAt: s.CreatedAt, LastUsedAt: s.LastUsedAt, Current: s.ID == id.SessionID})
	}
	done(c, http.StatusOK, out, err)
}

// RevokeSession implements DELETE /v1/me/sessions/{id}.
func (h Handler) RevokeSession(c *gin.Context, sessionID openapi_types.UUID) {
	ctx := c.Request.Context()
	done(c, http.StatusNoContent, nil, h.s.RevokeSession(ctx, auth.FromContext(ctx).UserID, sessionID))
}
