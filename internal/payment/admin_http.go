package payment

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

func venueTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.In(clock.Jakarta)
	return &v
}

func adminPayment(p AdminPayment) api.AdminPayment {
	return api.AdminPayment{CustomerName: present(p.Customer.Name), CustomerEmail: present(p.Customer.Email),
		CustomerPhone: present(p.Customer.Phone),
		Id:            p.ID, BookingId: p.BookingID, Provider: p.Provider, OrderId: p.OrderID,
		Status: p.Status, Method: p.Method, Amount: p.Amount, IsLate: p.IsLate,
		ReviewStatus: p.ReviewStatus, ReviewReason: p.ReviewReason, ReviewNote: p.ReviewNote,
		ReviewedBy: p.ReviewedBy, ReviewedAt: venueTime(p.ReviewedAt),
		CreatedAt: p.CreatedAt.In(clock.Jakarta), PaidAt: venueTime(p.PaidAt)}
}

// present leaves an empty field out of the answer.
func present(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optionalQuery(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// AdminListPayments implements GET /v1/admin/payments.
func (h Handler) AdminListPayments(c *gin.Context, q api.AdminListPaymentsParams) {
	page, err := httpx.ParsePage(q.Page, q.PageSize)
	var items []AdminPayment
	var total int
	if err == nil {
		items, total, err = h.s.AdminList(c.Request.Context(), AdminFilter{
			Status: optionalQuery(q.Status), Provider: optionalQuery(q.Provider),
			ReviewStatus: optionalQuery(q.ReviewStatus), From: optionalQuery(q.From), To: optionalQuery(q.To),
		}, page)
	}
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.AdminPaymentList{Items: []api.AdminPayment{}, Page: page.Number, PageSize: page.Size, Total: total}
	for _, p := range items {
		out.Items = append(out.Items, adminPayment(p))
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, out)
}

// AdminGetPayment implements GET /v1/admin/payments/{id}.
func (h Handler) AdminGetPayment(c *gin.Context, id uuid.UUID) {
	p, history, err := h.s.AdminDetail(c.Request.Context(), id)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.AdminPaymentDetail{Payment: adminPayment(p), History: []api.PaymentHistoryEntry{}}
	for _, e := range history {
		out.History = append(out.History, api.PaymentHistoryEntry{FromStatus: e.FromStatus, ToStatus: e.ToStatus,
			Source: e.Source, MidtransStatus: e.MidtransStatus, Note: e.Note, CreatedAt: e.CreatedAt.In(clock.Jakarta)})
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, out)
}
