package venue

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Handler serves the venue operations of the contract.
type Handler struct{ s *Service }

// NewHandler returns a Handler.
func NewHandler(s *Service) Handler { return Handler{s} }

// reply writes v, or err as problem+json.
func reply(c *gin.Context, status int, v any, err error) {
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(status, v)
}

func hoursDTO(h Hours) api.Hours {
	return api.Hours{Open: fmt.Sprintf("%02d:00", h.Open), Close: fmt.Sprintf("%02d:00", h.Close)}
}

// parseHour accepts HH:00 from 00:00 to 24:00.
func parseHour(s string) (int, bool) {
	if len(s) != 5 || s[2:] != ":00" {
		return 0, false
	}
	n, err := strconv.ParseUint(s[:2], 10, 8)
	return int(n), err == nil && n <= 24
}

func courtDTO(c Court) api.Court {
	return api.Court{Id: c.ID, Name: c.Name, CourtTypeId: c.CourtTypeID, TypeName: c.TypeName,
		HourlyPrice: c.HourlyPrice, IsActive: c.IsActive}
}

func courtList(cs []Court, p httpx.Page, total int) api.CourtList {
	out := api.CourtList{Items: []api.Court{}, Page: p.Number, PageSize: p.Size, Total: total}
	for _, c := range cs {
		out.Items = append(out.Items, courtDTO(c))
	}
	return out
}

func typeDTO(t CourtType) api.CourtType {
	return api.CourtType{Id: t.ID, Name: t.Name, HourlyPrice: t.HourlyPrice, IsActive: t.IsActive}
}

func blockDTO(b Block) api.Block {
	return api.Block{Id: b.ID, CourtId: b.CourtID, Reason: b.Reason,
		StartsAt: b.StartsAt.In(clock.Jakarta), EndsAt: b.EndsAt.In(clock.Jakarta)}
}

func settingsDTO(v Settings) api.VenueSettings {
	return api.VenueSettings{Name: v.Name, Timezone: v.Timezone,
		HoldWindowMinutes: v.HoldWindowMinutes, HoldEndBeforeStartMinutes: v.HoldEndBeforeStartMinutes,
		MinOnlineLeadMinutes: v.MinOnlineLeadMinutes, MaxAdvanceDays: v.MaxAdvanceDays,
		MaxBookingHours: v.MaxBookingHours, MaxUnpaidHolds: v.MaxUnpaidHolds, RefundCutoffHours: v.RefundCutoffHours}
}

// GetVenue implements GET /v1/venue.
func (h Handler) GetVenue(c *gin.Context) {
	v, err := h.s.Settings(c.Request.Context())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	hours, err := h.s.Hours(c.Request.Context(), v.ID)
	out := api.Venue{Name: v.Name, Timezone: v.Timezone, MaxBookingHours: v.MaxBookingHours,
		MaxAdvanceDays: v.MaxAdvanceDays, MinOnlineLeadMinutes: v.MinOnlineLeadMinutes, RefundCutoffHours: v.RefundCutoffHours}
	if d, ok := hours[Weekday]; ok {
		dto := hoursDTO(d)
		out.Weekday = &dto
	}
	if d, ok := hours[Weekend]; ok {
		dto := hoursDTO(d)
		out.Weekend = &dto
	}
	reply(c, http.StatusOK, out, err)
}

// ListCourts implements GET /v1/courts.
func (h Handler) ListCourts(c *gin.Context, q api.ListCourtsParams) {
	p, err := httpx.ParsePage(q.Page, q.PageSize)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	v, err := h.s.Settings(c.Request.Context())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	courts, total, err := h.s.BookableCourts(c.Request.Context(), v.ID, p.Size, p.Offset())
	reply(c, http.StatusOK, courtList(courts, p, total), err)
}

// AdminGetVenue implements GET /v1/admin/venue.
func (h Handler) AdminGetVenue(c *gin.Context) {
	v, err := h.s.Settings(c.Request.Context())
	if err == nil && v.ID != auth.FromContext(c.Request.Context()).VenueID {
		err = notFound("The venue")
	}
	reply(c, http.StatusOK, settingsDTO(v), err)
}

// AdminUpdateVenue implements PATCH /v1/admin/venue.
func (h Handler) AdminUpdateVenue(c *gin.Context) {
	var in api.VenueSettingsUpdate
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	v, err := h.s.ChangeSettings(c.Request.Context(), SettingsChange{
		HoldWindowMinutes: in.HoldWindowMinutes, HoldEndBeforeStartMinutes: in.HoldEndBeforeStartMinutes,
		MinOnlineLeadMinutes: in.MinOnlineLeadMinutes, MaxAdvanceDays: in.MaxAdvanceDays,
		MaxBookingHours: in.MaxBookingHours, MaxUnpaidHolds: in.MaxUnpaidHolds, RefundCutoffHours: in.RefundCutoffHours,
	})
	reply(c, http.StatusOK, settingsDTO(v), err)
}

