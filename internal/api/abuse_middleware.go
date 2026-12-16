package api

import (
	"net/http"

	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/metrics"
	"github.com/Siddhesh-source/flash-sale/internal/problem"
	"github.com/Siddhesh-source/flash-sale/internal/ratelimit"
)

func AbuseRateLimitMiddleware(limiter *ratelimit.Limiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, _ := auth.ClaimsFromContext(r.Context())
			for _, key := range []string{"abuse:user:" + claims.Subject, "abuse:ip:" + clientIP(r)} {
				allowed, _, err := limiter.Allow(r.Context(), key)
				if err != nil {
					problem.Write(w, http.StatusInternalServerError, "Internal Server Error", "The rate limiter is unavailable.")
					return
				}
				if !allowed {
					metrics.RateLimitedTotal.WithLabelValues(key).Inc()
					w.Header().Set("Retry-After", "1")
					problem.Write(w, http.StatusTooManyRequests, "Too Many Requests", "Reservation velocity limit exceeded.")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
