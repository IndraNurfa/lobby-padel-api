package audit

import (
	"encoding/json"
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
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// ReadHandler serves the audit log and system events endpoints.
type ReadHandler struct{ store *db.Store }

// NewReadHandler returns a ReadHandler.
func NewReadHandler(store *db.Store) ReadHandler { return ReadHandler{store} }

func value(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func invalid(field, message string) problem.FieldError {
	return problem.FieldError{Field: field, Code: "INVALID", Message: message}
}

// checker collects the bad filters of one request.
type checker []problem.FieldError

// text is a free filter. PostgreSQL refuses invalid bytes, which would turn a
// bad filter into a 500.
func (bad *checker) text(field string, v *string) string {
	s := value(v)
	if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		*bad = append(*bad, invalid(field, "Remove the control characters."))
	}
	return s
}

// date is the start of a venue date, moved days later, or nil when not given.
func (bad *checker) date(field string, v *string, days int) *time.Time {
	if value(v) == "" {
		return nil
	}
	d, err := time.ParseInLocation(time.DateOnly, *v, clock.Jakarta)
	// PostgreSQL has no year 0.
	if err != nil || d.Year() < 1 {
		*bad = append(*bad, invalid(field, "Use YYYY-MM-DD."))
		return nil
	}
	t := d.AddDate(0, 0, days)
	return &t
}

// request checks the filters and then the page.
func request(bad checker, page, size *int) (httpx.Page, error) {
	if bad != nil {
		return httpx.Page{}, problem.Validation(bad...)
	}
	return httpx.ParsePage(page, size)
}

// details is the stored JSON object.
func details(raw string) (map[string]any, error) {
	out := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("audit: details: %w", err)
	}
	return out, nil
}

// AdminListAuditLog implements GET /v1/admin/audit-log. It shows the admin's
// venue only.
func (h ReadHandler) AdminListAuditLog(c *gin.Context, p api.AdminListAuditLogParams) {
	ctx := c.Request.Context()
	var bad checker
	q := listQuery{venueID: auth.FromContext(ctx).VenueID, actorID: p.ActorId,
		action: bad.text("action", p.Action), targetType: bad.text("target_type", p.TargetType),
		from: bad.date("from", p.From, 0), to: bad.date("to", p.To, 1)}
	page, err := request(bad, p.Page, p.PageSize)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	rows, total, err := listEntries(ctx, h.store, q, page.Size, page.Offset())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.AuditLogList{Items: []api.AuditLogEntry{}, Page: page.Number, PageSize: page.Size, Total: total}
	for _, r := range rows {
		d, err := details(r.Details)
		if err != nil {
			httpx.Fail(c, err)
			return
		}
		out.Items = append(out.Items, api.AuditLogEntry{
			Id: r.ID, ActorId: r.ActorID, ActorLabel: r.ActorLabel, Action: r.Action, TargetType: r.TargetType,
			TargetId: r.TargetID, Details: d, RequestId: r.RequestID, CreatedAt: r.CreatedAt.In(clock.Jakarta),
		})
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, out)
}

var severities = []string{string(Info), string(Warn), string(Error)}

// AdminListSystemEvents implements GET /v1/admin/system-events. Events have no
// venue (there is one), and their details hold ids and counts only.
func (h ReadHandler) AdminListSystemEvents(c *gin.Context, p api.AdminListSystemEventsParams) {
	var bad checker
	q := listQuery{severity: value(p.Severity), typ: bad.text("type", p.Type),
		from: bad.date("from", p.From, 0), to: bad.date("to", p.To, 1)}
	if q.severity != "" && !slices.Contains(severities, q.severity) {
		bad = append(bad, invalid("severity", "Use "+strings.Join(severities, ", ")+"."))
	}
	page, err := request(bad, p.Page, p.PageSize)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	rows, total, err := listEvents(c.Request.Context(), h.store, q, page.Size, page.Offset())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	out := api.SystemEventList{Items: []api.SystemEvent{}, Page: page.Number, PageSize: page.Size, Total: total}
	for _, r := range rows {
		d, err := details(r.Details)
		if err != nil {
			httpx.Fail(c, err)
			return
		}
		out.Items = append(out.Items, api.SystemEvent{
			Id: r.ID, Severity: r.Severity, Type: r.Type, OccurredAt: r.OccurredAt.In(clock.Jakarta),
			UserId: r.UserID, BookingId: r.BookingID, PaymentId: r.PaymentID, RequestId: r.RequestID, Details: d,
		})
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, out)
}
