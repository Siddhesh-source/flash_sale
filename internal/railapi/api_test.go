package railapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/admission"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/cashier"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakeid"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakepay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/identity"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/razorpay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
	"github.com/Siddhesh-source/tatkal-booking-engine/migrations"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testConfig = Config{Secret: strings.Repeat("test secret ", 4), OperatorPassword: "operator password",
	OperatorKey: []byte("sixteen bytes and more"), ProofBits: 4, RunProvider: "fakepay", PublicURL: "http://example.com"}

// app is the real router over a real Postgres and Redis.
type app struct {
	t     *testing.T
	db    *pgxpool.Pool
	store *booking.Store
	bank  *fakepay.Server
	from  string // the address of everyone in this test
	asks  *fakeid.Server
	post  *mailbox
	http.Handler
}

func newApp(t *testing.T) app {
	t.Helper()
	dbURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL and TEST_REDIS_URL must be set in CI")
		}
		t.Skip("TEST_DATABASE_URL and TEST_REDIS_URL not set")
	}
	require.NoError(t, migrations.UpURL(t.Context(), dbURL))
	db, err := pgxpool.New(t.Context(), dbURL)
	require.NoError(t, err)
	t.Cleanup(db.Close)
	return appWith(t, db, redis.NewClient(newRedis(t)), testRules)
}

func newRedis(t *testing.T) *redis.Options {
	t.Helper()
	opts, err := redis.ParseURL(os.Getenv("TEST_REDIS_URL"))
	require.NoError(t, err)
	return opts
}

var testRules = waitingroom.Rules{Rate: 1000, Turn: time.Minute, FrontPerAddress: 4}

func appWith(t *testing.T, db *pgxpool.Pool, rdb *redis.Client, rules waitingroom.Rules) app {
	t.Cleanup(func() { _ = rdb.Close() })
	store := booking.New(db, booking.DefaultRules())
	bank := fakepay.New(fakepay.Config{KeySecret: "key secret", WebhookSecret: "hook secret"})
	t.Cleanup(bank.Close)
	front := httptest.NewServer(bank)
	t.Cleanup(front.Close)
	client, err := razorpay.New(razorpay.Config{Name: "fakepay", URL: front.URL, KeyID: fakepay.KeyID, KeySecret: "key secret",
		WebhookSecrets: []string{"hook secret"}, CheckoutScript: front.URL + "/checkout.js"})
	require.NoError(t, err)
	var asks *fakeid.Server
	door := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asks.ServeHTTP(w, r) }))
	t.Cleanup(door.Close)
	asks, err = fakeid.New(door.URL, "client", "client secret")
	require.NoError(t, err)
	cfg, post := testConfig, &mailbox{}
	cfg.Google = identity.NewGoogle(door.URL, "client", "client secret", cfg.PublicURL+"/auth/google/callback", cfg.Secret)
	cfg.SendMail = post.send
	api := New(store, identity.NewUsers(db, testConfig.Secret), waitingroom.New(rdb, rules, testConfig.Secret), db.Ping,
		cashier.New(store, client), []*razorpay.Client{client}, cfg)
	return app{t: t, db: db, store: store, bank: bank, asks: asks, post: post, from: fmt.Sprintf("10.%d.%d.%d:1", rand.IntN(256), rand.IntN(256), rand.IntN(256)), Handler: api.Router()}
}

// withoutRedis is the same app after Redis has gone away.
func (a app) withoutRedis() app {
	return appWith(a.t, a.db, redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1}), testRules)
}

func (a app) openRun() string {
	a.t.Helper()
	id, err := a.store.CreateRun(a.t.Context(), booking.NewRun{
		OriginDate: time.Now(), Class: booking.ThreeAC, Provider: "fakepay", Coaches: 1,
		OpensAt: time.Now().Add(-time.Hour), ChartAt: time.Now().Add(6 * time.Hour),
	})
	require.NoError(a.t, err)
	return id.String()
}

type reply struct {
	status int
	body   string
	json   map[string]any
	header http.Header
}

func (r reply) str(key string) string { s, _ := r.json[key].(string); return s }

// cookie returns a cookie as the browser sends it back, or "" if it was not set.
func (r reply) cookie(name string) string {
	for _, c := range (&http.Response{Header: r.header}).Cookies() {
		if c.Name == name && c.MaxAge > 0 {
			return c.Name + "=" + c.Value
		}
	}
	return ""
}

