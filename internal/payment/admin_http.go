package payment

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// AdminListPayments is not built yet.
func (h Handler) AdminListPayments(c *gin.Context, _ api.AdminListPaymentsParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminGetPayment is not built yet.
func (h Handler) AdminGetPayment(c *gin.Context, _ uuid.UUID) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}
