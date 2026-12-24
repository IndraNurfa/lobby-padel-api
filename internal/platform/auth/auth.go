// Package auth decides who may call each route. The identity module says who
// the caller is; without it every protected route is closed.
package auth

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Roles and the status that may use everything.
const (
	RoleAdmin    = "ADMIN"
	RolePlayer   = "PLAYER"
	StatusActive = "ACTIVE"
)

// Identity is who is calling. Role and status come from the database.
type Identity struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
	VenueID   uuid.UUID // set for admins
	Role      string
	Status    string
}

// Authenticator resolves the identity of a request.
type Authenticator interface {
	Authenticate(r *http.Request) (Identity, error)
}

// Access is the audience of a route (LLD 04 section 2).
type Access int

// Audiences.
const (
	Public     Access = iota // anyone
	SignedIn                 // any logged-in user, also before verification
	ActiveUser               // verified player or admin
	Player                   // verified player
	Admin                    // verified admin
)

// Allows reports whether a caller may pass. An empty role is anonymous.
func (a Access) Allows(role, status string) bool {
	switch a {
	case Public:
		return true
	case SignedIn:
		return role != ""
	case ActiveUser:
		return role != "" && status == StatusActive
	case Player:
		return role == RolePlayer && status == StatusActive
	case Admin:
		return role == RoleAdmin && status == StatusActive
	default:
		return false
	}
}

type key struct{}

// WithIdentity returns a context carrying the caller. Guard uses it for
// requests; commands that act as a user use it too.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, key{}, id)
}

// FromContext returns the identity of a guarded request.
func FromContext(ctx context.Context) Identity {
	id, _ := ctx.Value(key{}).(Identity)
	return id
}

// Guard enforces the audience of every route. A route without one is closed,
// and so is every protected route when authn is nil.
func Guard(audience func(method, route string) (Access, bool), authn Authenticator) gin.HandlerFunc {
	unauthenticated := problem.New(problem.Unauthenticated, "A valid access token is required.")
	return func(c *gin.Context) {
		if c.FullPath() == "" {
			return // unknown route: the router answers 404
		}
		access, ok := audience(c.Request.Method, c.FullPath())
		if !ok {
			httpx.Fail(c, problem.New(problem.Forbidden, "This route is not available."))
			return
		}
		if access == Public {
			return
		}
		if authn == nil {
			httpx.Fail(c, unauthenticated)
			return
		}
		id, err := authn.Authenticate(c.Request)
		if err != nil {
			// Suspended and unavailable keep their own status.
			var p *problem.Error
			if !errors.As(err, &p) {
				p = unauthenticated
			}
			httpx.Fail(c, p)
			return
		}
		if !access.Allows(id.Role, id.Status) {
			if id.Status != StatusActive && (access != Admin || id.Role == RoleAdmin) {
				httpx.Fail(c, problem.New(problem.EmailNotVerified, "Verify your email address first."))
				return
			}
			httpx.Fail(c, problem.New(problem.Forbidden, "You do not have access to this."))
			return
		}
		c.Request = c.Request.WithContext(WithIdentity(c.Request.Context(), id))
	}
}
