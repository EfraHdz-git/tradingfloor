// Command worker runs the trading loops: the decision cycle on each candle
// close and the one-minute position monitor. It runs as a single always-on
// Cloud Run instance (min=max=1) so the loops never run twice in parallel.
// It also serves /healthz so Cloud Run can probe it.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/config"
	"github.com/EfraHdz-git/tradingbud/internal/httpserver"
	"github.com/EfraHdz-git/tradingbud/internal/logging"
)

func main() {
	cfg, err := config.Load("worker")
	log := logging.New(os.Stdout, "worker", cfg.Env)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	log.Info("starting", "trading_enabled", cfg.TradingEnabled)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go monitorLoop(ctx, cfg)

	if err := httpserver.Run(ctx, log, cfg.Port, httpserver.NewMux("worker", nil), cfg.ShutdownTimeout); err != nil {
		log.Error("server", "err", err)
		os.Exit(1)
	}
}

// monitorLoop is the placeholder for the one-minute position monitor.
func monitorLoop(ctx context.Context, cfg config.Config) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// Phase 3: reconcile positions with Capital.com, apply stops,
			// record snapshots. Order placement stays behind cfg.TradingEnabled.
			_ = cfg
		}
	}
}
