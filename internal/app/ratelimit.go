package app

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/ratelimit"
)

const webhookRoute = "/v1/payments/midtrans/notification"

var ruleAPI = ratelimit.Rule{Scope: "api", Limit: 300, Window: time.Minute, OnDown: ratelimit.FailOpen}

// generalLimit caps every /v1 route per account, or per address when
// anonymous (LLD 04 section 5). The webhook has its own limit, and health
// checks are not counted.
func generalLimit(l *ratelimit.Limiter, events *audit.SystemEvents) gin.HandlerFunc {
	return func(c *gin.Context) {
		if route := c.FullPath(); !strings.HasPrefix(route, "/v1/") || route == webhookRoute {
			return
		}
		ctx := c.Request.Context()
		subject := "ip:" + c.ClientIP()
		if id := auth.FromContext(ctx); id.UserID != uuid.Nil {
			subject = "user:" + id.UserID.String()
		}
		res, err := l.Check(ctx, ruleAPI, subject)
		if err != nil {
			httpx.Fail(c, err)
			return
		}
		if !res.Allowed {
			if res.FirstBlock {
				_ = events.Record(ctx, audit.Warn, audit.RateLimitLockout, map[string]any{"scope": ruleAPI.Scope})
			}
			httpx.Fail(c, problem.RateLimit(res.RetryAfter))
		}
	}
}
