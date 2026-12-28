// Package analytics serves the admin dashboard figures (LLD 02 section 5).
package analytics

import (
	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Handler serves the analytics endpoints.
type Handler struct{ store *db.Store }

// NewHandler returns a Handler.
func NewHandler(store *db.Store) Handler { return Handler{store} }

// AdminAnalyticsSummary is not built yet.
func (h Handler) AdminAnalyticsSummary(c *gin.Context, _ api.AdminAnalyticsSummaryParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminAnalyticsBookings is not built yet.
func (h Handler) AdminAnalyticsBookings(c *gin.Context, _ api.AdminAnalyticsBookingsParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminAnalyticsRevenue is not built yet.
func (h Handler) AdminAnalyticsRevenue(c *gin.Context, _ api.AdminAnalyticsRevenueParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminAnalyticsUtilization is not built yet.
func (h Handler) AdminAnalyticsUtilization(c *gin.Context, _ api.AdminAnalyticsUtilizationParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminAnalyticsCancellations is not built yet.
func (h Handler) AdminAnalyticsCancellations(c *gin.Context, _ api.AdminAnalyticsCancellationsParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminAnalyticsPeakHours is not built yet.
func (h Handler) AdminAnalyticsPeakHours(c *gin.Context, _ api.AdminAnalyticsPeakHoursParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}