func (a app) call(method, path, cookies string, body any, headers ...string) reply {
	a.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(a.t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequestWithContext(a.t.Context(), method, path, &buf)
	req.RemoteAddr = a.from
	if cookies != "" {
		req.Header.Set("Cookie", cookies)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, req)
	r := reply{status: rec.Code, body: rec.Body.String(), header: rec.Header()}
	_ = json.Unmarshal(rec.Body.Bytes(), &r.json)
	followsContract(a.t, method, path, r)
	return r
}

type guest struct {
	token, id string            // the token is the whole cookie
	tickets   map[string]string // by run
}

func (a app) guest(name string) guest {
	a.t.Helper()
	r := a.call("POST", "/auth/guest", "", map[string]string{"display_name": name})
	require.Equal(a.t, http.StatusCreated, r.status, r.body)
	return guest{r.cookie(sessionCookie), r.str("user_id"), map[string]string{}}
}

func (a app) join(run string, g guest) reply {
	a.t.Helper()
	q := a.call("GET", "/api/runs/"+run+"/queue", g.token, nil)
	c, ok := q.json["challenge"].(map[string]any)
	require.True(a.t, ok, q.body)
	proof := admission.Solve(c["text"].(string), int(c["bits"].(float64)))
	r := a.call("POST", "/api/runs/"+run+"/queue", g.token, map[string]string{"proof": proof})
	g.tickets[run] = r.str("ticket")
	return r
}

func (a app) verify(run string, g guest) {
	a.t.Helper()
	code := a.call("POST", "/api/runs/"+run+"/otp", g.token, nil)
	require.Equal(a.t, true, code.json["simulated"], code.body)
	r := a.call("POST", "/api/runs/"+run+"/otp/verify", g.token, map[string]string{"code": code.str("code")})
	require.Equal(a.t, http.StatusNoContent, r.status, r.body)
}

func (a app) waitForTurn(run string, g guest) {
	a.t.Helper()
	require.Eventually(a.t, func() bool {
		return a.call("GET", "/api/runs/"+run+"/queue", g.token, nil, "Queue-Ticket", g.tickets[run]).str("state") == "admitted"
	}, 3*time.Second, 100*time.Millisecond)
}

func (a app) book(run string, g guest, key string) reply {
	return a.call("POST", "/api/runs/"+run+"/bookings", g.token, map[string]any{
		"from": 0, "to": 3, "passengers": []map[string]any{{"name": "Asha Secret", "age": 31, "gender": "F"}},
	}, "Idempotency-Key", key)
}

func (a app) admittedGuest(run string) guest {
	a.t.Helper()
	g := a.guest("Asha")
	require.Equal(a.t, http.StatusOK, a.join(run, g).status)
	a.waitForTurn(run, g)
	a.verify(run, g)
	return g
}

func assertProblem(t *testing.T, r reply, status int, code string) {
	t.Helper()
	assert.Equal(t, status, r.status, r.body)
	assert.Equal(t, code, r.str("code"))
}

func TestHoldAndReleaseThroughTheAPI(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)

	free := a.call("GET", "/api/runs/"+run+"/availability?from=0&to=3", "", nil)
	assert.EqualValues(t, 72, free.json["free_berths"])
	b := a.book(run, g, "one")
	require.Equal(t, http.StatusCreated, b.status, b.body)
	assert.Equal(t, "held", b.str("status"))
	assert.Equal(t, free.json["fare_paise"], b.json["fare_paise"])
	assert.NotContains(t, b.body, "hold_expires", "the settling allowance is not advertised")
	assertProblem(t, a.book(run, g, "two"), http.StatusConflict, "already_booked")

	released := a.call("POST", "/api/bookings/"+b.str("id")+"/release", g.token, nil)
	assert.Equal(t, "released", released.str("status"))
	assert.Contains(t, a.call("GET", "/api/bookings", g.token, nil).body, b.str("id"))
	free = a.call("GET", "/api/runs/"+run+"/availability?from=0&to=3", "", nil)
	assert.EqualValues(t, 72, free.json["free_berths"])
}

