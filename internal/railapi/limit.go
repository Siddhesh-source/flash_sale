package railapi

import (
	"math"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rule is one limit: so many requests at once, and so many a second after that.
type rule struct {
	name             string
	burst, perSecond float64
}

// Every limit on requests.
var (
	guestRule        = rule{"guest", 30, 1} // guests on one shared network count as one address
	secretRule       = rule{"secret", 5, 0.1}
	googleRule       = rule{"google", 20, 0.5}
	googleReturnRule = rule{"google-return", 20, 0.5}
	emailRule        = rule{"email", 5, 0.1}
	emailCodeRule    = rule{"email-code", 10, 0.2}
	signOutRule      = rule{"sign-out", 10, 0.5}
	operatorRule     = rule{"operator", 5, 0.1}
	readRule         = rule{"read", 120, 30}
	streamRule       = rule{"stream", 10, 1}
	doubleSellRule   = rule{"double-sell", 5, 0.5}
	accountRule      = rule{"account", 30, 5}
	bookingCodeRule  = rule{"booking-code", 5, 0.1}
	downloadRule     = rule{"download", 3, 0.05}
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

// limit applies a rule per user when the caller is signed in, else per address.
func (a *API) limit(rl rule) func(http.Handler) http.Handler {
	alone := newLimiter(rl.burst, rl.perSecond)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			caller := clientIP(r)
			if s, ok := sessionFrom(r.Context()); ok && !s.Operator {
				caller = s.UserID.String()
			}
			if !alone.allow(caller, time.Now()) {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(1/rl.perSecond))))
				writeError(w, r, errRateLimited)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// realAddress finds who is calling behind the proxies we trust. Each proxy adds
// the address it was called from at the end of X-Forwarded-For, so the first
// address from the right that is not one of ours is the client. Anything
// further left was written by the client.
func (a *API) realAddress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		client := peer.Addr().Unmap()
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(hops) - 1; i >= 0 && a.trusts(client); i-- {
			hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break
			}
			client = hop.Unmap()
		}
		r.RemoteAddr = netip.AddrPortFrom(client, peer.Port()).String()
		next.ServeHTTP(w, r)
	})
}

func (a *API) trusts(address netip.Addr) bool {
	return slices.ContainsFunc(a.cfg.TrustedProxies, func(p netip.Prefix) bool { return p.Contains(address) })
}

// clientIP is what limits count by. One IPv6 customer usually has a whole /64,
// so that counts as one address.
func clientIP(r *http.Request) string {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if from.Addr().Is6() {
		if p, err := from.Addr().WithZone("").Prefix(64); err == nil {
			return p.String()
		}
	}
	return from.Addr().String()
}
