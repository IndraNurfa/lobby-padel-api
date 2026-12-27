package payment

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// AdminReviewPayment is not built yet.
func (h Handler) AdminReviewPayment(c *gin.Context, _ uuid.UUID) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}