// R1: a typed name used to sign in as that person, and "admin" as an operator.
func TestANameOpensNoAccount(t *testing.T) {
	a := newApp(t)
	first, second := a.guest("admin"), a.guest("admin")
	assert.NotEqual(t, first.id, second.id)
	newRun := map[string]any{"class": "3A", "coaches": 1, "opens_in_seconds": 60}
	assertProblem(t, a.call("POST", "/admin/runs", first.token, newRun), http.StatusUnauthorized, "unauthorized")

	// Sessions use a key derived from the secret, not the secret itself.
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256"}`)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"`+first.id+`","exp":4102444800}`))
	mac := hmac.New(sha256.New, []byte(testConfig.Secret))
	mac.Write([]byte(claims))
	forged := claims + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	assertProblem(t, a.call("GET", "/api/bookings", sessionCookie+"="+forged, nil), http.StatusUnauthorized, "unauthorized")

	assertProblem(t, a.call("POST", "/auth/operator", "", map[string]string{"password": "wrong"}), http.StatusUnauthorized, "unauthorized")
	operator := a.operator()
	created := a.call("POST", "/admin/runs", operator, newRun)
	assert.Equal(t, http.StatusCreated, created.status, created.body)
	assert.Equal(t, "scheduled", created.str("status"))
	assertProblem(t, a.call("GET", "/api/bookings", operator, nil), http.StatusUnauthorized, "unauthorized")
}

func TestRecoveryCodeWorksOnce(t *testing.T) {
	a := newApp(t)
	g := a.admittedGuest(a.openRun())
	code := a.call("POST", "/api/account/recovery-code", g.token, nil).str("recovery_code")
	require.NotEmpty(t, code)
	r := a.call("POST", "/auth/recover", "", map[string]string{"recovery_code": strings.ToLower(code)})
	require.Equal(t, http.StatusOK, r.status, r.body)
	assert.Equal(t, g.id, r.str("user_id"))
	assert.NotEmpty(t, r.cookie(sessionCookie))
	r = a.call("POST", "/auth/recover", "", map[string]string{"recovery_code": code})
	assertProblem(t, r, http.StatusUnauthorized, "bad_recovery_code")
}

// R2: never joining the queue used to skip it.
func TestNobodyBooksWithoutATurn(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.guest("Asha")
	assertProblem(t, a.book(run, g, "k"), http.StatusForbidden, "not_admitted")
	c := a.call("GET", "/api/runs/"+run+"/queue", g.token, nil).json["challenge"].(map[string]any)
	wrong := "x"
	for admission.ValidProof(c["text"].(string), wrong, testConfig.ProofBits) {
		wrong += "x"
	}
	r := a.call("POST", "/api/runs/"+run+"/queue", g.token, map[string]string{"proof": wrong})
	assertProblem(t, r, http.StatusForbidden, "proof_required")

	a.join(run, g)
	a.waitForTurn(run, g)
	assertProblem(t, a.book(run, g, "k"), http.StatusForbidden, "otp_required")
	a.verify(run, g)
	assert.Equal(t, http.StatusCreated, a.book(run, g, "k").status)

	// A turn on one run is no turn on another.
	assertProblem(t, a.book(a.openRun(), g, "k"), http.StatusForbidden, "not_admitted")
}

// Bots book the moment their turn starts. People need a few seconds.
func TestBeingFastWinsNothing(t *testing.T) {
	a := newApp(t)
	opts, err := redis.ParseURL(os.Getenv("TEST_REDIS_URL"))
	require.NoError(t, err)
	rules := testRules
	rules.Pause = 1500 * time.Millisecond
	a = appWith(t, a.db, redis.NewClient(opts), rules)
	run := a.openRun()
	g := a.admittedGuest(run)
	assertProblem(t, a.book(run, g, "k"), http.StatusForbidden, "too_soon")
	from, err := time.Parse(time.RFC3339Nano, a.call("GET", "/api/runs/"+run+"/queue", g.token, nil).str("books_from"))
	require.NoError(t, err)
	time.Sleep(time.Until(from) + 5*time.Millisecond)
	assert.Equal(t, http.StatusCreated, a.book(run, g, "k").status)
}

func TestQueueBeforeOpeningAdmitsNobody(t *testing.T) {
	a := newApp(t)
	id, err := a.store.CreateRun(t.Context(), booking.NewRun{OriginDate: time.Now(), Class: booking.Sleeper, Provider: "fakepay", Coaches: 1,
		OpensAt: time.Now().Add(time.Hour), ChartAt: time.Now().Add(6 * time.Hour)})
	require.NoError(t, err)
	g := a.guest("Asha")
	assert.Equal(t, "waiting", a.join(id.String(), g).str("state"))
	assertProblem(t, a.call("POST", "/api/runs/"+id.String()+"/otp", g.token, nil), http.StatusForbidden, "not_admitted")
	assertProblem(t, a.book(id.String(), g, "k"), http.StatusForbidden, "not_admitted")
}

