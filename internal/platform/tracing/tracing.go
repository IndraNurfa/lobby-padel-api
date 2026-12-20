// Package tracing sets up OpenTelemetry (OTLP over HTTP) and provides the Gin
// middleware that creates one server span per request and puts the trace and
// span ids into the log context (LLD 08 section 6).
//
// Without an endpoint, tracing is a no-op: spans are cheap and nothing leaves
// the process. Span attributes must never carry personal data; this package
// records only the route template, method and status.
package tracing

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/logging"
)

// Options configures Setup.
type Options struct {
	Endpoint string // OTLP/HTTP collector URL; empty disables export
	Service  string // process role
	Version  string
	Env      string // development, test, staging, production

	// Exporter overrides the OTLP exporter (tests). It is used synchronously.
	Exporter sdktrace.SpanExporter
}

// SampleRatio is 100% outside production and 10% in production (LLD 08).
// "Errors always kept" needs tail sampling, which belongs in the collector
// (configured in M13); the SDK can only sample at the head.
func SampleRatio(env string) float64 {
	if env == "production" {
		return 0.1
	}
	return 1.0
}

// Setup installs the global tracer provider and propagators and returns the
// function that flushes and stops them.
func Setup(ctx context.Context, o Options) (shutdown func(context.Context) error, err error) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	if o.Endpoint == "" && o.Exporter == nil {
		return func(context.Context) error { return nil }, nil
	}
	if o.Exporter == nil {
		// The exporter only logs a bad URL and carries on, so check it here.
		u, perr := url.Parse(o.Endpoint)
		if perr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, errors.New("tracing: OTEL_EXPORTER_OTLP_ENDPOINT must be an http or https URL")
		}
	}

	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(
		semconv.ServiceName("lobby-padel-"+o.Service),
		semconv.ServiceVersion(o.Version),
		attribute.String("deployment.environment.name", o.Env),
	))
	if err != nil {
		return nil, fmt.Errorf("tracing: resource: %w", err)
	}

	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(SampleRatio(o.Env)))),
	}
	if o.Exporter != nil {
		opts = append(opts, sdktrace.WithSyncer(scrub{o.Exporter}))
	} else {
		exp, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(o.Endpoint))
		if err != nil {
			return nil, errors.New("tracing: invalid OTLP endpoint")
		}
		opts = append(opts, sdktrace.WithBatcher(scrub{exp}))
	}
	tp := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}

// Middleware starts one server span per request, named "METHOD /route/template"
// (the matched route, never the raw path). Place it after the request id
// middleware and before Bridge.
func Middleware(service string) gin.HandlerFunc {
	return otelgin.Middleware("lobby-padel-"+service,
		otelgin.WithSpanNameFormatter(func(c *gin.Context) string {
			route := c.FullPath()
			if route == "" {
				route = "unmatched"
			}
			return c.Request.Method + " " + route
		}),
	)
}

// Bridge copies the trace and span ids into the request context so every log
// line carries them, and records the request id as a span attribute. It must
// run after Middleware.
func Bridge(requestID func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		sc := trace.SpanContextFromContext(c.Request.Context())
		if sc.IsValid() {
			ctx := logging.WithTrace(c.Request.Context(), sc.TraceID().String(), sc.SpanID().String())
			c.Request = c.Request.WithContext(ctx)
			if id := requestID(c); id != "" {
				trace.SpanFromContext(ctx).SetAttributes(attribute.String("request.id", id))
			}
		}
		c.Next()
	}
}

// personalAttr reports attributes that can carry personal data. The stock Gin
// instrumentation records the raw path, the query string (which may hold an
// email or a token), the user agent and the client address; none of them may
// leave the process. The matched route (http.route) is kept.
func personalAttr(k string) bool {
	switch k {
	case "url.query", "url.full", "url.path", "http.target", "http.url", "http.user_agent",
		"user_agent.original", "client.address", "client.port", "network.peer.address", "network.peer.port",
		"net.sock.peer.addr", "net.sock.peer.port", "http.client_ip":
		return true
	}
	return strings.HasPrefix(k, "http.request.header.") || strings.HasPrefix(k, "http.response.header.")
}

// scrub removes personal attributes from every span before export, whatever
// instrumentation produced them (so DB and Redis spans added later are covered).
type scrub struct{ sdktrace.SpanExporter }

func (s scrub) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	stubs := tracetest.SpanStubsFromReadOnlySpans(spans)
	for i := range stubs {
		kept := stubs[i].Attributes[:0:0]
		for _, a := range stubs[i].Attributes {
			if !personalAttr(string(a.Key)) {
				kept = append(kept, a)
			}
		}
		stubs[i].Attributes = kept
	}
	return s.SpanExporter.ExportSpans(ctx, stubs.Snapshots())
}
