// Command api serves the berth booking API and its web page.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/cashier"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/identity"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/railapi"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/rush"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
	"github.com/Siddhesh-source/tatkal-booking-engine/migrations"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
)

func main() {
	if err := run(); err != nil {
		slog.Error("stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}

	if cfg.api.Seki != nil {
		defer cfg.api.Seki.Close()
	}

	if err := migrations.UpURL(ctx, cfg.databaseURL); err != nil {
		return err
	}
	db, err := booking.OpenPool(ctx, cfg.databaseURL, cfg.databaseConns)
	if err != nil {
		return err
	}
	defer db.Close()
	store := booking.New(db, booking.DefaultRules())
	if err := store.KeepOnSale(ctx, cfg.demoProvider); err != nil {
		return err
	}

	// The client connects when first used, so the API starts without Redis.
	// Short timeouts let a request fail quickly while Redis is away.
	redisOptions, err := redis.ParseURL(cfg.redisURL)
	if err != nil {
		return fmt.Errorf("REDIS_URL: %w", err)
	}
	redisOptions.DialTimeout = 500 * time.Millisecond
	redisOptions.ReadTimeout = 500 * time.Millisecond
	redisOptions.WriteTimeout = 500 * time.Millisecond
	redisOptions.MaxRetries = 1
	rdb := redis.NewClient(redisOptions)
	defer rdb.Close()

	go every(ctx, time.Second, "expire holds", func(ctx context.Context) error {
		_, err := store.ExpireDue(ctx)
		return err
	})
	go every(ctx, time.Second, "prepare charts", func(ctx context.Context) error {
		n, err := store.ChartDue(ctx)
		if n > 0 {
			slog.Info("prepared charts", "runs", n)
		}
		return err
	})
	go every(ctx, 10*time.Second, "keep runs on sale", func(ctx context.Context) error {
		return store.KeepOnSale(ctx, cfg.demoProvider)
	})

	cash := cashier.New(store, cfg.providers...)
	compare := func(window time.Duration) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := cash.Compare(ctx, window)
			return err
		}
	}
	// Recent payments often; everything that could still be paid late, rarely.
	go every(ctx, 5*time.Minute, "compare recent payments", compare(2*time.Hour))
	go every(ctx, 6*time.Hour, "compare all payments", compare(booking.DefaultRules().WatchOrders))
	worked := make(chan struct{})
	go func() { defer close(worked); cash.Run(ctx) }()
	defer func() { <-worked }()

	for _, bank := range cfg.providers {
		if bank.Name == "fakepay" && cfg.rushBots > 0 {
			rushStore := booking.New(db, booking.RushRules())
			go rush.Crowd{Store: rushStore, Cashier: cashier.New(rushStore, bank), Bank: bank, Bots: cfg.rushBots}.Run(ctx)
		}
	}

	api := railapi.New(store, identity.NewUsers(db, cfg.api.Secret), waitingroom.New(rdb, cfg.room, cfg.api.Secret), db.Ping,
		cash, cfg.providers, cfg.api)
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", promhttp.Handler())
	public := &http.Server{Addr: cfg.addr, Handler: api.Router()}
	public.RegisterOnShutdown(api.Close)
	return serve(ctx,
		public,
		&http.Server{Addr: cfg.metricsAddr, Handler: metricsMux},
	)
}

// every runs fn on a timer until ctx ends. A failure is logged and retried.
func every(ctx context.Context, interval time.Duration, name string, fn func(context.Context) error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := fn(ctx); err != nil && ctx.Err() == nil {
				slog.Error(name, "error", err)
			}
		}
	}
}

// serve runs the servers until ctx ends or one fails, then stops them all.
func serve(ctx context.Context, servers ...*http.Server) error {
	failed := make(chan error, len(servers))
	for _, s := range servers {
		s.ReadTimeout, s.WriteTimeout, s.IdleTimeout = 10*time.Second, 15*time.Second, time.Minute
		go func() {
			slog.Info("listening", "addr", s.Addr)
			if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		}()
	}
	var result error
	select {
	case result = <-failed:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, s := range servers {
		result = errors.Join(result, s.Shutdown(shutdown))
	}
	return result
}
