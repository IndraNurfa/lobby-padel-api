package metrics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func scrape(t *testing.T, h http.Handler) string {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), "GET", "/metrics", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	b, _ := io.ReadAll(rec.Body)
	if rec.Code != 200 {
		t.Fatalf("scrape status %d", rec.Code)
	}
	return string(b)
}

func TestHTTPMetricsUseRouteTemplates(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	reg := Registry()
	m := NewHTTP(reg)
	r := gin.New()
	r.Use(m.Middleware())
	r.GET("/v1/bookings/:id", func(c *gin.Context) { c.Status(200) })
	r.GET("/v1/boom", func(c *gin.Context) { c.Status(500) })

	for _, p := range []string{"/v1/bookings/aaa", "/v1/bookings/bbb", "/v1/boom", "/random/user/4711/path"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), "GET", p, nil))
	}
	out := scrape(t, Handler(reg))

	for _, want := range []string{
		`http_requests_total{method="GET",route="/v1/bookings/:id",status_class="2xx"} 2`,
		`http_requests_total{method="GET",route="/v1/boom",status_class="5xx"} 1`,
		`http_requests_total{method="GET",route="unmatched",status_class="4xx"} 1`,
		`http_request_duration_seconds_count{method="GET",route="/v1/bookings/:id",status_class="2xx"} 2`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, grep(out, "http_request"))
		}
	}
	for _, leak := range []string{"aaa", "bbb", "4711"} {
		if strings.Contains(out, leak) {
			t.Errorf("raw path segment %q leaked into labels", leak)
		}
	}
	if !strings.Contains(out, "go_goroutines") || !strings.Contains(out, "process_") {
		t.Error("go and process collectors missing")
	}
}

func grep(s, sub string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func TestDBPoolMetrics(t *testing.T) {
	reg := Registry()
	st := PoolStats{InUse: 3, WaitDuration: 1500 * time.Millisecond}
	RegisterDBPool(reg, func() PoolStats { return st })
	out := scrape(t, Handler(reg))
	if !strings.Contains(out, "db_pool_in_use 3") || !strings.Contains(out, "db_pool_wait_seconds_total 1.5") {
		t.Errorf("pool metrics wrong:\n%s", grep(out, "db_pool"))
	}
	st = PoolStats{InUse: 7, WaitDuration: 2 * time.Second}
	if out = scrape(t, Handler(reg)); !strings.Contains(out, "db_pool_in_use 7") {
		t.Error("must reflect live values on each scrape")
	}
}
