package app

import (
	"strings"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
)

// routes declares who may call each route. A route missing here is closed.
var routes = map[string]auth.Access{
	"GET /healthz": auth.Public,
	"GET /readyz":  auth.Public,

	// Mounted only when SWAGGER_ENABLED is true, never in production.
	"GET /docs":       auth.Public,
	"GET /docs/*file": auth.Public,

	"GET /v1/venue":        auth.Public,
	"GET /v1/courts":       auth.Public,
	"GET /v1/availability": auth.Public,

	"GET /v1/bookings":             auth.Player,
	"POST /v1/bookings":            auth.Player,
	"GET /v1/bookings/:id":         auth.Player,
	"POST /v1/bookings/:id/cancel": auth.Player,

	"POST /v1/bookings/:id/payment": auth.Player,
	"GET /v1/payments":              auth.Player,
	// Public, protected by the signature Midtrans puts on the body.
	"POST /v1/payments/midtrans/notification": auth.Public,

	"POST /v1/auth/register":        auth.Public,
	"POST /v1/auth/verify-email":    auth.Public,
	"POST /v1/auth/login":           auth.Public,
	"POST /v1/auth/refresh":         auth.Public,
	"POST /v1/auth/password/forgot": auth.Public,
	"POST /v1/auth/password/reset":  auth.Public,

	"POST /v1/auth/resend-verification": auth.SignedIn,
	"POST /v1/auth/logout":              auth.SignedIn,
	"POST /v1/auth/logout-all":          auth.SignedIn,
	"GET /v1/me":                        auth.SignedIn,
	"PATCH /v1/me":                      auth.ActiveUser,
	"POST /v1/me/password":              auth.SignedIn,
	"GET /v1/me/sessions":               auth.SignedIn,
	"DELETE /v1/me/sessions/:id":        auth.SignedIn,
}

func audience(method, route string) (auth.Access, bool) {
	if strings.HasPrefix(route, "/v1/admin/") {
		return auth.Admin, true
	}
	a, ok := routes[method+" "+route]
	return a, ok
}
