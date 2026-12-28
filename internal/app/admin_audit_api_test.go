package app

// The admin read endpoints of M9 (audit log, system events, the payment_status
// filter) and the housekeeping that lives outside the housekeeping package.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/notification"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

const (
	auditLog     = "/v1/admin/audit-log"
	systemEvents = "/v1/admin/system-events"
)

// listIDs returns the ids of an admin list, in order, and its total.
func (h *harness) listIDs(path string) ([]string, int) {
	h.t.Helper()
	out := h.call("admin", "GET", path, "", 200)
	ids := []string{}
	for _, i := range items(out) {
		ids = append(ids, i["id"].(string))
	}
	return ids, int(out["total"].(float64))
}

func (h *harness) badFields(path string) []string {
	h.t.Helper()
	out := h.call("admin", "GET", path, "", 422)
	var fields []string
	for _, e := range out["errors"].([]any) {
		fields = append(fields, e.(obj)["field"].(string))
	}
	slices.Sort(fields)
	return fields
}

func (h *harness) auditRow(venue uuid.UUID, actor *uuid.UUID, label, action, targetType, at string) string {
	h.t.Helper()
	id := uuid.NewString()
	h.exec(`INSERT INTO audit_log (id, venue_id, actor_id, actor_label, action, target_type, details, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,'{"reason":"x"}',$7)`, id, venue, actor, label, action, targetType, at)
	return id
}

func TestAdminListAuditLog(t *testing.T) {
	h := newHarness(t)
	// The seeded venue already has its SEED_INIT entry. Sign the admin in to a
	// venue with an empty log, which also shows that entry is not leaked.
	h.venue, h.admin = uuid.New(), uuid.New()
	h.exec(`INSERT INTO venues (id, name) VALUES ($1,'Audited')`, h.venue)
	h.exec(`INSERT INTO users (id, venue_id, email, full_name, password_hash, role, status)
		VALUES ($1,$2,'audited@example.test','Admin','x','ADMIN','ACTIVE')`, h.admin, h.venue)
	h.ids["admin"] = auth.Identity{UserID: h.admin, VenueID: h.venue, Role: auth.RoleAdmin, Status: auth.StatusActive}
	if ids, total := h.listIDs(auditLog); len(ids) != 0 || total != 0 {
		t.Fatalf("empty = %v, %d", ids, total)
	}
	other, otherAdmin := uuid.New(), uuid.New()
	h.exec(`INSERT INTO venues (id, name) VALUES ($1,'Elsewhere')`, other)
	h.exec(`INSERT INTO users (id, venue_id, email, full_name, password_hash, role, status)
		VALUES ($1,$2,'other@example.test','Other','x','ADMIN','ACTIVE')`, otherAdmin, other)
	// Around midnight in the venue: in UTC the first two are both on the 23rd.
	cli := h.auditRow(h.venue, nil, "CLI", "user.create_admin", "user", "2026-12-23T23:59:59+07:00")
	suspend := h.auditRow(h.venue, &h.admin, "ADMIN", "user.suspend", "user", "2026-12-24T00:00:00+07:00")
	court := h.auditRow(h.venue, &h.admin, "ADMIN", "COURT_UPDATED", "court", "2026-12-24T23:59:59+07:00")
	next := h.auditRow(h.venue, &h.admin, "ADMIN", "user.suspend", "user", "2026-12-25T00:00:00+07:00")
	h.auditRow(other, &otherAdmin, "ADMIN", "user.suspend", "user", "2026-12-24T12:00:00+07:00")

	for query, want := range map[string][]string{
		"":                                   {next, court, suspend, cli},
		"?action=user.suspend":               {next, suspend},
		"?action=nothing":                    {},
		"?actor_id=" + h.admin.String():      {next, court, suspend},
		"?actor_id=" + otherAdmin.String():   {},
		"?target_type=court":                 {court},
		"?from=2026-12-24":                   {next, court, suspend},
		"?to=2026-12-23":                     {cli},
		"?from=2026-12-24&to=2026-12-24":     {court, suspend},
		"?action=user.suspend&to=2026-12-24": {suspend},
		"?action=&target_type=&from=&to=":    {next, court, suspend, cli},
		"?action=%27%20OR%201%3D1%20--":      {},
	} {
		if ids, total := h.listIDs(auditLog + query); !slices.Equal(ids, want) || total != len(want) {
			t.Errorf("%q = %v (total %d), want %v", query, ids, total, want)
		}
	}
	if ids, total := h.listIDs(auditLog + "?page=2&page_size=3"); !slices.Equal(ids, []string{cli}) || total != 4 {
		t.Errorf("second page = %v, %d", ids, total)
	}
	if ids, total := h.listIDs(auditLog + "?page=9"); len(ids) != 0 || total != 4 {
		t.Errorf("past the end = %v, %d", ids, total)
	}

	all := items(h.call("admin", "GET", auditLog, "", 200))
	c, s := all[3], all[2]
	if c["actor_id"] != nil || c["actor_label"] != "CLI" || c["target_id"] != nil || c["request_id"] != nil {
		t.Errorf("cli entry = %v", c)
	}
	if s["actor_id"] != h.admin.String() || s["created_at"] != "2026-12-24T00:00:00+07:00" ||
		s["details"].(obj)["reason"] != "x" {
		t.Errorf("suspend entry = %v", s)
	}
}

