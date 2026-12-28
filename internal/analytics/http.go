// Package analytics serves the admin dashboard figures (LLD 02 section 5).
package analytics

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

// Handler serves the analytics endpoints.
type Handler struct {
	repo  Repository
	clock clock.Clock
}

// NewHandler returns a Handler. The clock decides what "today" is when a
// request names no range; without one it is the system clock.
func NewHandler(store *db.Store, clk ...clock.Clock) Handler {
	h := Handler{Repository{store}, clock.System{}}
	if len(clk) > 0 {
		h.clock = clk[0]
	}
	return h
}

// serve checks the query and answers with what build returns for the venue of
// the signed-in admin.
func serve[T any](h Handler, c *gin.Context, q params, build func(context.Context, uuid.UUID, period) (T, error)) {
	ctx := c.Request.Context()
	p, err := parsePeriod(h.clock.Now(), q)
	var out T
	if err == nil {
		out, err = build(ctx, auth.FromContext(ctx).VenueID, p)
	}
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func rate(part, whole int) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole)
}

// AdminAnalyticsSummary implements GET /v1/admin/analytics/summary.
func (h Handler) AdminAnalyticsSummary(c *gin.Context, q api.AdminAnalyticsSummaryParams) {
	serve(h, c, params(q), h.summary)
}

// summary adds up the rows of the other reports, so the totals always agree
// with them.
func (h Handler) summary(ctx context.Context, venueID uuid.UUID, p period) (api.AnalyticsSummary, error) {
	out := api.AnalyticsSummary{From: p.From, To: p.To}
	bookings, err := h.repo.bookings(ctx, venueID, p)
	if err != nil {
		return out, err
	}
	for _, r := range bookings {
		out.BookingsConfirmed += r.Confirmed
		out.BookingsCancelled += r.Cancelled
	}
	if out.HoursBooked, err = h.repo.hoursBooked(ctx, venueID, p); err != nil {
		return out, err
	}
	revenue, err := h.repo.revenue(ctx, venueID, p)
	if err != nil {
		return out, err
	}
	for _, r := range revenue {
		out.CashReceived += r.Received
		out.CashRefunded += r.Refunded
		out.NetCash += r.Net
	}
	cancellations, err := h.repo.cancellations(ctx, venueID, p)
	if err != nil {
		return out, err
	}
	var created, cancelled, expired int
	for _, r := range cancellations {
		created += r.Created
		cancelled += r.Cancelled
		expired += r.Expired
	}
	out.CancellationRate, out.ExpiryRate = rate(cancelled, created), rate(expired, created)
	utilization, err := h.repo.utilization(ctx, venueID, p)
	if err != nil {
		return out, err
	}
	var booked, available int
	for _, r := range utilization {
		booked += r.BookedHours
		available += r.AvailableHours
	}
	out.UtilizationRate = rate(booked, available)
	return out, nil
}

// AdminAnalyticsBookings implements GET /v1/admin/analytics/bookings.
func (h Handler) AdminAnalyticsBookings(c *gin.Context, q api.AdminAnalyticsBookingsParams) {
	serve(h, c, params(q), func(ctx context.Context, venueID uuid.UUID, p period) (api.AnalyticsBookings, error) {
		rows, err := h.repo.bookings(ctx, venueID, p)
		out := api.AnalyticsBookings{From: p.From, To: p.To, Granularity: p.Granularity, Rows: []api.AnalyticsBookingRow{}}
		for _, r := range rows {
			out.Rows = append(out.Rows, api.AnalyticsBookingRow{Period: r.Period, Confirmed: r.Confirmed, Cancelled: r.Cancelled})
		}
		return out, err
	})
}

// AdminAnalyticsRevenue implements GET /v1/admin/analytics/revenue.
func (h Handler) AdminAnalyticsRevenue(c *gin.Context, q api.AdminAnalyticsRevenueParams) {
	serve(h, c, params(q), func(ctx context.Context, venueID uuid.UUID, p period) (api.AnalyticsRevenue, error) {
		rows, err := h.repo.revenue(ctx, venueID, p)
		out := api.AnalyticsRevenue{From: p.From, To: p.To, Granularity: p.Granularity, Rows: []api.AnalyticsRevenueRow{}}
		for _, r := range rows {
			out.Rows = append(out.Rows, api.AnalyticsRevenueRow{Period: r.Period, Received: r.Received, Refunded: r.Refunded, Net: r.Net})
		}
		return out, err
	})
}

// AdminAnalyticsUtilization implements GET /v1/admin/analytics/utilization.
func (h Handler) AdminAnalyticsUtilization(c *gin.Context, q api.AdminAnalyticsUtilizationParams) {
	serve(h, c, params(q), func(ctx context.Context, venueID uuid.UUID, p period) (api.AnalyticsUtilization, error) {
		rows, err := h.repo.utilization(ctx, venueID, p)
		out := api.AnalyticsUtilization{From: p.From, To: p.To, Granularity: p.Granularity, Rows: []api.AnalyticsUtilizationRow{}}
		for _, r := range rows {
			out.Rows = append(out.Rows, api.AnalyticsUtilizationRow{Period: r.Period, CourtId: r.CourtID, CourtName: r.CourtName,
				BookedHours: r.BookedHours, AvailableHours: r.AvailableHours, Rate: rate(r.BookedHours, r.AvailableHours)})
		}
		return out, err
	})
}

// AdminAnalyticsCancellations implements GET /v1/admin/analytics/cancellations.
func (h Handler) AdminAnalyticsCancellations(c *gin.Context, q api.AdminAnalyticsCancellationsParams) {
	serve(h, c, params(q), func(ctx context.Context, venueID uuid.UUID, p period) (api.AnalyticsCancellations, error) {
		rows, err := h.repo.cancellations(ctx, venueID, p)
		out := api.AnalyticsCancellations{From: p.From, To: p.To, Granularity: p.Granularity, Rows: []api.AnalyticsCancellationRow{}}
		for _, r := range rows {
			out.Rows = append(out.Rows, api.AnalyticsCancellationRow{Period: r.Period, Created: r.Created, Cancelled: r.Cancelled,
				Expired: r.Expired, CancellationRate: rate(r.Cancelled, r.Created), ExpiryRate: rate(r.Expired, r.Created)})
		}
		return out, err
	})
}

// AdminAnalyticsPeakHours implements GET /v1/admin/analytics/peak-hours.
func (h Handler) AdminAnalyticsPeakHours(c *gin.Context, q api.AdminAnalyticsPeakHoursParams) {
	serve(h, c, params(q), func(ctx context.Context, venueID uuid.UUID, p period) (api.AnalyticsPeakHours, error) {
		rows, err := h.repo.peakHours(ctx, venueID, p)
		out := api.AnalyticsPeakHours{From: p.From, To: p.To, Granularity: p.Granularity, Rows: []api.AnalyticsPeakRow{}}
		for _, r := range rows {
			out.Rows = append(out.Rows, api.AnalyticsPeakRow{DayType: r.DayType, Hour: r.Hour, Bookings: r.Bookings})
		}
		return out, err
	})
}
