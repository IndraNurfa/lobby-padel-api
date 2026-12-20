// Package metrics owns the Prometheus registry and the platform metrics from
// LLD 08 section 5. /metrics is served on a separate internal port so it is
// never exposed through the ingress.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry builds a registry with Go runtime and process collectors.
func Registry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return reg
}

// Handler serves reg in the Prometheus text format.
func Handler(reg *prometheus.Registry) http.Handler {
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg})
}

// HTTP holds the request metrics. Labels use the route template, never the raw
// path, so cardinality stays bounded.
type HTTP struct {
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// NewHTTP registers the HTTP metrics on reg.
func NewHTTP(reg prometheus.Registerer) *HTTP {
	h := &HTTP{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "HTTP requests by route template, method and status class.",
		}, []string{"route", "method", "status_class"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "HTTP request latency by route template, method and status class.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.2, 0.3, 0.5, 1, 2.5, 5, 10},
		}, []string{"route", "method", "status_class"}),
	}
	reg.MustRegister(h.requests, h.duration)
	return h
}

// Middleware records every request. Unmatched paths share the "unmatched" label.
func (h *HTTP) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		class := strconv.Itoa(c.Writer.Status()/100) + "xx"
		h.requests.WithLabelValues(route, c.Request.Method, class).Inc()
		h.duration.WithLabelValues(route, c.Request.Method, class).Observe(time.Since(start).Seconds())
	}
}

// PoolStats is the subset of database/sql pool statistics we export.
type PoolStats struct {
	InUse        int
	WaitDuration time.Duration
}

// RegisterDBPool exports pool usage. get is called on every scrape.
// Note: sql.DBStats only offers a cumulative wait duration, so the wait is a
// counter (db_pool_wait_seconds_total) rather than the histogram LLD 08 names.
func RegisterDBPool(reg prometheus.Registerer, get func() PoolStats) {
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "db_pool_in_use", Help: "Connections currently in use.",
		}, func() float64 { return float64(get().InUse) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "db_pool_wait_seconds_total", Help: "Total time spent waiting for a connection.",
		}, func() float64 { return get().WaitDuration.Seconds() }),
	)
}