// AdminPutHours implements PUT /v1/admin/venue/hours/{day_type}.
func (h Handler) AdminPutHours(c *gin.Context, day string) {
	var in api.Hours
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	open, ok1 := parseHour(in.Open)
	closing, ok2 := parseHour(in.Close)
	if !ok1 || !ok2 || open >= closing {
		httpx.Fail(c, problem.Validation(problem.FieldError{Field: "open", Code: "INVALID_HOURS",
			Message: "Use whole hours (HH:00) with open before close."}))
		return
	}
	err := h.s.SetHours(c.Request.Context(), DayType(day), Hours{open, closing})
	reply(c, http.StatusOK, hoursDTO(Hours{open, closing}), err)
}

// AdminListCourtTypes implements GET /v1/admin/court-types.
func (h Handler) AdminListCourtTypes(c *gin.Context, q api.AdminListCourtTypesParams) {
	p, err := httpx.ParsePage(q.Page, q.PageSize)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	types, total, err := h.s.CourtTypes(c.Request.Context(), p)
	out := api.CourtTypeList{Items: []api.CourtType{}, Page: p.Number, PageSize: p.Size, Total: total}
	for _, t := range types {
		out.Items = append(out.Items, typeDTO(t))
	}
	reply(c, http.StatusOK, out, err)
}

// AdminCreateCourtType implements POST /v1/admin/court-types.
func (h Handler) AdminCreateCourtType(c *gin.Context) {
	var in api.CourtTypeCreate
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	t, err := h.s.CreateCourtType(c.Request.Context(), in.Name, in.HourlyPrice)
	reply(c, http.StatusCreated, typeDTO(t), err)
}

// AdminUpdateCourtType implements PATCH /v1/admin/court-types/{id}.
func (h Handler) AdminUpdateCourtType(c *gin.Context, id openapi_types.UUID) {
	var in api.CourtTypeUpdate
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	t, err := h.s.UpdateCourtType(c.Request.Context(), id, in.Name, in.HourlyPrice, in.IsActive)
	reply(c, http.StatusOK, typeDTO(t), err)
}

// AdminListCourts implements GET /v1/admin/courts.
func (h Handler) AdminListCourts(c *gin.Context, q api.AdminListCourtsParams) {
	p, err := httpx.ParsePage(q.Page, q.PageSize)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	courts, total, err := h.s.Courts(c.Request.Context(), p)
	reply(c, http.StatusOK, courtList(courts, p, total), err)
}

// AdminCreateCourt implements POST /v1/admin/courts.
func (h Handler) AdminCreateCourt(c *gin.Context) {
	var in api.CourtCreate
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	court, err := h.s.CreateCourt(c.Request.Context(), in.Name, in.CourtTypeId)
	reply(c, http.StatusCreated, courtDTO(court), err)
}

// AdminUpdateCourt implements PATCH /v1/admin/courts/{id}.
func (h Handler) AdminUpdateCourt(c *gin.Context, id openapi_types.UUID) {
	var in api.CourtUpdate
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	court, err := h.s.UpdateCourt(c.Request.Context(), id, in.Name, in.CourtTypeId, in.IsActive)
	reply(c, http.StatusOK, courtDTO(court), err)
}

// AdminListBlocks implements GET /v1/admin/courts/{id}/blocks.
func (h Handler) AdminListBlocks(c *gin.Context, id openapi_types.UUID, q api.AdminListBlocksParams) {
	p, err := httpx.ParsePage(q.Page, q.PageSize)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	blocks, total, err := h.s.Blocks(c.Request.Context(), id, p)
	out := api.BlockList{Items: []api.Block{}, Page: p.Number, PageSize: p.Size, Total: total}
	for _, b := range blocks {
		out.Items = append(out.Items, blockDTO(b))
	}
	reply(c, http.StatusOK, out, err)
}

// AdminCreateBlock implements POST /v1/admin/courts/{id}/blocks.
func (h Handler) AdminCreateBlock(c *gin.Context, id openapi_types.UUID) {
	var in api.BlockCreate
	if err := httpx.BindJSON(c, &in); err != nil {
		httpx.Fail(c, err)
		return
	}
	b, err := h.s.CreateBlock(c.Request.Context(), id, in.StartsAt, in.EndsAt, in.Reason)
	reply(c, http.StatusCreated, blockDTO(b), err)
}

// AdminDeleteBlock implements DELETE /v1/admin/blocks/{id}.
func (h Handler) AdminDeleteBlock(c *gin.Context, id openapi_types.UUID) {
	if err := h.s.RemoveBlock(c.Request.Context(), id); err != nil {
		httpx.Fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
	c.Writer.WriteHeaderNow()
}
