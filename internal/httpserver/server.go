// Package httpserver holds the HTTP surface shared by the api and worker
// binaries: health probes, version info and graceful shutdown.
package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// Version is set at build time: -ldflags "-X .../httpserver.Version=v1.2.3".
var Version = "dev"

// ReadyCheck reports whether a dependency (database, cache) is usable.
type ReadyCheck func(ctx context.Context) error

func NewMux(service string, checks map[string]ReadyCheck) *http.ServeMux {
	mux := http.NewServeMux()

	// Liveness: the process is up. Never touches dependencies, so a database
	// outage does not make Cloud Run restart healthy containers in a loop.
	// /health too: Cloud Run's front end reserves some paths ending in "z".
	health := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": service, "version": Version})
	}
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /health", health)

	// Readiness: dependencies answer.
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		result := map[string]string{}
		status := http.StatusOK
		for name, check := range checks {
			if err := check(ctx); err != nil {
				result[name] = err.Error()
				status = http.StatusServiceUnavailable
			} else {
				result[name] = "ok"
			}
		}
		writeJSON(w, status, result)
	})
	return mux
}

// Run serves until ctx is cancelled, then drains in-flight requests.
func Run(ctx context.Context, log *slog.Logger, port int, h http.Handler, shutdownTimeout time.Duration) error {
	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "port", port, "version", Version)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
