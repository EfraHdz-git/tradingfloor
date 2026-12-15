// Command api serves the REST and SSE endpoints used by the web UI.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/EfraHdz-git/codetrade/internal/config"
	"github.com/EfraHdz-git/codetrade/internal/httpserver"
	"github.com/EfraHdz-git/codetrade/internal/logging"
)

func main() {
	cfg, err := config.Load("api")
	log := logging.New(os.Stdout, "api", cfg.Env)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Readiness checks for Postgres and Redis are added with the storage layer.
	mux := httpserver.NewMux("api", nil)

	if err := httpserver.Run(ctx, log, cfg.Port, mux, cfg.ShutdownTimeout); err != nil {
		log.Error("server", "err", err)
		os.Exit(1)
	}
}
