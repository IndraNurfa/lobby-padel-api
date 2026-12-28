package refund

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

// Handler serves the refund endpoints.
type Handler struct{ s *Service }

// NewHandler returns a Handler.
func NewHandler(s *Service) Handler { return Handler{s} }

// AdminListRefunds implements GET /v1/admin/refunds.
func (h Handler) AdminListRefunds(c *gin.Context, q api.AdminListRefundsParams) {
	status := ""
	if q.Status != nil {
		status = *q.Status
	}
	page, err := httpx.ParsePage(q.Page, q.PageSize)
	var items []Refund
	var total int
	if err == nil {
		items, total, err = h.s.List(c.Request.Context(), status, page)
	}
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.RefundList{Items: []api.Refund{}, Page: page.Number, PageSize: page.Size, Total: total}
	for _, r := range items {
		out.Items = append(out.Items, view(r))
	}
	c.JSON(http.StatusOK, out)
}

// AdminResolveRefund implements POST /v1/admin/refunds/{id}/resolve.
func (h Handler) AdminResolveRefund(c *gin.Context, id uuid.UUID) {
	var in api.RefundResolve
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	note := ""
	if in.Note != nil {
		note = *in.Note
	}
	r, err := h.s.Resolve(c.Request.Context(), id, in.Reference, note)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, view(r))
}

func view(r Refund) api.Refund {
	return api.Refund{Id: r.ID, BookingId: r.BookingID, PaymentId: r.PaymentID, Amount: r.Amount, Status: r.Status,
		Reason: r.Reason, Reference: r.Reference, Note: r.Note, ResolvedBy: r.ResolvedBy, ResolvedAt: r.ResolvedAt,
		CreatedAt: r.CreatedAt}
}

// AdminReverseRefund implements POST /v1/admin/refunds/{id}/reverse.
func (h Handler) AdminReverseRefund(c *gin.Context, id uuid.UUID) {
	var in api.RefundReverse
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	r, err := h.s.Reverse(c.Request.Context(), id, in.Reason)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, view(r))
}
