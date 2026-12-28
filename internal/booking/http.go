package booking

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

// Handler serves the booking operations of the contract. The route guard has
// already decided who may call; the service decides which bookings they see.
type Handler struct {
	a *Availability
	s *Service
}

// NewHandler returns a Handler.
func NewHandler(a *Availability, s *Service) Handler { return Handler{a, s} }

// GetAvailability implements GET /v1/availability.
func (h Handler) GetAvailability(c *gin.Context, q api.GetAvailabilityParams) {
	day, slots, err := h.a.Slots(c.Request.Context(), q.Date, q.CourtId)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.Availability{Date: day.String(), Items: []api.Slot{}}
	for _, s := range slots {
		start := s.StartsAt.In(clock.Jakarta)
		out.Items = append(out.Items, api.Slot{CourtId: s.CourtID, Hour: start.Hour(), StartsAt: start, Available: s.Available})
	}
	c.JSON(http.StatusOK, out)
}

func optional[T ~string](v T) *string {
	if v == "" {
		return nil
	}
	s := string(v)
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func booking(v View) api.Booking {
	out := api.Booking{
		Id: v.ID, Court: api.BookingCourt{Id: v.Court.ID, Name: v.Court.Name, Type: v.Court.Type},
		Kind: string(v.Kind), Status: string(v.Status), Phase: optional(v.Phase),
		StartsAt: v.StartsAt, EndsAt: v.EndsAt, Hours: v.Hours, HourlyPrice: v.HourlyPrice,
		TotalAmount: v.TotalAmount, HoldExpiresAt: v.HoldExpiresAt, CreatedAt: v.CreatedAt,
		UserId: v.UserID, CustomerName: v.CustomerName,
		CustomerEmail: optional(v.CustomerEmail), CustomerPhone: optional(v.CustomerPhone),
	}
	if p := v.Payment; p != nil {
		out.Payment = &api.BookingPayment{Id: p.ID, Status: p.Status, Method: p.Method}
	}
	if r := v.Refund; r != nil {
		out.Refund = &api.BookingRefund{Status: r.Status, Amount: r.Amount}
	}
	return out
}

// reply writes a booking, or err as problem+json. Bookings are personal, so
// they are never cached.
func reply(c *gin.Context, status int, v View, err error) {
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, booking(v))
}

// CreateBooking implements POST /v1/bookings.
func (h Handler) CreateBooking(c *gin.Context, p api.CreateBookingParams) {
	var in api.BookingCreate
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	v, err := h.s.Create(c.Request.Context(), p.IdempotencyKey, Request{in.CourtId, in.StartsAt, in.Hours})
	reply(c, http.StatusCreated, v, err)
}

// GetBooking implements GET /v1/bookings/{id}.
func (h Handler) GetBooking(c *gin.Context, id uuid.UUID) {
	v, err := h.s.Get(c.Request.Context(), id)
	reply(c, http.StatusOK, v, err)
}

// AdminGetBooking implements GET /v1/admin/bookings/{id}.
func (h Handler) AdminGetBooking(c *gin.Context, id uuid.UUID) { h.GetBooking(c, id) }

// CancelBooking implements POST /v1/bookings/{id}/cancel.
func (h Handler) CancelBooking(c *gin.Context, id uuid.UUID) {
	v, err := h.s.Cancel(c.Request.Context(), id, "")
	reply(c, http.StatusOK, v, err)
}

// AdminCancelBooking implements POST /v1/admin/bookings/{id}/cancel.
func (h Handler) AdminCancelBooking(c *gin.Context, id uuid.UUID) {
	var in api.BookingCancel
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	v, err := h.s.Cancel(c.Request.Context(), id, in.Reason)
	reply(c, http.StatusOK, v, err)
}

// AdminCreateWalkIn implements POST /v1/admin/bookings/walk-in.
func (h Handler) AdminCreateWalkIn(c *gin.Context) {
	var in api.WalkInCreate
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	v, err := h.s.CreateWalkIn(c.Request.Context(), WalkIn{
		Request:      Request{in.CourtId, in.StartsAt, in.Hours},
		CustomerName: in.CustomerName, CustomerPhone: deref(in.CustomerPhone),
		PaymentMethod: in.PaymentMethod, Confirm: in.Confirm,
	})
	reply(c, http.StatusCreated, v, err)
}

func (h Handler) list(c *gin.Context, f Filter, page, size *int) {
	p, err := httpx.ParsePage(page, size)
	var views []View
	var total int
	if err == nil {
		views, total, err = h.s.List(c.Request.Context(), f, p)
	}
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.BookingList{Items: []api.Booking{}, Page: p.Number, PageSize: p.Size, Total: total}
	for _, v := range views {
		out.Items = append(out.Items, booking(v))
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, out)
}

// ListBookings implements GET /v1/bookings.
func (h Handler) ListBookings(c *gin.Context, q api.ListBookingsParams) {
	h.list(c, Filter{Status: deref(q.Status), Phase: deref(q.Phase), From: deref(q.From), To: deref(q.To)}, q.Page, q.PageSize)
}

// AdminListBookings implements GET /v1/admin/bookings.
func (h Handler) AdminListBookings(c *gin.Context, q api.AdminListBookingsParams) {
	h.list(c, Filter{Status: deref(q.Status), Phase: deref(q.Phase), From: deref(q.From), To: deref(q.To),
		Kind: deref(q.Kind), Customer: deref(q.Q), CourtID: q.CourtId, UserID: q.UserId,
		PaymentStatus: deref(q.PaymentStatus)}, q.Page, q.PageSize)
}
