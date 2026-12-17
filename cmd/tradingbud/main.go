// Command tradingbud runs the MCP server (and, from phase 2, the alert monitor)
// in one process. Cloud Run runs exactly one instance.
//
// Configuration (environment; secrets come from Secret Manager in the cloud, or
// from a git-ignored .env file locally via ENV_FILE):
//
//	TRADINGBUD_ENV   local (default) or cloud
//	PORT             listen port (default 8080)
//	TRADINGBUD_DB    SQLite path (default tradingbud.db)
//	CAPITAL_ENV      demo (default) or live
//	CAPITAL_API_KEY, CAPITAL_IDENTIFIER, CAPITAL_PASSWORD
//	ENV_FILE         optional path to a KEY=VALUE file to load first
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/httpserver"
	"github.com/EfraHdz-git/tradingbud/internal/logging"
	"github.com/EfraHdz-git/tradingbud/internal/mcpserver"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "tradingbud:", err)
		os.Exit(1)
	}
}

func run() error {
	if f := os.Getenv("ENV_FILE"); f != "" {
		if err := loadEnvFile(f); err != nil {
			return fmt.Errorf("ENV_FILE: %w", err)
		}
	}
	env := getenv("TRADINGBUD_ENV", "local")
	log := logging.New(os.Stdout, "tradingbud", env)

	// Until OAuth and passkey sign-in exist (phase 1, next step), the server only
	// listens on this machine. It refuses to start anywhere else.
	if env != "local" {
		return errors.New("only TRADINGBUD_ENV=local is supported until sign-in (OAuth + passkey) is in place")
	}
	host := "127.0.0.1"

	creds := capital.Credentials{APIKey: os.Getenv("CAPITAL_API_KEY"),
		Identifier: os.Getenv("CAPITAL_IDENTIFIER"), Password: os.Getenv("CAPITAL_PASSWORD")}
	if creds.APIKey == "" || creds.Identifier == "" || creds.Password == "" {
		return errors.New("CAPITAL_API_KEY, CAPITAL_IDENTIFIER and CAPITAL_PASSWORD are required")
	}
	base := capital.DemoURL
	if getenv("CAPITAL_ENV", "demo") == "live" {
		base = capital.LiveURL
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, getenv("TRADINGBUD_DB", "tradingbud.db"))
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer st.Close()

	mcpSrv := mcpserver.New(st, capital.New(base, creds), log)
	mux := httpserver.NewMux("tradingbud", map[string]httpserver.ReadyCheck{
		"db": func(ctx context.Context) error { return st.DB().PingContext(ctx) },
	})
	mux.Handle("/mcp", mcpSrv.Handler())

	srv := &http.Server{Addr: fmt.Sprintf("%s:%s", host, getenv("PORT", "8080")), Handler: mux,
		ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr, "capital_env", getenv("CAPITAL_ENV", "demo"), "version", httpserver.Version)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}

// loadEnvFile sets variables from KEY=VALUE lines without overriding ones
// already set. Values are never logged.
func loadEnvFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, strings.TrimSpace(v))
		}
	}
	return sc.Err()
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
