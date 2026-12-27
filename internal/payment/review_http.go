package payment

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

// AdminReviewPayment implements POST /v1/admin/payments/{id}/review.
func (h Handler) AdminReviewPayment(c *gin.Context, id uuid.UUID) {
	var in api.PaymentReview
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	p, err := h.s.Review(c.Request.Context(), id, in.Action, in.Note)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, adminPayment(p))
}
