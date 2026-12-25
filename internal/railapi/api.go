// Package railapi is the HTTP API and web page for booking berths.
package railapi

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/cashier"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/identity"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/razorpay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	requests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "http_requests_total", Help: "HTTP requests by route and status.",
	}, []string{"route", "method", "status"})
	requestTime = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "http_request_duration_seconds", Help: "HTTP request latency by route.",
		Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5},
	}, []string{"route", "method"})
)

//go:embed assets
var assets embed.FS

type Config struct {
	Secret           string // signs sessions, challenges and address hashes
	OperatorPassword string // empty turns operator sign-in off
	OperatorKey      []byte // of the operator's authenticator app
	ProofBits        int    // work needed to join a queue; one more doubles it
	RunProvider      string // who takes payment on runs an operator creates

	// TrustedProxies may name the client in X-Forwarded-For. From anyone else
	// the header is ignored, or a bot could have a new address each time.
	TrustedProxies []netip.Prefix

	PublicURL string           // where people reach this site, without a slash at the end
	Google    *identity.Google // nil turns this way in off
	// SendMail sends one message. nil turns email codes off.
	SendMail func(ctx context.Context, to, subject, text string) error
}

type API struct {
	bookings  *booking.Store
	cashier   *cashier.Cashier
	origins   string // of the payment providers, for the content security policy
	users     *identity.Users
	sessions  identity.Sessions
	room      *waitingroom.Room
	cfg       Config
	clientKey []byte
	foreign   *http.CrossOriginProtection
	ready     func(context.Context) error
	feed      *feed
	summaries *booking.Summaries

	recent    recent[uuid.UUID, booking.Run]
	statuses  recent[uuid.UUID, runStatus]
	snapshots recent[uuid.UUID, booking.Snapshot]
	places    recent[string, []booking.Place]
	opening   recent[string, []booking.Opening]
	searches  recent[route, searchResponse]
}

func New(bookings *booking.Store, users *identity.Users, room *waitingroom.Room, ready func(context.Context) error,
	cash *cashier.Cashier, providers []*razorpay.Client, cfg Config) *API {
	foreign := http.NewCrossOriginProtection()
	foreign.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeError(w, r, errForeign) }))
	return &API{
		bookings: bookings, users: users, room: room, ready: ready, cfg: cfg, feed: newFeed(bookings),
		summaries: booking.NewSummaries(bookings),
		cashier:   cash, origins: scriptOrigins(providers),
		sessions:  identity.NewSessions(cfg.Secret),
		clientKey: identity.DeriveKey(cfg.Secret, "client address"),
		foreign:   foreign,
	}
}

// Close ends every live stream, so the server can shut down.
func (a *API) Close() { a.feed.close() }

