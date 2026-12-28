package refund

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/contact"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

// Customers tells who made each booking. The booking module implements it.
type Customers interface {
	Customers(ctx context.Context, bookingIDs []uuid.UUID) (map[uuid.UUID]contact.Contact, error)
}

// Handler serves the refund endpoints.
type Handler struct {
	s   *Service
	who Customers
}

// NewHandler returns a Handler.
func NewHandler(s *Service, who Customers) Handler { return Handler{s, who} }

// views adds who is owed the money, so that the admin can reach them.
func (h Handler) views(ctx context.Context, list ...Refund) ([]api.Refund, error) {
	ids := make([]uuid.UUID, len(list))
	for i, r := range list {
		ids[i] = r.BookingID
	}
	who, err := h.who.Customers(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]api.Refund, len(list))
	for i, r := range list {
		out[i] = view(r)
		c := who[r.BookingID]
		out[i].CustomerName, out[i].CustomerEmail, out[i].CustomerPhone = present(c.Name), present(c.Email), present(c.Phone)
	}
	return out, nil
}

// one answers a single refund.
func (h Handler) one(c *gin.Context, r Refund) {
	out, err := h.views(c.Request.Context(), r)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out[0])
}

// present leaves an empty field out of the answer.
func present(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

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
	views, err := h.views(c.Request.Context(), items...)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out.Items = append(out.Items, views...)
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
	h.one(c, r)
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
	h.one(c, r)
}
