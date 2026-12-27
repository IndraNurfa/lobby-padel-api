package refund

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// ReportHandler serves the ledger endpoints. The route guard lets only admins
// in; every query is limited to the admin's venue.
type ReportHandler struct{ store *db.Store }

// NewReportHandler returns a ReportHandler.
func NewReportHandler(store *db.Store) ReportHandler { return ReportHandler{store} }

var entryTypes = []string{PaymentReceived, OfflinePaymentRecorded, "REFUND_OWED", "REFUND_PAID", "REVERSAL"}

func value(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func invalid(field, message string) problem.FieldError {
	return problem.FieldError{Field: field, Code: "INVALID", Message: message}
}

// newQuery checks the filters that the three ledger endpoints share.
func newQuery(c *gin.Context, from, to, entryType, method *string) (ledgerQuery, []problem.FieldError) {
	q := ledgerQuery{venueID: auth.FromContext(c.Request.Context()).VenueID,
		from: value(from), to: value(to), entryType: value(entryType), method: value(method)}
	var bad []problem.FieldError
	date := func(field, v string) {
		// PostgreSQL has no year 0.
		if d, err := time.Parse(time.DateOnly, v); v != "" && (err != nil || d.Year() < 1) {
			bad = append(bad, invalid(field, "Use YYYY-MM-DD."))
		}
	}
	date("from", q.from)
	date("to", q.to)
	if q.entryType != "" && !slices.Contains(entryTypes, q.entryType) {
		bad = append(bad, invalid("entry_type", "Use "+strings.Join(entryTypes, ", ")+"."))
	}
	// PostgreSQL refuses these bytes, which would turn a bad filter into a 500.
	if !utf8.ValidString(q.method) || strings.ContainsFunc(q.method, unicode.IsControl) {
		bad = append(bad, invalid("method", "Use a payment method."))
	}
	return q, bad
}

func noStore(c *gin.Context) { c.Header("Cache-Control", "no-store") }

// AdminListLedger implements GET /v1/admin/ledger.
func (h ReportHandler) AdminListLedger(c *gin.Context, p api.AdminListLedgerParams) {
	q, bad := newQuery(c, p.From, p.To, p.EntryType, p.Method)
	if bad != nil {
		httpx.Fail(c, problem.Validation(bad...))
		return
	}
	page, err := httpx.ParsePage(p.Page, p.PageSize)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	rows, total, err := listLedger(c.Request.Context(), h.store, q, page.Size, page.Offset())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.LedgerList{Items: []api.LedgerEntry{}, Page: page.Number, PageSize: page.Size, Total: total}
	for _, r := range rows {
		out.Items = append(out.Items, api.LedgerEntry{
			Id: r.ID, EntryType: r.EntryType, CashDelta: r.CashDelta, RefundLiabilityDelta: r.RefundLiabilityDelta,
			Method: r.Method, BookingId: r.BookingID, PaymentId: r.PaymentID, RefundId: r.RefundID,
			RecordedBy: r.RecordedBy, Note: r.Note, OccurredAt: r.OccurredAt,
		})
	}
	noStore(c)
	c.JSON(http.StatusOK, out)
}

// AdminExportLedger implements GET /v1/admin/ledger/export.csv. The file is
// built before anything is sent, so a failure is still a clean error.
func (h ReportHandler) AdminExportLedger(c *gin.Context, p api.AdminExportLedgerParams) {
	q, bad := newQuery(c, p.From, p.To, p.EntryType, p.Method)
	if bad != nil {
		httpx.Fail(c, problem.Validation(bad...))
		return
	}
	rows, err := allLedger(c.Request.Context(), h.store, q)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	body, err := ledgerCSV(rows)
	if err != nil {
		httpx.Fail(c, fmt.Errorf("refund: write csv: %w", err))
		return
	}
	noStore(c)
	c.Header("Content-Disposition", `attachment; filename="ledger.csv"`)
	c.Data(http.StatusOK, "text/csv; charset=utf-8", body)
}

// AdminLedgerSummary implements GET /v1/admin/ledger/summary. The totals are
// the sum of the rows, so the two always agree.
func (h ReportHandler) AdminLedgerSummary(c *gin.Context, p api.AdminLedgerSummaryParams) {
	q, bad := newQuery(c, p.From, p.To, nil, nil)
	var key string
	switch value(p.GroupBy) {
	case "", "day":
		key = byDay
	case "method":
		key = byMethod
	default:
		bad = append(bad, invalid("group_by", "Use day, method."))
	}
	if bad != nil {
		httpx.Fail(c, problem.Validation(bad...))
		return
	}
	rows, err := cashByKey(c.Request.Context(), h.store, q, key)
	var owed int64
	if err == nil {
		owed, err = outstanding(c.Request.Context(), h.store, q)
	}
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.LedgerSummary{Rows: []api.LedgerSummaryRow{}, OutstandingRefunds: owed}
	for _, r := range rows {
		out.CashIn += r.CashIn
		out.RefundsPaid += r.RefundsPaid
		out.Rows = append(out.Rows, api.LedgerSummaryRow{
			Key: r.Key, CashIn: r.CashIn, RefundsPaid: r.RefundsPaid, NetCash: r.CashIn - r.RefundsPaid})
	}
	out.NetCash = out.CashIn - out.RefundsPaid
	noStore(c)
	c.JSON(http.StatusOK, out)
}
