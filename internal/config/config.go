// Package config loads service configuration from environment variables.
//
// Secrets (database password, broker keys, Gemini keys) are never read from
// files in the repo: in Cloud Run they arrive as environment variables mounted
// from Secret Manager, and locally from an untracked .env.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Service     string // "api" or "worker"; used in logs
	Env         string // "local", "dev", "prod"
	Port        int
	DatabaseURL string
	RedisURL    string

	// Trading is off unless explicitly enabled, so a misconfigured
	// deployment can never place orders by accident.
	TradingEnabled bool

	ShutdownTimeout time.Duration
}

func Load(service string) (Config, error) {
	c := Config{
		Service:         service,
		Env:             getenv("TRADINGBUD_ENV", "local"),
		DatabaseURL:     os.Getenv("DATABASE_URL"),
		RedisURL:        os.Getenv("REDIS_URL"),
		ShutdownTimeout: 15 * time.Second,
	}

	// Cloud Run injects PORT.
	port, err := strconv.Atoi(getenv("PORT", "8080"))
	if err != nil || port <= 0 {
		return c, fmt.Errorf("invalid PORT %q", os.Getenv("PORT"))
	}
	c.Port = port

	c.TradingEnabled, err = strconv.ParseBool(getenv("TRADING_ENABLED", "false"))
	if err != nil {
		return c, fmt.Errorf("invalid TRADING_ENABLED: %w", err)
	}

	if c.Env != "local" && c.DatabaseURL == "" {
		return c, fmt.Errorf("DATABASE_URL is required when TRADINGBUD_ENV=%s", c.Env)
	}
	return c, nil
}

func getenv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
