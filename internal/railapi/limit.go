package railapi

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// limiter is a token bucket per caller, kept in this process. It works
// without Redis; with several replicas, each one allows its own share.
type limiter struct {
	burst, perSecond float64

	mu      sync.Mutex
	buckets map[string]bucket
}

type bucket struct {
	tokens float64
	at     time.Time
}

const maxBuckets = 50_000

func newLimiter(burst, perSecond float64) *limiter {
	return &limiter{burst: burst, perSecond: perSecond, buckets: map[string]bucket{}}
}

func (l *limiter) allow(caller string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[caller]
	if !ok {
		if len(l.buckets) >= maxBuckets {
			l.dropFull(now)
		}
		b = bucket{tokens: l.burst, at: now}
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.perSecond)
	b.at = now
	allowed := b.tokens >= 1
	if allowed {
		b.tokens--
	}
	l.buckets[caller] = b
	return allowed
}

// dropFull forgets callers who are back to a full bucket, which loses
// nothing. If a flood leaves none of those, it starts over.
func (l *limiter) dropFull(now time.Time) {
	for caller, b := range l.buckets {
		if b.tokens+now.Sub(b.at).Seconds()*l.perSecond >= l.burst {
			delete(l.buckets, caller)
		}
	}
	if len(l.buckets) >= maxBuckets {
		clear(l.buckets)
	}
}

// limit applies l per user when the caller is signed in, else per address.
func limit(l *limiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			caller := clientIP(r)
			if s, ok := sessionFrom(r.Context()); ok && !s.Operator {
				caller = s.UserID.String()
			}
			if !l.allow(caller, time.Now()) {
				writeError(w, r, errRateLimited)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// clientIP is the address of the direct peer. Behind a proxy that is the
// proxy, so a deployment must put the real address there first.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
