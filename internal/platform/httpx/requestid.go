// Package httpx is the HTTP platform layer: router construction, middleware,
// error rendering, health endpoints and the graceful-shutdown server.
package httpx

import (
	"regexp"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/logging"
)

// HeaderRequestID carries the request id on requests and responses.
const HeaderRequestID = "X-Request-Id"

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// NewRequestID returns a random UUIDv4 (crypto/rand under the hood).
func NewRequestID() string { return uuid.NewString() }

// RequestID uses the client's X-Request-Id when it is a valid UUID, otherwise
// generates one. The id is echoed in the response and stored in the context so
// logs, errors and jobs carry it.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(HeaderRequestID)
		if !uuidRE.MatchString(id) {
			id = NewRequestID()
		}
		c.Header(HeaderRequestID, id)
		c.Request = c.Request.WithContext(logging.WithRequestID(c.Request.Context(), id))
		c.Next()
	}
}

// ID returns the request id for the current request.
func ID(c *gin.Context) string { return logging.RequestID(c.Request.Context()) }