// R6: public events used to carry other people's IDs.
func TestPublicViewsNameNobody(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	b := a.book(run, g, "k")
	require.Equal(t, http.StatusCreated, b.status, b.body)
	snap := a.call("GET", "/api/runs/"+run+"/snapshot", "", nil)
	assert.Contains(t, snap.body, `"held"`)
	for _, private := range []string{g.id, b.str("id"), "Asha"} {
		assert.NotContains(t, snap.body, private)
	}
	stranger := a.guest("Ravi")
	for _, path := range []string{"/api/bookings/" + b.str("id"), "/api/pnr/DEMO-000000"} {
		assertProblem(t, a.call("GET", path, stranger.token, nil), http.StatusNotFound, "not_found")
	}
	assertProblem(t, a.call("POST", "/api/bookings/"+b.str("id")+"/release", stranger.token, nil), http.StatusNotFound, "not_found")
}

func TestSearchFindsTheTrainsThatGoThere(t *testing.T) {
	a := newApp(t)
	require.NoError(t, a.store.KeepOnSale(t.Context(), "fakepay"))

	places := a.call("GET", "/api/stations", "", nil)
	assert.Contains(t, places.body, `{"code":"ST","name":"Surat"}`)

	date := time.Now().In(booking.IST).AddDate(0, 0, 1).Format(time.DateOnly)
	find := func(from, to string) (trains []foundTrain) {
		r := a.call("GET", "/api/search?from="+from+"&to="+to+"&date="+date, "", nil)
		require.Equal(t, http.StatusOK, r.status, r.body)
		var body searchResponse
		require.NoError(t, json.Unmarshal([]byte(r.body), &body))
		assert.WithinDuration(t, time.Now(), body.AsOf, 5*time.Second)
		return body.Trains
	}
	trains := find("BCT", "NDLS")
	require.GreaterOrEqual(t, len(trains), 3)
	for i, tr := range trains {
		assert.Equal(t, date, tr.DepartsAt.In(booking.IST).Format(time.DateOnly), "the day you leave")
		assert.True(t, tr.DepartsAt.Before(tr.ArrivesAt))
		assert.True(t, i == 0 || !tr.DepartsAt.Before(trains[i-1].DepartsAt), "in order of departure")
		for _, c := range tr.Classes {
			v := a.call("GET", fmt.Sprintf("/api/runs/%s/availability?from=%d&to=%d", c.RunID, tr.From, tr.To), "", nil)
			assert.EqualValues(t, v.json["free_berths"], c.FreeBerths)
			assert.EqualValues(t, v.json["fare_paise"], c.FarePaise)
			run := a.call("GET", "/api/runs/"+c.RunID.String(), "", nil)
			assert.Len(t, run.json["classes"], len(tr.Classes), "a run knows its other classes")
		}
	}
	assert.NotContains(t, a.call("GET", "/api/search?from=BCT&to=NDLS&date=2020-01-01", "", nil).body, "run_id")
	for query, code := range map[string]string{
		"from=ST&to=XX&date=" + date:   "unknown_station",
		"to=ST&date=" + date:           "unknown_station",
		"from=ST&to=ST&date=" + date:   "invalid_request",
		"from=ST&to=KOTA":              "invalid_date",
		"from=ST&to=KOTA&date=31-1-27": "invalid_date",
	} {
		assertProblem(t, a.call("GET", "/api/search?"+query, "", nil), http.StatusBadRequest, code)
	}

	next := a.call("GET", "/api/openings", "", nil)
	assert.NotEmpty(t, next.json["openings"], next.body)
	assert.NotEmpty(t, next.str("now"), "for the countdown")
}

func TestPNRIsForItsOwner(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	b := a.book(run, g, "k")
	pnr := "DEMO-" + strings.ToUpper(uuid.NewString()[:6])
	_, err := a.db.Exec(t.Context(), `UPDATE bookings SET status = 'booked', pnr = $2 WHERE id = $1`, b.str("id"), pnr)
	require.NoError(t, err)
	assert.Equal(t, b.str("id"), a.call("GET", "/api/pnr/"+pnr, g.token, nil).str("id"))
	assertProblem(t, a.call("GET", "/api/pnr/"+pnr, a.guest("Ravi").token, nil), http.StatusNotFound, "not_found")
}

// R7: tokens used to work in URLs, where they end up in logs.
func TestTokenInURLIsIgnored(t *testing.T) {
	a := newApp(t)
	g := a.guest("Asha")
	for _, name := range []string{"access_token", "token"} {
		assertProblem(t, a.call("GET", "/api/bookings?"+name+"="+g.token, "", nil), http.StatusUnauthorized, "unauthorized")
	}
}

