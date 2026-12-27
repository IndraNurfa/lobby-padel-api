package refund

import (
	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// ReportHandler serves the ledger endpoints.
type ReportHandler struct{ store *db.Store }

// NewReportHandler returns a ReportHandler.
func NewReportHandler(store *db.Store) ReportHandler { return ReportHandler{store} }

// AdminListLedger is not built yet.
func (h ReportHandler) AdminListLedger(c *gin.Context, _ api.AdminListLedgerParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminExportLedger is not built yet.
func (h ReportHandler) AdminExportLedger(c *gin.Context, _ api.AdminExportLedgerParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}

// AdminLedgerSummary is not built yet.
func (h ReportHandler) AdminLedgerSummary(c *gin.Context, _ api.AdminLedgerSummaryParams) {
	httpx.Fail(c, problem.New(problem.NotFound, "Not built yet."))
}
