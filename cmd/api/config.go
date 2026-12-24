package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Siddhesh-source/flash-sale/internal/railapi"
)

type config struct {
	addr, metricsAddr     string
	databaseURL, redisURL string
	databaseConns         int
	admissionRate         float64
	api                   railapi.Config
}

// loadConfig refuses secrets that are missing, short or copied from an
// example, so a careless deployment does not start.
func loadConfig(getenv func(string) string) (config, error) {
	var errs []error
	text := func(name, fallback string) string {
		if v := getenv(name); v != "" {
			return v
		}
		return fallback
	}
	number := func(name string, fallback, low, high float64) float64 {
		v := getenv(name)
		if v == "" {
			return fallback
		}
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || !(n >= low && n <= high) {
			errs = append(errs, fmt.Errorf("%s must be a number from %g to %g", name, low, high))
		}
		return n
	}
	cfg := config{
		addr:          text("API_ADDR", ":8080"),
		metricsAddr:   text("METRICS_ADDR", "127.0.0.1:9091"),
		databaseURL:   getenv("DATABASE_URL"),
		redisURL:      text("REDIS_URL", "redis://localhost:6379"),
		databaseConns: int(number("DATABASE_CONNS", 20, 2, 500)),
		admissionRate: number("ADMISSION_RATE", 100, 0.1, 10_000),
		api: railapi.Config{
			Secret:           getenv("SESSION_SECRET"),
			OperatorPassword: getenv("OPERATOR_PASSWORD"),
			ProofBits:        int(number("PROOF_BITS", 14, 1, 24)),
		},
	}
	if cfg.databaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL must be set"))
	}
	if len(cfg.api.Secret) < 32 || strings.Contains(cfg.api.Secret, "change-me") {
		errs = append(errs, errors.New("SESSION_SECRET must be at least 32 random characters, for example from: openssl rand -hex 32"))
	}
	if p := cfg.api.OperatorPassword; p != "" && (len(p) < 12 || strings.Contains(p, "change-me")) {
		errs = append(errs, errors.New("OPERATOR_PASSWORD must be at least 12 characters, or unset to turn operator sign-in off"))
	}
	if err := errors.Join(errs...); err != nil {
		return config{}, fmt.Errorf("configuration: %w", err)
	}
	return cfg, nil
}