func (a *API) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(a.realAddress, middleware.RequestID, observe, recoverPanics, a.secureHeaders, a.foreign.Handler)

	files, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err) // the directory is compiled in
	}
	page := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, name) }
	}
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("run") { // where links to a run used to point
			http.Redirect(w, r, "/book?"+r.URL.RawQuery, http.StatusMovedPermanently)
			return
		}
		page("trains.html")(w, r)
	})
	r.Get("/book", page("book.html"))
	r.Get("/trips", page("trips.html"))
	r.Get("/account", page("account.html"))
	r.Get("/rush", page("rush.html"))
	r.Handle("/assets/*", http.StripPrefix("/assets/", http.FileServerFS(files)))
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r.Get("/readyz", handle(a.readiness))

	// Guests on one shared network count as one address here.
	r.With(limit(newLimiter(30, 1))).Post("/auth/guest", handle(a.createGuest))
	secrets := limit(newLimiter(5, 0.1))
	r.Get("/auth/session", handle(a.whoAmI))
	r.With(secrets).Post("/auth/move", handle(a.moveSession))
	r.With(secrets).Post("/auth/recover", handle(a.recoverGuest))
	r.With(limit(newLimiter(20, 0.5))).Get("/auth/google", a.startGoogle)
	r.With(limit(newLimiter(20, 0.5))).Get("/auth/google/callback", a.finishGoogle)
	r.With(limit(newLimiter(5, 0.1))).Post("/auth/email", handle(a.emailCode))
	r.With(limit(newLimiter(10, 0.2))).Post("/auth/email/verify", handle(a.checkEmailCode))
	r.With(limit(newLimiter(10, 0.5))).Post("/auth/sign-out", handle(a.signOut))
	r.With(limit(newLimiter(5, 0.1))).Post("/auth/operator", handle(a.signInOperator))
	r.Post("/auth/operator/sign-out", handle(a.signOutOperator))
	r.Post("/webhooks/{provider}", handle(a.webhook)) // the signature is the only way in
	r.Route("/admin", func(r chi.Router) {
		r.Use(a.signedIn(operatorCookie))
		r.Post("/runs", handle(a.createRun))
		r.Get("/money", handle(a.moneyToWatch))
		r.Post("/money/{id}/resolve", handle(a.resolveReview))
		r.Post("/money/compare", handle(a.compareMoney))
		r.Put("/rush/faults", handle(a.setFaults))
		r.Post("/rush/restart", handle(a.restartRush))
	})

	r.Route("/api", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(limit(newLimiter(120, 30)))
			r.Get("/stations", handle(a.stations))
			r.Get("/search", handle(a.search))
			r.Get("/openings", handle(a.openings))
			r.Get("/runs/{id}", handle(a.getRun))
			r.Get("/runs/{id}/availability", handle(a.availability))
			r.Get("/runs/{id}/snapshot", handle(a.snapshot))
			r.Get("/runs/{id}/status", handle(a.status))
			r.Get("/rush", handle(a.currentRush))
			r.With(limit(newLimiter(10, 1))).Get("/runs/{id}/stream", handle(a.stream))
			r.With(limit(newLimiter(5, 0.5))).Post("/runs/{id}/double-sell", handle(a.doubleSell))
		})
		r.Group(func(r chi.Router) {
			r.Use(a.signedIn(sessionCookie), limit(newLimiter(30, 5)))
			r.Get("/runs/{id}/queue", handle(a.queuePosition))
			r.Post("/runs/{id}/queue", handle(a.joinQueue))

			r = r.With(a.notSignedOut) // everything below reads the database anyway
			r.Post("/runs/{id}/otp/verify", handle(a.checkCode))
			r.With(limit(newLimiter(5, 0.1))).Post("/runs/{id}/otp", handle(a.sendCode))
			r.Post("/runs/{id}/bookings", handle(a.book(false)))
			r.Post("/runs/{id}/waitlist", handle(a.book(true)))
			r.Get("/bookings", handle(a.listBookings))
			r.Get("/bookings/{id}", handle(a.getBooking))
			r.Get("/bookings/{id}/ticket", handle(a.ticket))
			r.Post("/bookings/{id}/release", handle(a.release))
			r.Post("/bookings/{id}/payment", handle(a.startPayment))
			r.Post("/bookings/{id}/payment/check", handle(a.checkPayment))
			r.Get("/bookings/{id}/cancellation-quote", handle(a.cancellationQuote))
			r.Post("/bookings/{id}/cancel", handle(a.cancel))
			r.Get("/pnr/{pnr}", handle(a.byPNR))
			r.Get("/notifications", handle(a.notifications))
			r.Get("/account", handle(a.account))
			r.Delete("/account", handle(a.deleteAccount))
			r.Post("/account/recovery-code", handle(a.newRecoveryCode))
			r.With(limit(newLimiter(3, 0.05))).Get("/account/data", handle(a.download))
			r.Delete("/account/devices", handle(a.endAllDevices))
			r.Delete("/account/devices/{id}", handle(a.endDevice))
		})
	})
	return r
}

// handle turns a handler that returns an error into an http.HandlerFunc.
func handle(fn func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			writeError(w, r, err)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) error {
	w.Header().Set("Content-Type", "application/json")
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // a write error means the client went away
	return nil
}

func readJSON(w http.ResponseWriter, r *http.Request, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return newProblem(http.StatusBadRequest, "invalid_request", "The request body is not valid.")
	}
	return nil
}

func pathID(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return uuid.Nil, booking.ErrNotFound
	}
	return id, nil
}

type sessionKey struct{}

func sessionFrom(ctx context.Context) (identity.Session, bool) {
	s, ok := ctx.Value(sessionKey{}).(identity.Session)
	return s, ok
}

// userID is safe only behind the passenger middleware.
func userID(r *http.Request) uuid.UUID {
	s, _ := sessionFrom(r.Context())
	return s.UserID
}

// observe logs and counts each request by route pattern. Neither the log nor
// the labels contain a user or an address.
func observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		route := chi.RouteContext(r.Context()).RoutePattern()
		if route == "" {
			route = "unmatched"
		}
		status := ww.Status()
		if status == 0 {
			status = http.StatusOK
		}
		requests.WithLabelValues(route, r.Method, strconv.Itoa(status)).Inc()
		requestTime.WithLabelValues(route, r.Method).Observe(time.Since(start).Seconds())
		slog.DebugContext(r.Context(), "request", "id", middleware.GetReqID(r.Context()), "method", r.Method,
			"route", route, "status", status, "duration", time.Since(start))
	})
}

func recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(v) // on purpose: cut the connection
				}
				writeError(w, r, fmt.Errorf("panic: %v", v))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (a *API) secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", fmt.Sprintf(
			"default-src 'self'; script-src 'self'%[1]s; connect-src 'self'%[1]s; frame-src%[1]s; "+
				"frame-ancestors 'none'; base-uri 'none'; form-action 'self'", a.origins))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
