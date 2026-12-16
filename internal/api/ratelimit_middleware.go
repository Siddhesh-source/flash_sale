package api

import (
	"net"
	"net/http"
	"strconv"

	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/metrics"
	"github.com/Siddhesh-source/flash-sale/internal/problem"
	"github.com/Siddhesh-source/flash-sale/internal/ratelimit"
)

func RateLimitMiddleware(limiter *ratelimit.Limiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := "ip:" + clientIP(r)
			if claims, ok := auth.ClaimsFromContext(r.Context()); ok {
				key = "user:" + claims.Subject
			}

			allowed, remaining, err := limiter.Allow(r.Context(), key)
			if err != nil {
				problem.Write(w, http.StatusInternalServerError, "Internal Server Error", "The rate limiter is unavailable.")
				return
			}

			if !allowed {
				metrics.RateLimitedTotal.WithLabelValues(key).Inc()
				w.Header().Set("Retry-After", "1")
				w.Header().Set("X-RateLimit-Remaining", "0")
				problem.Write(w, http.StatusTooManyRequests, "Too Many Requests", "Rate limit exceeded.")
				return
			}

			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
			next.ServeHTTP(w, r)
		})
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}
