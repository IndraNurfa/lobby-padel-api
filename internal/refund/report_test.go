package refund_test

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
	"github.com/IndraNurfa/lobby-padel-api/internal/refund"
)

type fixture struct {
	t             *testing.T
	admin         *sql.DB
	store         *db.Store
	h             refund.ReportHandler
	venue, userID uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	d := testdb.Open(t, true)
	store, err := db.Open(context.Background(), d.AppURL, db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f := &fixture{t: t, admin: d.Connect(t, d.AdminURL), store: store, h: refund.NewReportHandler(store)}
	// UTC+9, so a test fails if the session's Asia/Jakarta is used for dates.
	f.venue = f.newVenue("Asia/Jayapura")
	f.userID = uuid.New()
	f.exec(`INSERT INTO users (id, venue_id, email, full_name, password_hash, role, status)
		VALUES ($1,$2,'admin@example.test','a','x','ADMIN','ACTIVE')`, f.userID, f.venue)
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.admin.Exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) newVenue(tz string) uuid.UUID {
	id := uuid.New()
	f.exec(`INSERT INTO venues (id, name, timezone) VALUES ($1,'v',$2)`, id, tz)
	return id
}

type entry struct {
	venue           uuid.UUID
	at, typ, method string
	cash, liability int64
	note            string
}

func (f *fixture) add(e entry) uuid.UUID {
	f.t.Helper()
	if e.venue == uuid.Nil {
		e.venue = f.venue
	}
	id := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO ledger_entries (id, venue_id, entry_type, cash_delta, refund_liability_delta, method, note, occurred_at)
		VALUES ($1,$2,$3,$4,$5,NULLIF($6,''),NULLIF($7,''),$8)`, id, e.venue, e.typ, e.cash, e.liability, e.method, e.note, e.at)
	return id
}

// seed: local (UTC+9) days 1 to 3 December, plus one entry of another venue.
func (f *fixture) seed() {
	f.add(entry{at: "2026-11-30T23:59:59+09:00", typ: "REFUND_OWED", liability: 7000})
	f.add(entry{at: "2026-12-01T00:00:00+09:00", typ: "PAYMENT_RECEIVED", method: "qris", cash: 100000})
	f.add(entry{at: "2026-12-01T23:30:00+09:00", typ: "OFFLINE_PAYMENT_RECORDED", method: "cash", cash: 50000})
	f.add(entry{at: "2026-12-02T10:00:00+09:00", typ: "REFUND_OWED", liability: 100000})
	f.add(entry{at: "2026-12-02T11:00:00+09:00", typ: "REFUND_PAID", method: "qris", cash: -100000, liability: -100000})
	f.add(entry{at: "2026-12-03T00:00:00+09:00", typ: "REFUND_OWED", liability: 25000})
	other := f.newVenue("Asia/Jakarta")
	f.add(entry{venue: other, at: "2026-12-01T12:00:00+09:00", typ: "PAYMENT_RECEIVED", method: "qris", cash: 999, liability: 999})
}

func (f *fixture) call(fn func(*gin.Context)) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	who := auth.Identity{UserID: f.userID, VenueID: f.venue, Role: auth.RoleAdmin, Status: auth.StatusActive}
	c.Request = httptest.NewRequestWithContext(auth.WithIdentity(context.Background(), who), http.MethodGet, "/", nil)
	fn(c)
	c.Writer.WriteHeaderNow()
	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) list(p api.AdminListLedgerParams) api.LedgerList {
	f.t.Helper()
	return decode[api.LedgerList](f.t, f.call(func(c *gin.Context) { f.h.AdminListLedger(c, p) }))
}

func (f *fixture) summary(p api.AdminLedgerSummaryParams) api.LedgerSummary {
	f.t.Helper()
	return decode[api.LedgerSummary](f.t, f.call(func(c *gin.Context) { f.h.AdminLedgerSummary(c, p) }))
}

func ptr[T any](v T) *T { return &v }

func cashes(l api.LedgerList) []int64 {
	out := []int64{}
	for _, e := range l.Items {
		out = append(out, e.CashDelta)
	}
	return out
}

func equal[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("%s = %s, want %s", what, g, w)
	}
}

func TestListLedger(t *testing.T) {
	f := newFixture(t)
	f.seed()

	w := f.call(func(c *gin.Context) { f.h.AdminListLedger(c, api.AdminListLedgerParams{}) })
	all := decode[api.LedgerList](t, w)
	equal(t, "cache", w.Header().Get("Cache-Control"), "no-store")
	equal(t, "newest first", cashes(all), []int64{0, -100000, 0, 50000, 100000, 0})
	equal(t, "page", []int{all.Page, all.PageSize, all.Total}, []int{1, 20, 6})
	first := all.Items[4]
	equal(t, "occurred_at in venue time", first.OccurredAt.Format("2006-01-02T15:04:05Z07:00"), "2026-12-01T00:00:00+09:00")
	if first.Method == nil || *first.Method != "qris" || first.Note != nil || first.BookingId != nil || first.RecordedBy != nil {
		t.Errorf("nullable fields: %+v", first)
	}

	day := f.list(api.AdminListLedgerParams{From: ptr("2026-12-01"), To: ptr("2026-12-01")})
	equal(t, "one local day", cashes(day), []int64{50000, 100000})
	equal(t, "entry_type", f.list(api.AdminListLedgerParams{EntryType: ptr("REFUND_PAID")}).Total, 1)
	equal(t, "method", cashes(f.list(api.AdminListLedgerParams{Method: ptr("qris")})), []int64{-100000, 100000})

	paged := f.list(api.AdminListLedgerParams{Page: ptr(2), PageSize: ptr(4)})
	equal(t, "page 2", cashes(paged), []int64{100000, 0})
	equal(t, "page 2 total", paged.Total, 6)

	empty := f.call(func(c *gin.Context) {
		f.h.AdminListLedger(c, api.AdminListLedgerParams{From: ptr("2027-01-01")})
	})
	if !strings.Contains(empty.Body.String(), `"items":[]`) {
		t.Errorf("empty list: %s", empty.Body)
	}
}

func TestLedgerValidation(t *testing.T) {
	f := newFixture(t)
	bad := ptr("01-12-2026")
	for name, c := range map[string]struct {
		field string
		fn    func(*gin.Context)
	}{
		"list from": {"from", func(c *gin.Context) { f.h.AdminListLedger(c, api.AdminListLedgerParams{From: bad}) }},
		"list to":   {"to", func(c *gin.Context) { f.h.AdminListLedger(c, api.AdminListLedgerParams{To: ptr("0000-01-01")}) }},
		"entry_type": {"entry_type", func(c *gin.Context) {
			f.h.AdminListLedger(c, api.AdminListLedgerParams{EntryType: ptr("NOPE")})
		}},
		"method": {"method", func(c *gin.Context) {
			f.h.AdminListLedger(c, api.AdminListLedgerParams{Method: ptr("a\x00b")})
		}},
		"page_size": {"page_size", func(c *gin.Context) {
			f.h.AdminListLedger(c, api.AdminListLedgerParams{PageSize: ptr(101)})
		}},
		"summary from": {"from", func(c *gin.Context) { f.h.AdminLedgerSummary(c, api.AdminLedgerSummaryParams{From: bad}) }},
		"group_by": {"group_by", func(c *gin.Context) {
			f.h.AdminLedgerSummary(c, api.AdminLedgerSummaryParams{GroupBy: ptr("week")})
		}},
		"export to": {"to", func(c *gin.Context) { f.h.AdminExportLedger(c, api.AdminExportLedgerParams{To: bad}) }},
	} {
		w := f.call(c.fn)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"field":"`+c.field+`"`) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func row(key string, in, paid int64) api.LedgerSummaryRow {
	return api.LedgerSummaryRow{Key: key, CashIn: in, RefundsPaid: paid, NetCash: in - paid}
}

func TestLedgerSummary(t *testing.T) {
	f := newFixture(t)
	f.seed()

	// Days are the venue's; a day where no money moved has no row. Outstanding
	// counts everything up to the end of `to`, also before `from`.
	equal(t, "by day", f.summary(api.AdminLedgerSummaryParams{From: ptr("2026-12-01"), To: ptr("2026-12-02")}),
		api.LedgerSummary{CashIn: 150000, RefundsPaid: 100000, NetCash: 50000, OutstandingRefunds: 7000,
			Rows: []api.LedgerSummaryRow{row("2026-12-01", 150000, 0), row("2026-12-02", 0, 100000)}})

	equal(t, "by method, all time", f.summary(api.AdminLedgerSummaryParams{GroupBy: ptr("method")}),
		api.LedgerSummary{CashIn: 150000, RefundsPaid: 100000, NetCash: 50000, OutstandingRefunds: 32000,
			Rows: []api.LedgerSummaryRow{row("cash", 50000, 0), row("qris", 100000, 100000)}})

	f.add(entry{at: "2026-12-04T09:00:00+09:00", typ: "REFUND_PAID", cash: -5000, liability: -5000})
	equal(t, "no method", f.summary(api.AdminLedgerSummaryParams{From: ptr("2026-12-04"), GroupBy: ptr("method")}).Rows,
		[]api.LedgerSummaryRow{row("unknown", 0, 5000)})

	equal(t, "nothing", f.summary(api.AdminLedgerSummaryParams{To: ptr("2026-01-01")}),
		api.LedgerSummary{Rows: []api.LedgerSummaryRow{}})
}

func TestExportLedger(t *testing.T) {
	f := newFixture(t)
	f.seed()
	notes := map[string]string{
		"=1+1":                  "'=1+1",
		"+62":                   "'+62",
		"-2":                    "'-2",
		"@SUM(A1)":              "'@SUM(A1)",
		"  =1":                  "'  =1",
		"\t=1":                  "'\t'=1",
		"ok;=1":                 "ok;'=1",
		"line\n=1":              "line\n'=1",
		"\uff1d1":               "'\uff1d1",
		"\"=1":                  "'\"=1",
		`said "hi", then left`:  `said "hi", then left`,
		"refund for booking #3": "refund for booking #3",
	}
	ids := map[string]string{}
	for note := range notes {
		ids[f.add(entry{at: "2026-12-10T09:00:00+09:00", typ: "REVERSAL", method: "=cmd", cash: -1, note: note}).String()] = note
	}

	export := func(p api.AdminExportLedgerParams) [][]string {
		w := f.call(func(c *gin.Context) { f.h.AdminExportLedger(c, p) })
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		equal(t, "type", w.Header().Get("Content-Type"), "text/csv; charset=utf-8")
		equal(t, "disposition", w.Header().Get("Content-Disposition"), `attachment; filename="ledger.csv"`)
		equal(t, "cache", w.Header().Get("Cache-Control"), "no-store")
		rows, err := csv.NewReader(w.Body).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	header := []string{"id", "occurred_at", "entry_type", "method", "cash_delta", "refund_liability_delta",
		"booking_id", "payment_id", "refund_id", "recorded_by", "note"}

	rows := export(api.AdminExportLedgerParams{EntryType: ptr("REVERSAL")})
	equal(t, "header", rows[0], header)
	equal(t, "rows", len(rows)-1, len(notes))
	for _, r := range rows[1:] {
		equal(t, "method", r[3], "'=cmd")
		equal(t, "a number stays a number", r[4], "-1")
		equal(t, "note", r[10], notes[ids[r[0]]])
	}

	// Same filters as the list, and no paging.
	one := export(api.AdminExportLedgerParams{From: ptr("2026-12-02"), To: ptr("2026-12-02"), Method: ptr("qris")})
	equal(t, "filtered", len(one), 2)
	equal(t, "row", one[1][1:6], []string{"2026-12-02T11:00:00+09:00", "REFUND_PAID", "qris", "-100000", "-100000"})
	equal(t, "header only", export(api.AdminExportLedgerParams{From: ptr("2027-01-01")}), [][]string{header})
}

func TestCheckInvariant(t *testing.T) {
	f := newFixture(t)
	check := func(wantLiability, wantPending int64) {
		t.Helper()
		liability, pending, err := refund.CheckInvariant(context.Background(), f.store)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "liability, pending", []int64{liability, pending}, []int64{wantLiability, wantPending})
	}
	check(0, 0)

	courtType, court := uuid.New(), uuid.New()
	f.exec(`INSERT INTO court_types (id, venue_id, name, hourly_price) VALUES ($1,$2,'t',1000)`, courtType, f.venue)
	f.exec(`INSERT INTO courts (id, venue_id, court_type_id, name) VALUES ($1,$2,$3,'c')`, court, f.venue, courtType)
	owe := func(status string, amount int64) {
		booking, payment := uuid.New(), uuid.New()
		f.exec(`INSERT INTO bookings (id, venue_id, court_id, kind, status, starts_at, ends_at, hours,
			hourly_price_snapshot, total_amount, customer_name, created_by)
			VALUES ($1,$2,$3,'WALK_IN','CONFIRMED','2026-12-01T10:00:00+07:00','2026-12-01T11:00:00+07:00',1,1000,1000,'n',$4)`,
			booking, f.venue, court, f.userID)
		f.exec(`INSERT INTO payments (id, venue_id, booking_id, provider, status, amount) VALUES ($1,$2,$3,'OFFLINE','PAID',$4)`,
			payment, f.venue, booking, amount)
		f.exec(`INSERT INTO refunds (id, venue_id, booking_id, payment_id, amount, status, reason, reference, resolved_by, resolved_at)
			VALUES ($1,$2,$3,$4,$5,$6,'ADMIN_CANCEL','ref',$7,now())`, uuid.New(), f.venue, booking, payment, amount, status, f.userID)
	}
	owe("REFUND_PENDING", 30000)
	owe("REFUNDED", 4000)
	owe("NOT_ELIGIBLE", 500)
	check(0, 30000)

	f.add(entry{at: "2026-12-02T10:00:00+09:00", typ: "REFUND_OWED", liability: 34000})
	f.add(entry{at: "2026-12-02T11:00:00+09:00", typ: "REFUND_PAID", cash: -4000, liability: -4000})
	check(30000, 30000)
}
