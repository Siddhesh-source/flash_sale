// Command fakepay runs the pretend payment provider on this machine. Its ledger
// lives in memory and is gone when it stops.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakepay"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fakepay stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	env := func(name, fallback string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		return fallback
	}
	cfg := fakepay.Config{
		KeySecret: os.Getenv("FAKEPAY_KEY_SECRET"), WebhookSecret: os.Getenv("FAKEPAY_WEBHOOK_SECRET"),
		WebhookURL: env("FAKEPAY_WEBHOOK_URL", "http://127.0.0.1:8080/webhooks/fakepay"), RefundDelay: 3 * time.Second,
	}
	if cfg.KeySecret == "" || cfg.WebhookSecret == "" {
		return errors.New("FAKEPAY_KEY_SECRET and FAKEPAY_WEBHOOK_SECRET must be set, the same as for the API")
	}
	provider := fakepay.New(cfg)
	defer provider.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: env("FAKEPAY_ADDR", "127.0.0.1:8091"), Handler: provider, ReadHeaderTimeout: 5 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("fakepay is listening", "addr", srv.Addr)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}
