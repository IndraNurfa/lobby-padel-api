package payment

import (
	"context"
	"math"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// RegisterMetrics exports the late payment metrics of LLD 08 section 5. They
// are read from the database at each scrape, because payments become late in
// both the API and the worker; a failed read is NaN.
func RegisterMetrics(reg prometheus.Registerer, store *db.Store) {
	read := func(where string) func() float64 {
		return func() float64 {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			n, err := countPayments(ctx, store, where)
			if err != nil {
				return math.NaN()
			}
			return float64(n)
		}
	}
	reg.MustRegister(
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "payments_late_total", Help: "Payments that arrived late or with a wrong amount.",
		}, read("is_late")),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "payments_needs_review", Help: "Late payments waiting for an admin.",
		}, read("review_status = 'NEEDS_REVIEW'")),
	)
}
