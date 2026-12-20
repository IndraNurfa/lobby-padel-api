// Command api is the HTTP server role.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/IndraNurfa/lobby-padel-api/internal/app"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/logging"
)

// version is set at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "api:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(config.RoleAPI, os.Getenv)
	if err != nil {
		return err // refuses to start; messages never contain secret values
	}
	log := logging.New(os.Stdout, logging.Options{
		Level: logging.ParseLevel(cfg.LogLevel), Service: "api", Version: version,
	})
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.NewAPI(ctx, cfg, log, version)
	if err != nil {
		return err
	}
	log.Info("api started", "addr", a.Addr(), "metrics_addr", a.MetricsAddr(), "env", string(cfg.Env))
	return a.Run(ctx)
}