// R8: a retry after a lost reply used to answer "not found".
func TestRetryAfterALostReply(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	first := a.book(run, g, "k") // imagine this reply never arrives
	require.Equal(t, http.StatusCreated, first.status, first.body)

	// The turn is gone and so is Redis. The retry still gets its booking.
	gone := a.withoutRedis()
	again := gone.book(run, g, "k")
	assert.Equal(t, http.StatusOK, again.status, again.body)
	assert.Equal(t, first.str("id"), again.str("id"))

	changed := gone.call("POST", "/api/runs/"+run+"/bookings", g.token, map[string]any{
		"from": 0, "to": 2, "passengers": []map[string]any{{"name": "Asha Secret", "age": 31, "gender": "F"}},
	}, "Idempotency-Key", "k")
	assertProblem(t, changed, http.StatusUnprocessableEntity, "idempotency_key_reused")

	a.call("POST", "/api/bookings/"+first.str("id")+"/release", g.token, nil)
	assert.Equal(t, "released", a.book(run, g, "k").str("status"), "a late retry reports what happened")
}

// R9: metrics used to be public, with names and addresses in the labels.
func TestMetricsArePrivateAndAnonymous(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	assert.Equal(t, http.StatusNotFound, a.call("GET", "/metrics", "", nil).status)
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	text := fmt.Sprint(families)
	assert.Contains(t, text, "/api/runs/{id}/queue")
	for _, private := range []string{g.id, run, strings.TrimSuffix(a.from, ":1")} {
		assert.NotContains(t, text, private)
	}
}

// R10: a Redis error used to fail every route.
func TestWithoutRedisOnlyNewBookingsPause(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	b := a.book(run, g, "k")
	require.Equal(t, http.StatusCreated, b.status, b.body)

	gone := a.withoutRedis()
	other := gone.guest("Ravi")
	for _, r := range []reply{
		gone.book(run, other, "k"),
		gone.call("GET", "/api/runs/"+run+"/queue", other.token, nil),
		gone.call("POST", "/api/runs/"+run+"/otp", other.token, nil),
	} {
		assertProblem(t, r, http.StatusServiceUnavailable, "booking_paused")
	}
	for _, path := range []string{"/readyz", "/api/runs/" + run + "/snapshot", "/api/bookings/" + b.str("id")} {
		assert.Less(t, gone.call("GET", path, g.token, nil).status, 300, path)
	}
	assert.Equal(t, "released", gone.call("POST", "/api/bookings/"+b.str("id")+"/release", g.token, nil).str("status"))
}

func (a app) payFor(b reply, g guest) (order string, r fakepay.Receipt) {
	a.t.Helper()
	c := a.call("POST", "/api/bookings/"+b.str("id")+"/payment", g.token, map[string]string{"terms_version": booking.TermsVersion})
	require.Equal(a.t, http.StatusOK, c.status, c.body)
	r, problem := a.bank.Pay(c.str("order_id"), true)
	require.Empty(a.t, problem)
	return c.str("order_id"), r
}

func TestPayAndGetATicketWithoutRedis(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	b := a.book(run, g, "k")
	at := "/api/bookings/" + b.str("id")
	gone := a.withoutRedis()

	assertProblem(t, gone.call("POST", at+"/payment", g.token, map[string]string{}), http.StatusUnprocessableEntity, "consent_required")
	stranger := gone.guest("Ravi")
	assertProblem(t, gone.call("POST", at+"/payment", stranger.token, map[string]string{"terms_version": booking.TermsVersion}), http.StatusNotFound, "not_found")

	order, r := gone.payFor(b, g)
	assertProblem(t, gone.call("POST", at+"/payment/check", stranger.token, r), http.StatusNotFound, "not_found")
	forged := r
	forged.Signature = "forged"
	assertProblem(t, gone.call("POST", at+"/payment/check", g.token, forged), http.StatusUnauthorized, "bad_signature")
	ticket := gone.call("POST", at+"/payment/check", g.token, r)
	require.Equal(t, http.StatusOK, ticket.status, ticket.body)
	assert.Equal(t, "booked", ticket.str("status"))
	assert.Regexp(t, `^DEMO-[2-9A-HJ-NP-Z]{6}$`, ticket.str("pnr"))
	assert.Equal(t, "paid", ticket.json["payment"].(map[string]any)["state"])
	assert.Equal(t, ticket.str("pnr"), gone.call("GET", "/api/pnr/"+ticket.str("pnr"), g.token, nil).str("pnr"))
	full := gone.call("GET", at+"/ticket", g.token, nil)
	require.Equal(t, http.StatusOK, full.status, full.body)
	seat := full.json["passengers"].([]any)[0].(map[string]any)
	assert.Equal(t, "Asha Secret", seat["name"])
	assert.Equal(t, full.json["berths"].([]any)[0], seat["berth"])
	assert.Equal(t, "F101", full.json["run"].(map[string]any)["number"])
	var steps []any
	for _, s := range full.json["history"].([]any) {
		steps = append(steps, s.(map[string]any)["kind"])
	}
	assert.Equal(t, []any{"reserved", "paid"}, steps)
	assertProblem(t, gone.call("GET", at+"/ticket", stranger.token, nil), http.StatusNotFound, "not_found")
	assertProblem(t, gone.call("POST", at+"/payment", g.token, map[string]string{"terms_version": booking.TermsVersion}), http.StatusConflict, "booking_changed")
	for _, secret := range []string{ticket.str("pnr"), order, r.PaymentID} {
		assert.NotContains(t, a.call("GET", "/api/runs/"+run+"/snapshot", "", nil).body, secret)
	}
}

