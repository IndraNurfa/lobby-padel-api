package payment

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// maxNotification bounds the webhook body (LLD 04).
const maxNotification = 64 << 10

// Handler serves the payment endpoints.
type Handler struct{ s *Service }

// NewHandler returns a Handler.
func NewHandler(s *Service) Handler { return Handler{s} }

// StartPayment implements POST /v1/bookings/{id}/payment.
func (h Handler) StartPayment(c *gin.Context, id uuid.UUID) {
	out, err := h.s.Start(c.Request.Context(), id)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, api.Checkout{SnapToken: out.SnapToken, RedirectUrl: out.RedirectURL, ExpiresAt: out.ExpiresAt})
}

// ListPayments implements GET /v1/payments.
func (h Handler) ListPayments(c *gin.Context, q api.ListPaymentsParams) {
	page, err := httpx.ParsePage(q.Page, q.PageSize)
	var items []Item
	var total int
	if err == nil {
		items, total, err = h.s.History(c.Request.Context(), page)
	}
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.PaymentList{Items: []api.Payment{}, Page: page.Number, PageSize: page.Size, Total: total}
	for _, i := range items {
		out.Items = append(out.Items, api.Payment{Id: i.ID, BookingId: i.BookingID, Provider: i.Provider,
			Status: i.Status, Method: i.Method, Amount: i.Amount, CreatedAt: i.CreatedAt, PaidAt: i.PaidAt})
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, out)
}

// Notification implements the Midtrans webhook. It is not part of the client
// contract, so the body is read as sent.
func (h Handler) Notification(c *gin.Context) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxNotification))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpx.Fail(c, problem.New(problem.BadRequest, "The notification is too large."))
			return
		}
		httpx.Fail(c, problem.New(problem.BadRequest, "The notification could not be read."))
		return
	}
	if err := h.s.Notify(c.Request.Context(), raw); err != nil {
		httpx.Fail(c, err)
		return
	}
	// Midtrans stops retrying on any 2xx; the body is for whoever reads its log.
	c.String(http.StatusOK, "OK")
}
