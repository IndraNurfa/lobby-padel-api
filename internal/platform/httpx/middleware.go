package httpx

import (
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Fail renders err as problem+json, records the cause for the access log and
// aborts the chain. Handlers call it instead of writing errors themselves.
func Fail(c *gin.Context, err error) {
	ae := problem.Write(c.Writer, err, ID(c))
	_ = c.Error(ae) // kept for the access log; never sent to the client
	c.Abort()
}

// Recover turns a panic into a generic 500 and logs the panic with its stack.
func Recover(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if r := recover(); r != nil {
				log.ErrorContext(c.Request.Context(), "panic recovered",
					"panic", r, "stack", string(debug.Stack()), "route", c.FullPath())
				if !c.Writer.Written() {
					Fail(c, problem.New(problem.Internal, ""))
				} else {
					c.Abort()
				}
			}
		}()
		c.Next()
	}
}

// AccessLog writes one line per request: 5xx at error, 4xx at info and
// everything else (including health checks) at debug. It never logs bodies,
// query strings or headers, and labels unmatched paths "unmatched".
func AccessLog(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		status := c.Writer.Status()
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		level := slog.LevelDebug
		switch {
		case status >= 500:
			level = slog.LevelError
		case status >= 400:
			level = slog.LevelInfo
		}
		attrs := []any{
			"method", c.Request.Method, "route", route, "status", status,
			"duration_ms", time.Since(start).Milliseconds(),
		}
		for _, e := range c.Errors {
			var ae *problem.Error
			if errors.As(e.Err, &ae) && ae.Cause != nil {
				attrs = append(attrs, "error", ae.Cause.Error())
				break
			}
		}
		log.Log(c.Request.Context(), level, "request", attrs...)
	}
}

// SecurityHeaders sets headers every API response should carry.
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Next()
	}
}

// NoStore marks responses as uncacheable. Apply it to authenticated groups.
func NoStore() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

// MaxBody limits request bodies to n bytes.
func MaxBody(n int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, n)
		}
		c.Next()
	}
}