func TestWaitlistThroughTheAPI(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	_, err := a.db.Exec(t.Context(), `DELETE FROM berths WHERE run_id = $1 AND number > 1`, run)
	require.NoError(t, err)
	first, second := a.admittedGuest(run), a.admittedGuest(run)
	ask := func(g guest) reply {
		return a.call("POST", "/api/runs/"+run+"/waitlist", g.token, map[string]any{
			"from": 0, "to": 3, "passengers": []map[string]any{{"name": "Ravi Secret", "age": 40, "gender": "M"}},
		}, "Idempotency-Key", "w")
	}
	paid := func(b reply, g guest) reply {
		_, r := a.payFor(b, g)
		return a.call("POST", "/api/bookings/"+b.str("id")+"/payment/check", g.token, r)
	}
	assertProblem(t, ask(second), http.StatusConflict, "berths_available")
	ticket := paid(a.book(run, first, "k"), first)
	require.Equal(t, "booked", ticket.str("status"), ticket.body)
	assertProblem(t, a.book(run, second, "k"), http.StatusConflict, "no_berths")
	offer := ask(second)
	require.Equal(t, http.StatusCreated, offer.status, offer.body)
	assert.Equal(t, "wl_offered", offer.str("status"))
	waiting := paid(offer, second)
	assert.Equal(t, "waitlisted", waiting.str("status"), waiting.body)
	assert.EqualValues(t, 1, waiting.json["wl_number"])

	quoteAt := func(b reply) string { return "/api/bookings/" + b.str("id") + "/cancellation-quote" }
	cancelAt := func(b reply) string { return "/api/bookings/" + b.str("id") + "/cancel" }
	old := a.call("GET", quoteAt(waiting), second.token, nil)
	assert.EqualValues(t, 60_00, old.json["deduction_paise"])
	assertProblem(t, a.call("GET", quoteAt(waiting), first.token, nil), http.StatusNotFound, "not_found")
	assertProblem(t, a.call("POST", cancelAt(waiting), first.token, old.json), http.StatusNotFound, "not_found")
	assertProblem(t, a.call("POST", cancelAt(waiting), second.token, map[string]any{}), http.StatusConflict, "booking_changed")

	quote := a.call("GET", quoteAt(ticket), first.token, nil)
	assert.Equal(t, "cancelled", a.call("POST", cancelAt(ticket), first.token, quote.json).str("status"))
	assertProblem(t, a.call("POST", cancelAt(waiting), second.token, old.json), http.StatusConflict, "booking_changed")
	promoted := a.call("GET", "/api/bookings/"+waiting.str("id"), second.token, nil)
	assert.Equal(t, "booked", promoted.str("status"))
	assert.Contains(t, a.call("GET", "/api/notifications", second.token, nil).body, `"promoted"`)
	assert.JSONEq(t, `{"notifications": []}`, a.call("GET", "/api/notifications", first.token, nil).body)
}

func TestWebhookIsSavedOnlyWhenSigned(t *testing.T) {
	a := newApp(t)
	event := "evt_" + uuid.NewString()
	send := func(provider, signature string) reply {
		return a.call("POST", "/webhooks/"+provider, "", map[string]string{"event": "payment.captured"},
			"X-Razorpay-Signature", signature, "X-Razorpay-Event-Id", event)
	}
	signature := razorpay.Sign([]byte("{\"event\":\"payment.captured\"}\n"), "hook secret")
	saved := func() (n int) {
		require.NoError(t, a.db.QueryRow(t.Context(), `SELECT count(*) FROM payment_events WHERE event_id = $1`, event).Scan(&n))
		return n
	}
	assertProblem(t, send("fakepay", "forged"), http.StatusUnauthorized, "bad_signature")
	assertProblem(t, send("razorpay", signature), http.StatusUnauthorized, "bad_signature")
	assert.Zero(t, saved())
	for range 2 {
		assert.Equal(t, http.StatusOK, send("fakepay", signature).status)
	}
	assert.Equal(t, 1, saved())
}

