package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/api"
	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/config"
	"github.com/Siddhesh-source/flash-sale/internal/events"
	"github.com/Siddhesh-source/flash-sale/internal/expiry"
	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	"github.com/Siddhesh-source/flash-sale/internal/loadshedding"
	"github.com/Siddhesh-source/flash-sale/internal/outbox"
	"github.com/Siddhesh-source/flash-sale/internal/payment"
	"github.com/Siddhesh-source/flash-sale/internal/ratelimit"
	"github.com/Siddhesh-source/flash-sale/internal/reconciliation"
	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/Siddhesh-source/flash-sale/internal/reservation"
	"github.com/Siddhesh-source/flash-sale/internal/telemetry"
	"github.com/Siddhesh-source/flash-sale/internal/waitlist"
	ws "github.com/Siddhesh-source/flash-sale/internal/websocket"
	"github.com/Siddhesh-source/flash-sale/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

// run wires the service together. Every background goroutine receives ctx,
// which is cancelled on SIGINT/SIGTERM, so shutdown stops all of them.
func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	tp, err := telemetry.InitTracer("flash-sale", cfg.OTLPEndpoint, "1.0.0", cfg.AppEnv)
	if err != nil {
		log.Printf("tracing disabled: %v", err)
	} else {
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := tp.Shutdown(shutdownCtx); err != nil {
				log.Printf("tracer shutdown: %v", err)
			}
		}()
	}

	redisClient, err := redisclient.NewClient(cfg.RedisURL)
	if err != nil {
		return fmt.Errorf("connect redis: %w", err)
	}
	defer redisClient.Close()

	db, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect postgres: %w", err)
	}
	defer db.Close()

	if err := migrations.Up(ctx, stdlib.OpenDBFromPool(db)); err != nil {
		return err
	}

	reconciler := reconciliation.New(redisClient, db)
	if err := reconciler.RunOnce(ctx); err != nil {
		return fmt.Errorf("startup reconciliation: %w", err)
	}
	api.SetReconciliationComplete()

	rateLimiter, err := ratelimit.NewLimiter(redisClient.GetClient(), cfg.RateLimitCapacity, cfg.RateLimitRatePerSec)
	if err != nil {
		return fmt.Errorf("rate limiter: %w", err)
	}

	inventoryService := inventory.NewService(redisClient, db)
	reservationService := reservation.NewService(redisClient, db, cfg.ReservationTTLSeconds)
	reserveLimiter := loadshedding.New(cfg.ReserveConcurrencyLimit, time.Duration(cfg.ReserveLatencyTargetMilliseconds)*time.Millisecond)
	waitlistService := waitlist.NewService(redisClient, cfg.JWTSecret)
	go waitlistService.Run(ctx)
	go expiry.New(redisClient, db).Run(ctx, time.Duration(cfg.ExpirySweepIntervalSeconds)*time.Second)
	go reconciler.Run(ctx, time.Duration(cfg.ReconciliationIntervalSeconds)*time.Second)
	simulator := payment.New(db, time.Duration(cfg.PaymentLatencyMilliseconds)*time.Millisecond, time.Duration(cfg.PaymentTimeoutMilliseconds)*time.Millisecond, cfg.PaymentFailureRate, cfg.PaymentDuplicateRate, cfg.PaymentOutOfOrderRate)
	relay := outbox.New(db, events.NewPublisher(redisClient.GetClient()), simulator)
	go relay.Run(ctx, time.Duration(cfg.OutboxIntervalMilliseconds)*time.Millisecond)

	hub := ws.NewHub()
	go hub.Run(ctx)

	// Fan out Redis pub/sub events to WebSocket clients. Channels look like
	// "sale:<id>:pubsub" (everyone watching a sale) and "user:<id>:events" (one user).
	go fanOut(ctx, redisClient, "sale:*:pubsub", hub.Publish)
	go fanOut(ctx, redisClient, "user:*:events", hub.PublishToUser)

	authenticator := auth.New(cfg.JWTSecret)
	wsHandler := ws.NewHandler(hub, inventoryService, authenticator, waitlistService)
	router := api.NewRouter(inventoryService, reservationService, waitlistService, wsHandler, rateLimiter, authenticator, reserveLimiter)

	server := &http.Server{
		Addr:         ":" + cfg.ServerPort,
		Handler:      router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		log.Printf("listening on :%s", cfg.ServerPort)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	log.Println("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	log.Println("stopped")
	return nil
}

// fanOut forwards messages from a Redis channel pattern to publish, keyed by
// the middle segment of the channel name, until ctx is cancelled.
func fanOut(ctx context.Context, rc *redisclient.Client, pattern string, publish func(key string, payload []byte)) {
	sub := rc.GetClient().PSubscribe(ctx, pattern)
	defer sub.Close()
	ch := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if parts := strings.SplitN(msg.Channel, ":", 3); len(parts) == 3 {
				publish(parts[1], []byte(msg.Payload))
			}
		}
	}
}
