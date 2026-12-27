package refund

import (
	"context"
	"math"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// RegisterMetrics exports the refund gauges of LLD 08 section 5. They are read
// from the database at each scrape; a failed read is NaN, never a healthy value.
func RegisterMetrics(reg prometheus.Registerer, store *db.Store, clk clock.Clock) {
	gauge := func(name, help string, read func(context.Context) (float64, error)) {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: name, Help: help}, func() float64 {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			v, err := read(ctx)
			if err != nil {
				return math.NaN()
			}
			return v
		}))
	}
	gauge("ledger_invariant_ok", "1 when the ledger owes exactly the pending refunds.", func(ctx context.Context) (float64, error) {
		liability, pending, err := CheckInvariant(ctx, store)
		if liability != pending {
			return 0, err
		}
		return 1, err
	})
	gauge("refunds_pending", "Refunds waiting to be paid.", func(ctx context.Context) (float64, error) {
		n, _, err := pendingAge(ctx, store)
		return float64(n), err
	})
	gauge("refunds_pending_oldest_age_seconds", "Age of the oldest refund waiting.", func(ctx context.Context) (float64, error) {
		n, oldest, err := pendingAge(ctx, store)
		if n == 0 || oldest == nil {
			return 0, err
		}
		return clk.Now().Sub(*oldest).Seconds(), err
	})
}