// What a real admin action records comes back through the endpoint.
func TestAuditLogShowsARealAction(t *testing.T) {
	h := newHarness(t)
	walkIn := h.call("admin", "POST", "/v1/admin/bookings/walk-in",
		walkInBody(h.courts[0], wib(24, 9), `,"customer_phone":"+628123456789","confirm":true`), 201)
	got := items(h.call("admin", "GET", auditLog+"?action=WALK_IN_CREATED", "", 200))
	if len(got) != 1 || got[0]["target_id"] != walkIn["id"] || got[0]["target_type"] != "booking" ||
		got[0]["actor_id"] != h.admin.String() || got[0]["request_id"] == nil {
		t.Fatalf("entry = %v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(raw); strings.Contains(s, "628123456789") || strings.Contains(s, "Budi") {
		t.Errorf("personal data in the audit log: %s", s)
	}
}

func TestAdminReadsRejectBadQueriesAndPlayers(t *testing.T) {
	h := newHarness(t)
	p, _ := h.player()
	for _, path := range []string{auditLog, systemEvents} {
		h.call(p, "GET", path, "", 403)
		h.call("", "GET", path, "", 401)
		if got := h.badFields(path + "?from=24-12-2026&to=0000-01-01"); !slices.Equal(got, []string{"from", "to"}) {
			t.Errorf("%s dates = %v", path, got)
		}
		h.call("admin", "GET", path+"?page=0", "", 422)
		h.call("admin", "GET", path+"?page_size=101", "", 422)
	}
	// PostgreSQL refuses these bytes, which would turn a bad filter into a 500.
	if got := h.badFields(auditLog + "?action=%00&target_type=%ff"); !slices.Equal(got, []string{"action", "target_type"}) {
		t.Errorf("audit text = %v", got)
	}
	if got := h.badFields(systemEvents + "?severity=info&type=%00"); !slices.Equal(got, []string{"severity", "type"}) {
		t.Errorf("event filters = %v", got)
	}
	h.call("admin", "GET", auditLog+"?actor_id=nope", "", 400)
}

func (h *harness) eventRow(severity, typ, at string) string {
	h.t.Helper()
	id := uuid.NewString()
	h.exec(`INSERT INTO system_events (id, severity, type, occurred_at, details) VALUES ($1,$2,$3,$4,'{"count":2}')`,
		id, severity, typ, at)
	return id
}

func TestAdminListSystemEvents(t *testing.T) {
	h := newHarness(t)
	if ids, total := h.listIDs(systemEvents); len(ids) != 0 || total != 0 {
		t.Fatalf("empty = %v, %d", ids, total)
	}
	before := h.eventRow("INFO", "WEBHOOK_RECEIVED", "2026-12-23T23:59:59+07:00")
	warn := h.eventRow("WARN", "PAYMENT_LATE", "2026-12-24T00:00:00+07:00")
	bad := h.eventRow("ERROR", "OUTBOX_STUCK", "2026-12-24T23:59:59+07:00")
	next := h.eventRow("WARN", "RATE_LIMIT_LOCKOUT", "2026-12-25T00:00:00+07:00")

	for query, want := range map[string][]string{
		"":                                 {next, bad, warn, before},
		"?severity=WARN":                   {next, warn},
		"?type=OUTBOX_STUCK":               {bad},
		"?type=NOTHING":                    {},
		"?severity=WARN&type=PAYMENT_LATE": {warn},
		"?from=2026-12-24":                 {next, bad, warn},
		"?to=2026-12-23":                   {before},
		"?from=2026-12-24&to=2026-12-24":   {bad, warn},
		"?severity=&type=&from=&to=":       {next, bad, warn, before},
	} {
		if ids, total := h.listIDs(systemEvents + query); !slices.Equal(ids, want) || total != len(want) {
			t.Errorf("%q = %v (total %d), want %v", query, ids, total, want)
		}
	}
	if ids, total := h.listIDs(systemEvents + "?page=2&page_size=3"); !slices.Equal(ids, []string{before}) || total != 4 {
		t.Errorf("second page = %v, %d", ids, total)
	}

	user, booking, payment := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.exec(`UPDATE system_events SET user_id=$2, booking_id=$3, payment_id=$4, request_id='req-1', trace_id='tr-1'
		WHERE id=$1`, next, user, booking, payment)
	all := items(h.call("admin", "GET", systemEvents, "", 200))
	n, b := all[0], all[1]
	if n["user_id"] != user || n["booking_id"] != booking || n["payment_id"] != payment || n["request_id"] != "req-1" ||
		n["occurred_at"] != "2026-12-25T00:00:00+07:00" || n["details"].(obj)["count"] != 2.0 {
		t.Errorf("event = %v", n)
	}
	if b["user_id"] != nil || b["booking_id"] != nil || b["payment_id"] != nil || b["request_id"] != nil {
		t.Errorf("bare event = %v", b)
	}
}

// Events written by real requests carry no secret and no personal data.
func TestSystemEventsOfAPaymentHoldNoSecret(t *testing.T) {
	h := newHarness(t)
	o := h.paid(0)
	forged := midtransNote(o, "settlement", o.amount)
	forged["signature_key"] = "forged-signature-value"
	h.notify(forged, 401)

	out := h.call("admin", "GET", systemEvents, "", 200)
	if len(items(out)) < 2 {
		t.Fatalf("events = %v", out)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	signed := midtransNote(o, "settlement", o.amount)["signature_key"].(string)
	for _, secret := range []string{signed, "forged-signature-value", "test-signature", "@example.test", "snap"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("%q is exposed: %s", secret, raw)
		}
	}
}

// bookingsBy returns the ids of an admin booking list and its total.
func (h *harness) bookingsBy(status string) ([]string, int) {
	h.t.Helper()
	ids, total := h.listIDs("/v1/admin/bookings?payment_status=" + status)
	slices.Sort(ids)
	return ids, total
}

func TestAdminBookingsByPaymentStatus(t *testing.T) {
	h := newHarness(t)
	paid, pending := h.paid(0), h.pay(1)
	p, _ := h.player()
	unpaid := h.book(p, h.courts[2], wib(27, 10), 1, 201, "")["id"].(string)
	// A retried booking: the older attempt failed, the latest is pending.
	retried := h.pay(3)
	h.exec(`INSERT INTO payments (id, venue_id, booking_id, provider, order_id, status, amount, created_at, updated_at)
		SELECT $2, venue_id, booking_id, provider, 'older', 'FAILED', amount, created_at - interval '1 hour', updated_at
		FROM payments WHERE id=$1`, retried.payment, uuid.NewString())

	sorted := func(ids ...string) []string { slices.Sort(ids); return append([]string{}, ids...) }
	for status, want := range map[string][]string{
		"PAID":      sorted(paid.booking),
		"PENDING":   sorted(pending.booking, retried.booking),
		"FAILED":    {},
		"EXPIRED":   {},
		"CANCELLED": {},
		"":          sorted(paid.booking, pending.booking, unpaid, retried.booking),
	} {
		if ids, total := h.bookingsBy(status); !slices.Equal(ids, want) || total != len(want) {
			t.Errorf("%q = %v (total %d), want %v", status, ids, total, want)
		}
	}
	// It combines with the other filters and pages.
	if ids, total := h.bookingsBy("PENDING&court_id=" + h.courts[1]); !slices.Equal(ids, []string{pending.booking}) || total != 1 {
		t.Errorf("by court = %v, %d", ids, total)
	}
	if ids, total := h.bookingsBy("PENDING&page=2&page_size=1"); len(ids) != 1 || total != 2 {
		t.Errorf("second page = %v, %d", ids, total)
	}
	// The same "latest" as the summary shown in the list.
	for _, b := range items(h.call("admin", "GET", "/v1/admin/bookings?payment_status=PENDING", "", 200)) {
		if b["payment"].(obj)["status"] != "PENDING" {
			t.Errorf("summary = %v", b["payment"])
		}
	}
	// Ties in time break by id, as in the summary.
	h.exec(`INSERT INTO payments (id, venue_id, booking_id, provider, order_id, status, amount, created_at, updated_at)
		SELECT 'ffffffff-ffff-7fff-bfff-ffffffffffff', venue_id, booking_id, provider, 'tied', 'EXPIRED', amount, created_at, updated_at
		FROM payments WHERE id=$1`, pending.payment)
	if ids, _ := h.bookingsBy("EXPIRED"); !slices.Equal(ids, []string{pending.booking}) {
		t.Errorf("tie = %v", ids)
	}
	if got := h.badFields("/v1/admin/bookings?payment_status=paid"); !slices.Equal(got, []string{"payment_status"}) {
		t.Errorf("fields = %v", got)
	}
}

// appStore is a connection as the application role.
func (h *harness) appStore() *db.Store {
	h.t.Helper()
	store, err := db.Open(context.Background(), h.env["DATABASE_URL"], db.Options{})
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = store.Close() })
	return store
}

