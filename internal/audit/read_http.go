package audit

import (
	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// ReadHandler serves the audit log and system events endpoints.
type ReadHandler struct{ store *db.Store }

// NewReadHandler returns a ReadHandler.
func NewReadHandler(store *db.Store) ReadHandler { return ReadHandler{store} }

// AdminListAuditLog is not built yet.
func (h ReadHandler) AdminListAuditLog(c *gin.Context, _ api.AdminListAuditLogParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminListSystemEvents is not built yet.
func (h ReadHandler) AdminListSystemEvents(c *gin.Context, _ api.AdminListSystemEventsParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}