func TestMoneyRoutesAreForOperators(t *testing.T) {
	a := newApp(t)
	g := a.guest("Asha")
	op := a.operator()
	resolve := "/admin/money/" + uuid.NewString() + "/resolve"
	for _, r := range [][2]string{{"GET", "/admin/money"}, {"POST", "/admin/money/compare"}, {"POST", resolve}} {
		assertProblem(t, a.call(r[0], r[1], g.token, nil), http.StatusUnauthorized, "unauthorized")
	}
	assert.Equal(t, http.StatusOK, a.call("GET", "/admin/money", op, nil).status)
	compared := a.call("POST", "/admin/money/compare", op, nil)
	assert.Equal(t, http.StatusOK, compared.status, compared.body)
	assertProblem(t, a.call("POST", resolve, op, map[string]string{"action": "refund"}), http.StatusNotFound, "not_found")
}

func TestFlushedRedisMeansJoiningAgain(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	opts, err := redis.ParseURL(os.Getenv("TEST_REDIS_URL"))
	require.NoError(t, err)
	rdb := redis.NewClient(opts)
	defer rdb.Close()
	// Delete this run's keys only, because other tests share the server.
	keys, err := rdb.Keys(t.Context(), "{run:"+run+"}:*").Result()
	require.NoError(t, err)
	require.NotEmpty(t, keys)
	require.NoError(t, rdb.Del(t.Context(), keys...).Err())

	assertProblem(t, a.book(run, g, "k"), http.StatusForbidden, "not_admitted")
	a.join(run, g)
	a.waitForTurn(run, g)
	a.verify(run, g)
	assert.Equal(t, http.StatusCreated, a.book(run, g, "k").status)
}

func TestLimiter(t *testing.T) {
	l := newLimiter(2, 1)
	now := time.Now()
	assert.True(t, l.allow("a", now))
	assert.True(t, l.allow("a", now))
	assert.False(t, l.allow("a", now))
	assert.True(t, l.allow("b", now), "callers do not share")
	assert.True(t, l.allow("a", now.Add(time.Second)))
	for i := range maxBuckets + 10 {
		l.allow(fmt.Sprint(i), now)
	}
	assert.LessOrEqual(t, len(l.buckets), maxBuckets)
}

func TestContractListsEveryRoute(t *testing.T) {
	spec, err := os.ReadFile("../../api/rail.yaml")
	require.NoError(t, err)
	var want []string
	path := ""
	line := regexp.MustCompile(`(?m)^(?:  (/\S*)|    (get|post|put|delete)):`)
	for _, m := range line.FindAllStringSubmatch(string(spec), -1) {
		if m[1] != "" {
			path = m[1]
		} else {
			want = append(want, strings.ToUpper(m[2])+" "+path)
		}
	}
	api := New(nil, nil, nil, func(context.Context) error { return nil }, nil, nil, testConfig)
	var got []string
	require.NoError(t, chi.Walk(api.Router().(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !slices.Contains(append([]string{"/assets/*", "/", "/book", "/rush"}, appPages...), route) {
			got = append(got, method+" "+route)
		}
		return nil
	}))
	slices.Sort(want)
	slices.Sort(got)
	assert.Equal(t, got, want)
}

