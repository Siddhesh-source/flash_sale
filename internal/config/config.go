// Package config reads the service configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
)

// Config holds every setting the service needs. Values come from the
// environment; unset variables fall back to defaults suited to local development.
type Config struct {
	RedisURL                         string
	DatabaseURL                      string
	JWTSecret                        string
	ServerPort                       string
	ReservationTTLSeconds            int
	RateLimitCapacity                float64
	RateLimitRatePerSec              float64
	ReserveConcurrencyLimit          int
	ReserveLatencyTargetMilliseconds int
	ReconciliationIntervalSeconds    int
	ExpirySweepIntervalSeconds       int
	OutboxIntervalMilliseconds       int
	PaymentLatencyMilliseconds       int
	PaymentTimeoutMilliseconds       int
	PaymentFailureRate               float64
	PaymentDuplicateRate             float64
	PaymentOutOfOrderRate            float64
	OTLPEndpoint                     string // OpenTelemetry collector (gRPC)
	AppEnv                           string // e.g. development, production
}

// Load reads the configuration and validates it, so a bad setting stops the
// service at startup instead of failing later under load.
func Load() (*Config, error) {
	var errs []error

	cfg := &Config{
		RedisURL:                         str("REDIS_URL", "redis://localhost:6379"),
		DatabaseURL:                      str("DATABASE_URL", "postgres://user:pass@localhost:5432/flashsale?sslmode=disable"),
		JWTSecret:                        str("JWT_SECRET", ""),
		ServerPort:                       str("SERVER_PORT", "8080"),
		ReservationTTLSeconds:            integer("RESERVATION_TTL_SECONDS", 600, &errs),
		RateLimitCapacity:                float("RATE_LIMIT_CAPACITY", 10, &errs),
		RateLimitRatePerSec:              float("RATE_LIMIT_RATE_PER_SEC", 2, &errs),
		ReserveConcurrencyLimit:          integer("RESERVE_CONCURRENCY_LIMIT", 100, &errs),
		ReserveLatencyTargetMilliseconds: integer("RESERVE_LATENCY_TARGET_MILLISECONDS", 100, &errs),
		ReconciliationIntervalSeconds:    integer("RECONCILIATION_INTERVAL_SECONDS", 60, &errs),
		ExpirySweepIntervalSeconds:       integer("EXPIRY_SWEEP_INTERVAL_SECONDS", 1, &errs),
		OutboxIntervalMilliseconds:       integer("OUTBOX_INTERVAL_MILLISECONDS", 100, &errs),
		PaymentLatencyMilliseconds:       integer("PAYMENT_LATENCY_MILLISECONDS", 100, &errs),
		PaymentTimeoutMilliseconds:       integer("PAYMENT_TIMEOUT_MILLISECONDS", 5000, &errs),
		PaymentFailureRate:               float("PAYMENT_FAILURE_RATE", 0, &errs),
		PaymentDuplicateRate:             float("PAYMENT_DUPLICATE_RATE", 0, &errs),
		PaymentOutOfOrderRate:            float("PAYMENT_OUT_OF_ORDER_RATE", 0, &errs),
		OTLPEndpoint:                     str("OTLP_ENDPOINT", "localhost:4317"),
		AppEnv:                           str("APP_ENV", "development"),
	}

	if cfg.ReservationTTLSeconds <= 0 {
		errs = append(errs, errors.New("RESERVATION_TTL_SECONDS must be positive"))
	}
	if cfg.JWTSecret == "" {
		errs = append(errs, errors.New("JWT_SECRET must be set"))
	}
	if cfg.RateLimitCapacity <= 0 || cfg.RateLimitRatePerSec <= 0 {
		errs = append(errs, errors.New("RATE_LIMIT_CAPACITY and RATE_LIMIT_RATE_PER_SEC must be positive"))
	}
	if cfg.ReserveConcurrencyLimit <= 0 || cfg.ReserveLatencyTargetMilliseconds <= 0 {
		errs = append(errs, errors.New("reserve concurrency limit and latency target must be positive"))
	}
	if cfg.ReconciliationIntervalSeconds <= 0 {
		errs = append(errs, errors.New("RECONCILIATION_INTERVAL_SECONDS must be positive"))
	}
	if cfg.ExpirySweepIntervalSeconds <= 0 || cfg.OutboxIntervalMilliseconds <= 0 || cfg.PaymentLatencyMilliseconds < 0 || cfg.PaymentTimeoutMilliseconds < 0 {
		errs = append(errs, errors.New("expiry, outbox, and payment intervals must be non-negative with positive loop intervals"))
	}
	if cfg.PaymentFailureRate < 0 || cfg.PaymentFailureRate > 1 || cfg.PaymentDuplicateRate < 0 || cfg.PaymentDuplicateRate > 1 || cfg.PaymentOutOfOrderRate < 0 || cfg.PaymentOutOfOrderRate > 1 {
		errs = append(errs, errors.New("payment rates must be between 0 and 1"))
	}

	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return cfg, nil
}

func str(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func integer(key string, def int, errs *[]error) int {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s: %q is not an integer", key, v))
		return def
	}
	return n
}

func float(key string, def float64, errs *[]error) float64 {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s: %q is not a number", key, v))
		return def
	}
	return f
}
