package ratelimit

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Middleware applies rule to every request on the route, keyed by the value
// subject returns (a user id, or c.ClientIP() for anonymous endpoints).
// Blocked requests get 429 with Retry-After; a FailClosed rule with Redis down
// gets 503. The remaining quota is advertised in X-RateLimit-Remaining.
func (l *Limiter) Middleware(r Rule, subject func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		res, err := l.Check(c.Request.Context(), r, subject(c))
		if err != nil {
			httpx.Fail(c, err)
			return
		}
		if !res.Allowed {
			httpx.Fail(c, problem.RateLimit(res.RetryAfter))
			return
		}
		if !res.Degraded {
			c.Header("X-RateLimit-Remaining", strconv.Itoa(res.Remaining))
		}
		c.Next()
	}
}

// ClientIP is the usual subject for anonymous endpoints. It honours the
// trusted-proxy configuration of the router.
func ClientIP(c *gin.Context) string { return c.ClientIP() }
