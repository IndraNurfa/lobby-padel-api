package booking

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

// Handler serves the booking operations of the contract.
type Handler struct{ a *Availability }

// NewHandler returns a Handler.
func NewHandler(a *Availability) Handler { return Handler{a} }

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
