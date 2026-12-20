package tracing

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/logging"
)

func setup(t *testing.T, env string) (*gin.Engine, *tracetest.InMemoryExporter, *bytes.Buffer) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := Setup(context.Background(), Options{Service: "api", Version: "test", Env: env, Exporter: exp})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })

	var buf bytes.Buffer
	log := logging.New(&buf, logging.Options{Level: slog.LevelDebug, Service: "api"})
	r := httpx.NewRouter(httpx.RouterOptions{Logger: log, Tracing: []gin.HandlerFunc{Middleware("api"), Bridge(httpx.ID)}})
	return r, exp, &buf
}

func request(r http.Handler, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, target, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestSpanPerRequestNamedByRouteTemplate(t *testing.T) {
	r, exp, _ := setup(t, "development")
	r.GET("/v1/bookings/:id", func(c *gin.Context) { c.Status(200) })
	request(r, "GET", "/v1/bookings/8c1f2b3a-0000-0000-0000-000000000001", nil)
	request(r, "GET", "/no/such/4711", nil)

	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("want 2 spans, got %d", len(spans))
	}
	names := []string{spans[0].Name, spans[1].Name}
	if names[0] != "GET /v1/bookings/:id" || names[1] != "GET unmatched" {
		t.Errorf("span names must use route templates: %v", names)
	}
}

// Span attributes must carry no personal data: no query string, no raw path
// with identifiers, no headers.
func TestSpansCarryNoPersonalData(t *testing.T) {
	r, exp, _ := setup(t, "development")
	r.GET("/v1/users/:id", func(c *gin.Context) { c.Status(200) })
	request(r, "GET", "/v1/users/u-4711?email=dina@example.test&token=hunter2-token", map[string]string{
		"Authorization": "Bearer hunter2-bearer", "Cookie": "session=hunter2-cookie", "User-Agent": "UA-hunter2",
	})
	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans: %d", len(spans))
	}
	for _, a := range spans[0].Attributes {
		v := a.Value.String()
		for _, leak := range []string{"dina", "example.test", "hunter2", "u-4711", "token="} {
			if strings.Contains(v, leak) {
				t.Errorf("attribute %s=%q leaks %q", a.Key, v, leak)
			}
		}
	}
}

func TestLogLinesCarryTraceAndRequestIDs(t *testing.T) {
	r, exp, logs := setup(t, "development")
	r.GET("/x", func(c *gin.Context) {
		slog.New(logging.New(logs, logging.Options{Level: slog.LevelDebug, Service: "api"}).Handler()).
			InfoContext(c.Request.Context(), "inside handler")
		c.Status(200)
	})
	rec := request(r, "GET", "/x", nil)
	span := exp.GetSpans()[0]
	traceID := span.SpanContext.TraceID().String()

	var seen int
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var m map[string]any
		_ = json.Unmarshal([]byte(line), &m)
		if m["msg"] == "inside handler" || m["msg"] == "request" {
			seen++
			if m["trace_id"] != traceID || m["span_id"] == nil || m["request_id"] != rec.Header().Get("X-Request-Id") {
				t.Errorf("log line lacks correlation ids: %v (want trace %s)", m, traceID)
			}
		}
	}
	if seen != 2 {
		t.Errorf("expected handler and access log lines, saw %d: %s", seen, logs.String())
	}
	var gotReqID string
	for _, a := range span.Attributes {
		if a.Key == "request.id" {
			gotReqID = a.Value.AsString()
		}
	}
	if gotReqID != rec.Header().Get("X-Request-Id") {
		t.Errorf("span request.id = %q, response header %q", gotReqID, rec.Header().Get("X-Request-Id"))
	}
}

func TestIncomingTraceContextIsContinued(t *testing.T) {
	r, exp, _ := setup(t, "development")
	r.GET("/x", func(c *gin.Context) { c.Status(200) })
	const parent = "4bf92f3577b34da6a3ce929d0e0e4736"
	request(r, "GET", "/x", map[string]string{"Traceparent": "00-" + parent + "-00f067aa0ba902b7-01"})
	if got := exp.GetSpans()[0].SpanContext.TraceID().String(); got != parent {
		t.Errorf("trace id %s, want the caller's %s", got, parent)
	}
}

func TestServerErrorsMarkSpanAsError(t *testing.T) {
	r, exp, _ := setup(t, "development")
	r.GET("/boom", func(c *gin.Context) { c.Status(500) })
	request(r, "GET", "/boom", nil)
	if exp.GetSpans()[0].Status.Code.String() != "Error" {
		t.Errorf("5xx span status: %v", exp.GetSpans()[0].Status)
	}
}

func TestSampleRatio(t *testing.T) {
	for env, want := range map[string]float64{"production": 0.1, "staging": 1, "development": 1, "test": 1} {
		if got := SampleRatio(env); got != want {
			t.Errorf("%s: %v want %v", env, got, want)
		}
	}
}

func TestDisabledWithoutEndpointIsNoop(t *testing.T) {
	shutdown, err := Setup(context.Background(), Options{Service: "api", Env: "development"})
	if err != nil {
		t.Fatal(err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Error(err)
	}
	// The global propagator is installed even when export is off, so incoming
	// trace context still reaches logs.
	if len(otel.GetTextMapPropagator().Fields()) == 0 {
		t.Error("propagator not installed")
	}
}

func TestInvalidEndpointErrorHasNoURL(t *testing.T) {
	_, err := Setup(context.Background(), Options{Service: "api", Env: "test", Endpoint: "://user:hunter2@bad"})
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
}
