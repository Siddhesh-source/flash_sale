package loadshedding

import (
	"net/http"
	"sync"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/metrics"
	"github.com/Siddhesh-source/flash-sale/internal/problem"
)

type Limiter struct {
	mu       sync.Mutex
	limit    int
	inFlight int
	target   time.Duration
}

func New(initialLimit int, target time.Duration) *Limiter {
	if initialLimit < 1 {
		initialLimit = 1
	}
	limiter := &Limiter{limit: initialLimit, target: target}
	metrics.ReserveConcurrencyLimit.Set(float64(initialLimit))
	return limiter
}

func (l *Limiter) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !l.admit() {
			metrics.ReserveShedTotal.Inc()
			w.Header().Set("Retry-After", "1")
			problem.Write(w, http.StatusServiceUnavailable, "Service Unavailable", "The reserve path is busy; retry shortly.")
			return
		}
		started := time.Now()
		defer func() { l.done(time.Since(started)) }()
		next.ServeHTTP(w, r)
	})
}

func (l *Limiter) admit() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inFlight >= l.limit {
		return false
	}
	l.inFlight++
	metrics.ReserveInFlight.Set(float64(l.inFlight))
	return true
}

func (l *Limiter) done(latency time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inFlight--
	if latency > l.target {
		l.limit /= 2
		if l.limit < 1 {
			l.limit = 1
		}
	} else {
		l.limit++
	}
	metrics.ReserveConcurrencyLimit.Set(float64(l.limit))
	metrics.ReserveInFlight.Set(float64(l.inFlight))
}