// Someone who only waits leaves nothing behind.
func TestWaitingStoresNoAccount(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.guest("Asha")
	saved := func() (n int) {
		require.NoError(t, a.db.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE id = $1`, g.id).Scan(&n))
		return n
	}
	a.join(run, g)
	a.waitForTurn(run, g)
	assert.Zero(t, saved())
	a.verify(run, g)
	assert.Equal(t, 1, saved())
}

// If a database is restored from a backup, a session can outlive its account.
// The answer must be to sign in again, not an error.
func TestSessionOfALostAccount(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	_, err := a.db.Exec(t.Context(), `DELETE FROM sessions WHERE user_id = $1`, g.id)
	require.NoError(t, err)
	_, err = a.db.Exec(t.Context(), `DELETE FROM users WHERE id = $1`, g.id)
	require.NoError(t, err)
	assertProblem(t, a.book(run, g, "k"), http.StatusUnauthorized, "unauthorized")
}

func TestPickingBerths(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	pick := func(a app, g guest, key string, berths ...string) reply {
		return a.call("POST", "/api/runs/"+run+"/bookings", g.token, map[string]any{
			"from": 0, "to": 3, "berths": berths, "passengers": []map[string]any{{"name": "Asha", "age": 31, "gender": "F", "wish": "side"}},
		}, "Idempotency-Key", key)
	}
	first, second := a.admittedGuest(run), a.admittedGuest(run)
	b := pick(a, first, "k", "B1-9")
	require.Equal(t, http.StatusCreated, b.status, b.body)
	assert.Equal(t, "picked", b.str("seating"))
	ticket := a.call("GET", "/api/bookings/"+b.str("id")+"/ticket", first.token, nil)
	assert.Contains(t, ticket.body, `"wish":"side"`)

	gone := pick(a, second, "k", "B1-9")
	assertProblem(t, gone, http.StatusConflict, "berths_taken")
	assert.Len(t, gone.json["offer"], 1, gone.body)

	// The same server with a line that hardly moves, so somebody waits.
	db, err := redis.ParseURL(os.Getenv("TEST_REDIS_URL"))
	require.NoError(t, err)
	slow := appWith(t, a.db, redis.NewClient(db), waitingroom.Rules{Rate: 0.001, Turn: time.Minute, FrontPerAddress: 4})
	slow.join(run, slow.guest("Ravi"))
	assertProblem(t, pick(slow, second, "k2", "B1-10"), http.StatusConflict, "picking_closed")
	assert.Equal(t, http.StatusOK, pick(slow, first, "k", "B1-9").status, "a retry is not a new pick")
	assert.Equal(t, http.StatusCreated, pick(slow, second, "k3").status, "the engine still chooses")
}

// The status is all a waiting page reads, so a cache must be able to give it to
// everyone, and it must not name anyone.
func TestStatusIsForEveryone(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	path := "/api/runs/" + run + "/status?from=0&to=3"
	g := a.admittedGuest(run)
	require.Equal(t, http.StatusCreated, a.book(run, g, "k").status)
	var s reply
	require.Eventually(t, func() bool { // it may be a second old
		s = a.call("GET", path, "", nil)
		return s.status == http.StatusOK && s.json["free_berths"] == 71.0
	}, 3*time.Second, 50*time.Millisecond)
	assert.Equal(t, 72.0, a.call("GET", "/api/runs/"+run+"/status?from=3&to=6", "", nil).json["free_berths"])
	assert.Equal(t, 10.0, s.json["waitlist_places"])
	assert.NotContains(t, s.body, g.id)
	assert.Equal(t, s.body, a.call("GET", path, g.token, nil).body)

	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
	assert.Equal(t, "public, max-age=1", rec.Header().Get("Cache-Control"))
	assertProblem(t, a.call("GET", "/api/runs/"+uuid.NewString()+"/status?from=0&to=3", "", nil), http.StatusNotFound, "not_found")
	for _, journey := range []string{"", "?from=3&to=3", "?from=0&to=7", "?from=-1&to=3", "?from=0&to=99999999999999999999"} {
		assertProblem(t, a.call("GET", "/api/runs/"+run+"/status"+journey, "", nil), http.StatusBadRequest, "invalid_request")
	}
}

func TestOnlyTrustedProxiesNameTheClient(t *testing.T) {
	api := &API{cfg: Config{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}}
	for _, tc := range []struct{ name, peer, forwarded, want string }{
		{"direct", "198.51.100.7:5000", "", "198.51.100.7"},
		{"direct, with a made-up header", "198.51.100.7:5000", "203.0.113.9", "198.51.100.7"},
		{"through a proxy", "10.0.0.1:5000", "203.0.113.9", "203.0.113.9"},
		{"through a proxy, with a made-up start", "10.0.0.1:5000", "1.1.1.1, 203.0.113.9", "203.0.113.9"},
		{"through two proxies", "10.0.0.1:5000", "1.1.1.1, 203.0.113.9, 10.0.0.2", "203.0.113.9"},
		{"unreadable", "10.0.0.1:5000", "nonsense", "10.0.0.1"},
		{"IPv6 counts by /64", "[2001:db8:1:2:3:4:5:6]:5000", "", "2001:db8:1:2::/64"},
		{"IPv4 written as IPv6", "[::ffff:198.51.100.7]:5000", "", "198.51.100.7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			r.RemoteAddr = tc.peer
			if tc.forwarded != "" {
				r.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			got := ""
			api.realAddress(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = clientIP(r) })).
				ServeHTTP(httptest.NewRecorder(), r)
			assert.Equal(t, tc.want, got)
		})
	}
}
