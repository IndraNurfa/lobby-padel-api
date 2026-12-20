// Package app assembles the runnable processes from the platform packages.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/errgroup"

	"github.com/IndraNurfa/lobby-padel-api/db/migrations"
	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/metrics"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/migrate"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/redisx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/tracing"
)

// API is the HTTP server role: the public API plus the internal metrics port.
type API struct {
	log      *slog.Logger
	cfg      *config.Config
	store    *db.Store
	redis    *redis.Client
	srv      *http.Server
	ln       net.Listener
	metSrv   *http.Server
	metLn    net.Listener
	Router   *gin.Engine
	closeOne func()
}

// NewAPI connects to PostgreSQL and Redis, checks the schema version, binds
// both listeners and builds the router. It fails (and releases everything it
// opened) if any dependency is unreachable or the schema is behind, so the
// process refuses to start in that case.
func NewAPI(ctx context.Context, cfg *config.Config, log *slog.Logger, version string) (*API, error) {
	store, err := db.Open(ctx, cfg.DatabaseURL.Reveal(), db.Options{ApplicationName: "lobby-padel-api"})
	if err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}
	// Refuse to serve against a schema older than this build (LLD 09 section 5).
	// Only the migrate role changes the schema; this is a read.
	if err := migrate.CheckVersion(ctx, store.SQL(), migrations.FS); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("start: %w", err)
	}
	rdb, err := redisx.Open(ctx, cfg.RedisURL.Reveal())
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("start: %w", err)
	}

	shutdownTracing, err := tracing.Setup(ctx, tracing.Options{
		Endpoint: cfg.OTLPEndpoint, Service: "api", Version: version, Env: string(cfg.Env),
	})
	if err != nil {
		_ = rdb.Close()
		_ = store.Close()
		return nil, fmt.Errorf("start: %w", err)
	}

	reg := metrics.Registry()
	httpMetrics := metrics.NewHTTP(reg)
	metrics.RegisterDBPool(reg, func() metrics.PoolStats {
		st := store.Stats()
		return metrics.PoolStats{InUse: st.InUse, WaitDuration: st.WaitDuration}
	})

	router := httpx.NewRouter(httpx.RouterOptions{
		Logger: log, TrustedProxies: cfg.TrustedProxies,
		Tracing: []gin.HandlerFunc{tracing.Middleware("api"), tracing.Bridge(httpx.ID)},
	})
	router.Use(httpMetrics.Middleware())
	api.RegisterHandlers(router, api.Ops{Ready: httpx.Readyz(
		httpx.Check{Name: "postgres", Fn: store.Ping},
		httpx.Check{Name: "redis", Fn: func(ctx context.Context) error { return redisx.Ping(ctx, rdb) }},
	)})

	a := &API{log: log, cfg: cfg, store: store, redis: rdb, Router: router}
	a.closeOne = func() {
		// Flush spans before the pools close; bounded so shutdown cannot hang.
		fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownTracing(fctx)
		_ = rdb.Close()
		_ = store.Close()
	}

	lc := &net.ListenConfig{}
	if a.ln, err = lc.Listen(ctx, "tcp", cfg.HTTPAddr); err != nil {
		a.closeOne()
		return nil, fmt.Errorf("start: listen %s: %w", cfg.HTTPAddr, err)
	}
	if a.metLn, err = lc.Listen(ctx, "tcp", cfg.MetricsAddr); err != nil {
		_ = a.ln.Close()
		a.closeOne()
		return nil, fmt.Errorf("start: listen %s: %w", cfg.MetricsAddr, err)
	}
	a.srv = httpx.NewServer(cfg.HTTPAddr, router)
	mux := http.NewServeMux()
	mux.Handle("/metrics", metrics.Handler(reg))
	a.metSrv = httpx.NewServer(cfg.MetricsAddr, mux)
	return a, nil
}

// Addr is the bound address of the public API.
func (a *API) Addr() string { return a.ln.Addr().String() }

// MetricsAddr is the bound address of the internal metrics port.
func (a *API) MetricsAddr() string { return a.metLn.Addr().String() }

// Run serves until ctx is cancelled, then drains in-flight requests and
// closes the pools. It returns nil on a clean shutdown.
func (a *API) Run(ctx context.Context) error {
	defer a.closeOne()
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error { return httpx.Serve(gctx, a.log, a.srv, a.ln, httpx.DrainTimeout) })
	g.Go(func() error { return httpx.Serve(gctx, a.log, a.metSrv, a.metLn, 5*time.Second) })
	if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	a.log.Info("shutdown complete")
	return nil
}
