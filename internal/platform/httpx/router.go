package httpx

import (
	"log/slog"
	"net/netip"

	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// RouterOptions configures NewRouter.
type RouterOptions struct {
	Logger         *slog.Logger
	TrustedProxies []netip.Prefix
	MaxBodyBytes   int64 // default 1 MiB
	// Tracing middleware runs right after the request id (so spans can carry
	// it) and before recovery and the access log (so both see the trace ids).
	Tracing []gin.HandlerFunc
}

// NewRouter builds a Gin engine with the standard middleware chain:
// request id, panic recovery, access log, security headers, body limit.
// Unmatched routes return a problem+json 404.
func NewRouter(o RouterOptions) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.HandleMethodNotAllowed = false
	r.RedirectTrailingSlash = false
	r.RedirectFixedPath = false

	proxies := make([]string, 0, len(o.TrustedProxies))
	for _, p := range o.TrustedProxies {
		proxies = append(proxies, p.String())
	}
	// An empty list means no proxy is trusted, so X-Forwarded-For is ignored.
	if err := r.SetTrustedProxies(proxies); err != nil {
		panic("httpx: trusted proxies: " + err.Error())
	}

	limit := o.MaxBodyBytes
	if limit <= 0 {
		limit = 1 << 20
	}
	r.Use(RequestID())
	r.Use(o.Tracing...)
	r.Use(Recover(o.Logger), AccessLog(o.Logger), SecurityHeaders(), MaxBody(limit))
	r.NoRoute(func(c *gin.Context) {
		Fail(c, problem.New(problem.NotFound, "The requested resource does not exist."))
	})
	return r
}
