// Package auth carries the authenticated identity of a request. The real
// identity provider arrives with the identity module (M5); until one is
// configured every protected route is closed.
package auth

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// RoleAdmin is the administrator role.
const RoleAdmin = "ADMIN"

// Identity is who is calling.
type Identity struct {
	UserID  uuid.UUID
	VenueID uuid.UUID // set for admins
	Role    string
}

// Authenticator resolves the identity of a request.
type Authenticator interface {
	Authenticate(r *http.Request) (Identity, error)
}

type key struct{}

// FromContext returns the identity stored by RequireAdmin.
func FromContext(ctx context.Context) Identity {
	id, _ := ctx.Value(key{}).(Identity)
	return id
}

// RequireAdmin guards every route under prefix. A nil authenticator fails
// closed.
func RequireAdmin(prefix string, a Authenticator) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !strings.HasPrefix(c.FullPath(), prefix) {
			return
		}
		unauthenticated := problem.New(problem.Unauthenticated, "A valid access token is required.")
		if a == nil {
			httpx.Fail(c, unauthenticated)
			return
		}
		id, err := a.Authenticate(c.Request)
		if err != nil {
			httpx.Fail(c, unauthenticated)
			return
		}
		if id.Role != RoleAdmin {
			httpx.Fail(c, problem.New(problem.Forbidden, "Administrator access is required."))
			return
		}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), key{}, id))
	}
}