// purge_system_events removes only events older than 180 days, over more than
// one batch, and records how many went.
func TestPurgeSystemEventsKeepsRecentOnes(t *testing.T) {
	h := newHarness(t)
	now := h.clk.Now()
	add := func(n int, typ string, at time.Time) {
		h.exec(`INSERT INTO system_events (id, severity, type, occurred_at)
			SELECT gen_random_uuid(), 'INFO', $2, $3 FROM generate_series(1,$1)`, n, typ, at)
	}
	const keep = 180 * 24 * time.Hour
	add(1001, "OLD", now.Add(-keep-time.Second))
	add(1, "EDGE", now.Add(-keep))
	add(1, "YOUNG", now.Add(-time.Hour))
	h.auditRow(h.venue, &h.admin, "ADMIN", "x", "user", "2020-01-01T00:00:00Z") // never purged
	entries := h.count("audit_log")

	if err := audit.NewSystemEvents(h.appStore(), h.clk).Purge(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := h.scalar(`SELECT string_agg(type, ',' ORDER BY occurred_at) FROM system_events`); got != "EDGE,YOUNG,SYSTEM_EVENTS_PURGED" {
		t.Errorf("left = %s", got)
	}
	if got := h.scalar(`SELECT details->>'count' FROM system_events WHERE type='SYSTEM_EVENTS_PURGED'`); got != "1001" {
		t.Errorf("count = %s", got)
	}
	if got := h.count("audit_log"); got != entries {
		t.Errorf("audit entries = %s, want %s", got, entries)
	}
}

// email_quota_check counts only what was sent in the last 24 hours.
func TestEmailQuotaCountsOnlyRecentSentMail(t *testing.T) {
	h := newHarness(t)
	now := h.clk.Now()
	add := func(n int, status string, at *time.Time) {
		h.exec(`INSERT INTO email_deliveries (id, template, dedupe_key, status, sent_at)
			SELECT gen_random_uuid(), 't', gen_random_uuid()::text, $2, $3 FROM generate_series(1,$1)`, n, status, at)
	}
	old, recent := now.Add(-24*time.Hour), now.Add(-23*time.Hour)
	add(400, "SENT", &recent)
	add(50, "SENT", &old)
	add(50, "QUEUED", nil)
	add(50, "FAILED", nil)

	store := h.appStore()
	mail := notification.NewService(notification.Config{Store: store, Clock: h.clk,
		Events: audit.NewSystemEvents(store, h.clk)})
	check := func(want string) {
		t.Helper()
		if err := mail.CheckQuota(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := h.count("system_events WHERE type='EMAIL_QUOTA_HIGH'"); got != want {
			t.Errorf("warnings = %s, want %s", got, want)
		}
	}
	check("0")
	add(1, "SENT", &recent)
	check("1")
	if got := h.count("email_deliveries"); got != "551" {
		t.Errorf("the check must delete nothing: %s deliveries left", got)
	}
}
