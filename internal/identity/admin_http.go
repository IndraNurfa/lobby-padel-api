package identity

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// AdminListUsers is not built yet.
func (h Handler) AdminListUsers(c *gin.Context, _ api.AdminListUsersParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminGetUser is not built yet.
func (h Handler) AdminGetUser(c *gin.Context, _ uuid.UUID) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminSuspendUser is not built yet.
func (h Handler) AdminSuspendUser(c *gin.Context, _ uuid.UUID) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminReactivateUser is not built yet.
func (h Handler) AdminReactivateUser(c *gin.Context, _ uuid.UUID) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminRevokeUserSessions is not built yet.
func (h Handler) AdminRevokeUserSessions(c *gin.Context, _ uuid.UUID) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}
