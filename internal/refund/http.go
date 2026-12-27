package refund

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Handler serves the refund endpoints.
type Handler struct{}

// AdminListRefunds is not built yet.
func (h Handler) AdminListRefunds(c *gin.Context, _ api.AdminListRefundsParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminResolveRefund is not built yet.
func (h Handler) AdminResolveRefund(c *gin.Context, _ uuid.UUID) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}
