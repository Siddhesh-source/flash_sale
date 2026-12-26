package railapi

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	seki "github.com/Siddhesh-source/seki/sdk/go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// rule is one limit: so many requests at once, and so many a second after that.
type rule struct {
	name             string
	burst, perSecond float64
	secret           bool // guards something that can be guessed
}

// Every limit on requests. deploy/seki/tatkal.json says the same to Seki, and
// a test keeps the two equal.
var (
	guestRule        = rule{"guest", 30, 1, false} // guests on one shared network count as one address
	secretRule       = rule{"secret", 5, 0.1, true}
	googleRule       = rule{"google", 20, 0.5, false}
	googleReturnRule = rule{"google-return", 20, 0.5, false}
	emailRule        = rule{"email", 5, 0.1, true}
	emailCodeRule    = rule{"email-code", 10, 0.2, true}
	signOutRule      = rule{"sign-out", 10, 0.5, false}
	operatorRule     = rule{"operator", 5, 0.1, true}
	readRule         = rule{"read", 120, 30, false}
	streamRule       = rule{"stream", 10, 1, false}
	doubleSellRule   = rule{"double-sell", 5, 0.5, false}
	accountRule      = rule{"account", 30, 5, false}
	bookingCodeRule  = rule{"booking-code", 5, 0.1, true}
	downloadRule     = rule{"download", 3, 0.05, false}

	rules = []rule{guestRule, secretRule, googleRule, googleReturnRule, emailRule, emailCodeRule, signOutRule, operatorRule,
		readRule, streamRule, doubleSellRule, accountRule, bookingCodeRule, downloadRule}
)

var (
	limited = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "rail_limit_total", Help: "Requests checked against a limit, by who decided: all servers together, or this one alone.",
	}, []string{"limit", "by", "answer"})
	limitTime = promauto.NewHistogram(prometheus.HistogramOpts{
		Name: "rail_limit_duration_seconds", Help: "Time to ask Seki for one decision.",
		Buckets: []float64{.0005, .001, .0025, .005, .01, .025, .05, .1},
	})
)

// sharedLimits asks Seki, so that all servers count together.
type sharedLimits struct {
	seki   *seki.Client
	resume atomic.Int64 // Unix time in ns: until then nobody asks
}

// The client pauses only while nobody answers. This also covers a Seki that
// answers without its Redis, and keeps the log short.
const sekiPause = time.Second

// decide reports ok only if Seki has counted the request for all servers. If
// it is away, unsure or set up wrongly, this server has to decide alone.
func (s *sharedLimits) decide(ctx context.Context, name, caller string) (d seki.Decision, ok bool) {
	now := time.Now()
	if now.UnixNano() < s.resume.Load() {
		return d, false
	}
	d, err := s.seki.Decide(ctx, seki.Request{Descriptors: map[string]string{"limit": name, "caller": caller}})
	if ctx.Err() != nil {
		return d, false // the visitor left, which says nothing about Seki
	}
	limitTime.Observe(time.Since(now).Seconds())
	switch {
	case err != nil:
		slog.ErrorContext(ctx, "limits: Seki refuses to decide", "error", err)
	case d.Degraded:
		slog.WarnContext(ctx, "limits: this server counts alone", "reason", d.Reason)
	case d.Reason == "WITHIN_QUOTA" || d.Reason == "QUOTA_EXCEEDED":
		return d, true
	default:
		slog.ErrorContext(ctx, "limits: Seki has no count for this", "limit", name, "reason", d.Reason)
		return d, false
	}
	s.resume.Store(time.Now().Add(sekiPause).UnixNano()) // a dead Seki must not slow every request
	return d, false
}

// limiter is a token bucket per caller, kept in this process. It works
// without Redis and Seki; with several replicas, each one allows its own share.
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
	burst, perSecond := rl.burst, rl.perSecond
	if a.shared != nil && rl.secret {
		burst, perSecond = max(1, math.Floor(burst/2)), perSecond/2 // several servers, each alone
	}
	alone := newLimiter(burst, perSecond)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			caller := clientIP(r)
			if s, ok := sessionFrom(r.Context()); ok && !s.Operator {
				caller = s.UserID.String()
			}
			by, allowed, wait := "server", false, time.Duration(float64(time.Second)/perSecond)
			var d seki.Decision
			ok := false
			if a.shared != nil {
				d, ok = a.shared.decide(r.Context(), rl.name, caller)
			}
			if ok {
				by, allowed, wait = "all", d.Allowed, d.RetryAfter
			} else {
				allowed = alone.allow(caller, time.Now())
			}
			if !allowed {
				limited.WithLabelValues(rl.name, by, "refused").Inc()
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
				writeError(w, r, errRateLimited)
				return
			}
			limited.WithLabelValues(rl.name, by, "allowed").Inc()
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
