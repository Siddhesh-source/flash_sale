package api

import (
	"net/http"

	"github.com/Siddhesh-source/flash-sale/internal/api/handlers"
	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	"github.com/Siddhesh-source/flash-sale/internal/loadshedding"
	"github.com/Siddhesh-source/flash-sale/internal/ratelimit"
	"github.com/Siddhesh-source/flash-sale/internal/reservation"
	"github.com/Siddhesh-source/flash-sale/internal/waitlist"
	"github.com/Siddhesh-source/flash-sale/internal/web"
	ws "github.com/Siddhesh-source/flash-sale/internal/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/riandyrn/otelchi"
)

func NewRouter(
	inventoryService *inventory.Service,
	reservationService *reservation.Service,
	waitlistService *waitlist.Service,
	wsHandler *ws.Handler,
	rateLimiter *ratelimit.Limiter,
	authenticator *auth.Authenticator,
	reserveLimiter *loadshedding.Limiter,
) *chi.Mux {
	r := chi.NewRouter()

	// Core middleware
	r.Use(middleware.RequestID)
	r.Use(otelchi.Middleware("flash-sale", otelchi.WithChiRoutes(r)))
	r.Use(MetricsMiddleware)
	r.Use(LoggingMiddleware)
	r.Use(RecoveryMiddleware)

	salesHandler := handlers.NewSalesHandler(inventoryService)
	reservationsHandler := handlers.NewReservationsHandler(reservationService, waitlistService)
	waitlistHandler := handlers.NewWaitlistHandler(waitlistService)
	authHandler := handlers.NewAuthHandler(authenticator)
	adminHandler := handlers.NewAdminHandler(inventoryService)

	// Prometheus scrape endpoint
	r.Handle("/metrics", promhttp.Handler())
	r.Get("/healthz", HealthzHandler)
	r.Get("/", web.Page)
	r.Get("/event/{id}", web.Page)
	r.Get("/admin", web.AdminPage)
	r.Handle("/assets/*", http.StripPrefix("/assets/", web.AssetsHandler()))
	r.With(RateLimitMiddleware(rateLimiter)).Post("/auth/demo-token", authHandler.DemoToken)
	r.With(authenticator.RequireAdmin, RateLimitMiddleware(rateLimiter)).Get("/admin/stream", adminHandler.Snapshot)

	r.Route("/api", func(r chi.Router) {
		r.With(authenticator.RequireAdmin, RateLimitMiddleware(rateLimiter)).Post("/sales", salesHandler.CreateSale)
		r.With(RateLimitMiddleware(rateLimiter)).Get("/sales/{id}", salesHandler.GetSale)
		r.With(authenticator.RequireAdmin, RateLimitMiddleware(rateLimiter)).Patch("/sales/{id}/status", salesHandler.UpdateSaleStatus)

		r.With(authenticator.Require, AbuseRateLimitMiddleware(rateLimiter), RateLimitMiddleware(rateLimiter), reserveLimiter.Handler).Post("/sales/{id}/reservations", reservationsHandler.Reserve)
		r.With(authenticator.Require, RateLimitMiddleware(rateLimiter)).Post("/sales/{id}/waitlist", waitlistHandler.Join)
		r.With(authenticator.Require, RateLimitMiddleware(rateLimiter)).Post("/sales/{id}/queue", waitlistHandler.Join)

		r.With(authenticator.Require, RateLimitMiddleware(rateLimiter)).Get("/sales/{id}/waitlist/position", waitlistHandler.GetPosition)
		r.With(authenticator.Require, RateLimitMiddleware(rateLimiter)).Delete("/sales/{id}/waitlist", waitlistHandler.Leave)

		r.With(authenticator.Require, RateLimitMiddleware(rateLimiter)).Post("/reservations/{id}/confirm", reservationsHandler.Confirm)
		r.With(authenticator.Require, RateLimitMiddleware(rateLimiter)).Get("/reservations/{id}", reservationsHandler.Get)
		r.With(authenticator.Require, RateLimitMiddleware(rateLimiter)).Delete("/reservations/{id}", reservationsHandler.Release)

	})

	r.With(authenticator.Require, RateLimitMiddleware(rateLimiter)).Get("/ws/sales/{id}", wsHandler.HandleWebSocket)

	return r
}
