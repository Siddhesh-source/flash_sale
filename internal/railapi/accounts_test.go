package railapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakeid"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/identity"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mailbox takes the mail of a test.
type mailbox struct {
	mu   sync.Mutex
	down bool
	last map[string]string // by address
}

func (m *mailbox) send(_ context.Context, to, _, text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return errors.New("the mail server is down")
	}
	if m.last == nil {
		m.last = map[string]string{}
	}
	m.last[to] = text
	return nil
}

func (m *mailbox) code(to string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return regexp.MustCompile(`\b\d{6}\b`).FindString(m.last[to])
}

func (a app) operator() string {
	a.t.Helper()
	_, text, err := identity.NewSessions(testConfig.Secret).ForOperator()
	require.NoError(a.t, err)
	return operatorCookie + "=" + text
}

func somebody() string { return "p" + strings.ReplaceAll(uuid.NewString(), "-", "") }

// google signs a person in, starting with these cookies.
func (a app) google(p fakeid.Person, cookies, next string) reply {
	a.t.Helper()
	back, attempt := a.toGoogle(p, next)
	return a.call("GET", back, cookies+"; "+attempt, nil)
}

// toGoogle goes as far as the provider and returns the way back.
func (a app) toGoogle(p fakeid.Person, next string) (back, attempt string) {
	a.t.Helper()
	a.asks.Be(p)
	start := a.call("GET", "/auth/google?next="+url.QueryEscape(next), "", nil)
	require.Equal(a.t, http.StatusSeeOther, start.status, start.body)
	there, err := url.Parse(start.header.Get("Location"))
	require.NoError(a.t, err)
	rec := httptest.NewRecorder()
	a.asks.ServeHTTP(rec, httptest.NewRequestWithContext(a.t.Context(), "GET", there.RequestURI(), nil))
	require.Equal(a.t, http.StatusFound, rec.Code, rec.Body.String())
	home, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(a.t, err)
	return home.RequestURI(), start.cookie(googleCookie)
}

func (a app) email(address, cookies string) reply {
	a.t.Helper()
	sent := a.call("POST", "/auth/email", "", map[string]string{"email": address})
	require.Equal(a.t, http.StatusAccepted, sent.status, sent.body)
	return a.call("POST", "/auth/email/verify", cookies, map[string]string{"id": sent.str("id"), "code": a.post.code(strings.ToLower(address))})
}

func (a app) whoIs(cookies string) (id string, account bool) {
	a.t.Helper()
	u, _ := a.call("GET", "/auth/session", cookies, nil).json["user"].(map[string]any)
	id, _ = u["user_id"].(string)
	account, _ = u["account"].(bool)
	return id, account
}

func TestGoogleSignsPeopleIn(t *testing.T) {
	a := newApp(t)
	asha := fakeid.Person{Subject: somebody(), Email: somebody() + "@gmail.com", Name: "Asha"}
	in := a.google(asha, "", "/book?run=1&class=3A")
	assert.Equal(t, "/book?class=3A&run=1", in.header.Get("Location"), in.body)
	session := in.cookie(sessionCookie)
	id, account := a.whoIs(session)
	assert.True(t, account)

	for _, c := range (&http.Response{Header: in.header}).Cookies() {
		assert.True(t, c.HttpOnly && c.Secure && c.SameSite == http.SameSiteLaxMode && c.Path == "/" && c.Domain == "", c.Name)
	}
	again := a.google(asha, "", "/trips").cookie(sessionCookie)
	assert.NotEqual(t, session, again)
	same, _ := a.whoIs(again)
	assert.Equal(t, id, same)

	profile := a.call("GET", "/api/account", again, nil)
	assert.Equal(t, asha.Email, profile.str("email"))
	assert.Len(t, profile.json["devices"], 2)
}

func TestGoogleAnswersWeRefuse(t *testing.T) {
	a := newApp(t)
	asha := fakeid.Person{Subject: somebody(), Email: somebody() + "@gmail.com", Name: "Asha"}
	refused := func(t *testing.T, r reply) {
		t.Helper()
		assert.Equal(t, "/account?problem=google", r.header.Get("Location"), r.body)
		assert.Empty(t, r.cookie(sessionCookie))
	}
	for name, change := range map[string]func(*fakeid.Person){
		"wrong nonce":    func(p *fakeid.Person) { p.Nonce = "another sign-in" },
		"wrong audience": func(p *fakeid.Person) { p.Audience = "another client" },
		"wrong issuer":   func(p *fakeid.Person) { p.Issuer = "https://example.org" },
		"expired token":  func(p *fakeid.Person) { p.Age = 2 * time.Hour },
		"wrong key":      func(p *fakeid.Person) { p.WrongKey = true },
	} {
		t.Run(name, func(t *testing.T) {
			p := asha
			change(&p)
			refused(t, a.google(p, "", "/trips"))
		})
	}
	t.Run("wrong state", func(t *testing.T) {
		back, attempt := a.toGoogle(asha, "/trips")
		u, _ := url.Parse(back)
		refused(t, a.call("GET", "/auth/google/callback?state=guess&code="+u.Query().Get("code"), attempt, nil))
	})
	t.Run("another browser", func(t *testing.T) {
		back, _ := a.toGoogle(asha, "/trips")
		refused(t, a.call("GET", back, "", nil))
		_, mine := a.toGoogle(asha, "/trips")
		refused(t, a.call("GET", back, mine, nil))
	})
	t.Run("reused code", func(t *testing.T) {
		back, attempt := a.toGoogle(asha, "/trips")
		require.NotEmpty(t, a.call("GET", back, attempt, nil).cookie(sessionCookie))
		refused(t, a.call("GET", back, attempt, nil))
	})
	t.Run("changed attempt", func(t *testing.T) {
		back, attempt := a.toGoogle(asha, "/trips")
		refused(t, a.call("GET", back, strings.Replace(attempt, "=", "=x", 1), nil))
	})
}

func TestSignInReturnsOnlyToOurPages(t *testing.T) {
	for next, want := range map[string]string{
		"/trips": "/trips", "/book?run=1": "/book?run=1", "": "/account",
		"https://evil.example/": "/account", "//evil.example/book": "/account", `/\evil.example`: "/account", `\\evil.example`: "/account",
		"/book/../../evil": "/account", "/book/..%2f..%2fevil": "/account", "/book/7?from=PUNE": "/book/7?from=PUNE", "/tickets/A%0aB": "/tickets/A%0aB", "/book/7/8": "/account", "/rush": "/account", "javascript:alert(1)": "/account", "/auth/google": "/account", "/book?a=\r\nSet-Cookie: x": "/account",
		"http:/book": "/account", "//x@/book": "/account", "/%2f/evil.example": "/account",
	} {
		assert.Equal(t, want, ownPage(next), "%q", next)
	}
	a := newApp(t)
	in := a.google(fakeid.Person{Subject: somebody()}, "", "https://evil.example/trips")
	assert.Equal(t, "/account", in.header.Get("Location"))
	assert.NotEmpty(t, in.cookie(sessionCookie))
}

// Someone could claim an address at a provider and walk into the account of its
// owner, so only an address that was proved, and stays with one person, joins.
func TestAccountsDoNotJoinByAClaimedAddress(t *testing.T) {
	a := newApp(t)
	gmail, company := somebody()+"@gmail.com", somebody()+"@company.example"
	owner, _ := a.whoIs(a.email(gmail, "").cookie(sessionCookie))
	staff, _ := a.whoIs(a.email(company, "").cookie(sessionCookie))
	require.NotEmpty(t, owner)

	claim, _ := a.whoIs(a.google(fakeid.Person{Subject: somebody(), Email: gmail, Unverified: true}, "", "").cookie(sessionCookie))
	require.NotEmpty(t, claim)
	assert.NotEqual(t, owner, claim, "the provider did not check this address")
	successor, _ := a.whoIs(a.google(fakeid.Person{Subject: somebody(), Email: company}, "", "").cookie(sessionCookie))
	assert.NotEqual(t, staff, successor, "a company gives addresses to new people")

	me := fakeid.Person{Subject: somebody(), Email: strings.ToUpper(gmail)}
	joined, _ := a.whoIs(a.google(me, "", "").cookie(sessionCookie))
	assert.Equal(t, owner, joined, "Gmail checked it and never gives it to someone else")
	me.Email = "new" + gmail
	moved, _ := a.whoIs(a.google(me, "", "").cookie(sessionCookie))
	assert.Equal(t, owner, moved, "the provider's ID decides, whatever the address is now")
}

// The four cases of a guest who signs in.

func TestGuestBecomesANewAccount(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	held := a.book(run, g, "k")
	require.Equal(t, http.StatusCreated, held.status, held.body)
	code := a.call("POST", "/api/account/recovery-code", g.token, nil).str("recovery_code")
	phone := a.call("POST", "/auth/recover", "", map[string]string{"recovery_code": code}).cookie(sessionCookie)
	require.Equal(t, http.StatusOK, a.call("GET", "/api/bookings", phone, nil).status)

	account := a.google(fakeid.Person{Subject: somebody()}, g.token, "").cookie(sessionCookie)
	id, signedIn := a.whoIs(account)
	assert.True(t, signedIn)
	assert.Equal(t, g.id, id, "the turn and the queue ticket stay good")
	assert.Equal(t, "held", a.call("GET", "/api/bookings/"+held.str("id"), account, nil).str("status"))
	assert.Equal(t, http.StatusOK, a.call("GET", "/api/bookings/"+held.str("id")+"/ticket", account, nil).status)

	// No cookie of the guest is a way into the account, on any device.
	assertProblem(t, a.call("GET", "/api/bookings", phone, nil), http.StatusUnauthorized, "unauthorized")
	assertProblem(t, a.call("GET", "/api/bookings", g.token, nil), http.StatusUnauthorized, "unauthorized")
	thief := a.google(fakeid.Person{Subject: somebody()}, g.token, "").cookie(sessionCookie)
	assert.NotContains(t, a.call("GET", "/api/bookings", thief, nil).body, held.str("id"))
	assert.Contains(t, a.call("GET", "/api/bookings", account, nil).body, held.str("id"))
}

func TestGuestJoinsAnAccountThatExists(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	me := fakeid.Person{Subject: somebody()}
	first := a.admittedGuest(run)
	mine := a.book(run, first, "same key")
	require.Equal(t, http.StatusCreated, mine.status, mine.body)
	account := a.google(me, first.token, "").cookie(sessionCookie)

	// Later, as a guest, the same person holds berths on the same train.
	second := a.admittedGuest(run)
	held := a.book(run, second, "same key")
	require.Equal(t, http.StatusCreated, held.status, held.body)
	account2 := a.google(me, second.token, "").cookie(sessionCookie)
	id, _ := a.whoIs(account)
	id2, _ := a.whoIs(account2)
	assert.Equal(t, id, id2)

	list := a.call("GET", "/api/bookings", account2, nil).body
	assert.Contains(t, list, mine.str("id"))
	assert.Contains(t, list, held.str("id"))
	assert.Equal(t, "released", a.call("POST", "/api/bookings/"+held.str("id")+"/release", account2, nil).str("status"), "it can be used as before")
	assertProblem(t, a.call("GET", "/api/bookings", second.token, nil), http.StatusUnauthorized, "unauthorized")
}

func TestTwoGuestsBecomeOne(t *testing.T) {
	a := newApp(t)
	run, other := a.openRun(), a.openRun()
	old, here := a.admittedGuest(run), a.admittedGuest(other)
	before, now := a.book(run, old, "k"), a.book(other, here, "k")
	code := a.call("POST", "/api/account/recovery-code", old.token, nil).str("recovery_code")

	r := a.call("POST", "/auth/recover", here.token, map[string]string{"recovery_code": code})
	require.Equal(t, http.StatusOK, r.status, r.body)
	assert.Equal(t, old.id, r.str("user_id"))
	list := a.call("GET", "/api/bookings", r.cookie(sessionCookie), nil).body
	assert.Contains(t, list, before.str("id"))
	assert.Contains(t, list, now.str("id"))

	// An account takes a guest's bookings with the code, and stays signed in.
	third := a.admittedGuest(a.openRun())
	code = a.call("POST", "/api/account/recovery-code", third.token, nil).str("recovery_code")
	account := a.google(fakeid.Person{Subject: somebody()}, r.cookie(sessionCookie), "").cookie(sessionCookie)
	r = a.call("POST", "/auth/recover", account, map[string]string{"recovery_code": code})
	assert.Equal(t, http.StatusOK, r.status, r.body)
	assert.Contains(t, a.call("GET", "/api/bookings", account, nil).body, now.str("id"))
	assertProblem(t, a.call("GET", "/api/bookings", third.token, nil), http.StatusUnauthorized, "unauthorized")
	assertProblem(t, a.call("POST", "/auth/recover", "", map[string]string{"recovery_code": code}), http.StatusUnauthorized, "bad_recovery_code")
}

// A booking that is on its way while its guest joins an account must end up in
// the account, or not be made.
func TestABookingIsNotLostWhileAGuestJoins(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	moved, refused := 0, 0
	for i := range 12 {
		a := a.elsewhere() // or the limits for one address get in the way
		g := a.admittedGuest(run)
		me := fakeid.Person{Subject: somebody()}
		require.NotEmpty(t, a.google(me, "", "").cookie(sessionCookie))
		back, attempt := a.toGoogle(me, "")
		var held, in reply
		var both sync.WaitGroup
		both.Go(func() {
			time.Sleep(time.Duration(i%4) * 2 * time.Millisecond)
			held = a.book(run, g, "k")
		})
		both.Go(func() { in = a.call("GET", back, g.token+"; "+attempt, nil) })
		both.Wait()
		account := in.cookie(sessionCookie)
		require.NotEmpty(t, account, in.header.Get("Location"))
		if held.status != http.StatusCreated {
			assertProblem(t, held, http.StatusUnauthorized, "unauthorized")
			refused++
			continue
		}
		moved++
		assert.Contains(t, a.call("GET", "/api/bookings", account, nil).body, held.str("id"))
		a.call("POST", "/api/bookings/"+held.str("id")+"/release", account, nil)
	}
	t.Logf("%d bookings moved, %d refused", moved, refused)
	var orphans int
	require.NoError(t, a.db.QueryRow(t.Context(), `SELECT count(*) FROM bookings b JOIN users u ON u.id = b.user_id
		WHERE b.run_id = $1 AND u.closed_at IS NOT NULL`, run).Scan(&orphans))
	assert.Zero(t, orphans)
}

func TestASignedOutSessionCannotBook(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	me := fakeid.Person{Subject: somebody()}
	g := a.admittedGuest(run)
	g.token = a.google(me, g.token, "").cookie(sessionCookie)
	phone := a.google(me, "", "").cookie(sessionCookie)

	devices := a.call("GET", "/api/account", phone, nil).json["devices"].([]any)
	require.Len(t, devices, 2)
	for _, d := range devices {
		if d := d.(map[string]any); d["current"] == false {
			assert.Equal(t, http.StatusNoContent, a.call("DELETE", "/api/account/devices/"+d["id"].(string), phone, nil).status)
		}
	}
	assertProblem(t, a.book(run, g, "k"), http.StatusUnauthorized, "unauthorized")
	assertProblem(t, a.call("POST", "/api/runs/"+run+"/otp", g.token, nil), http.StatusUnauthorized, "unauthorized")
	assertProblem(t, a.call("GET", "/api/account", g.token, nil), http.StatusUnauthorized, "unauthorized")
	assert.Equal(t, http.StatusOK, a.call("GET", "/api/account", phone, nil).status)

	stranger := a.google(fakeid.Person{Subject: somebody()}, "", "").cookie(sessionCookie)
	mine := a.call("GET", "/api/account", phone, nil).json["devices"].([]any)[0].(map[string]any)["id"].(string)
	a.call("DELETE", "/api/account/devices/"+mine, stranger, nil)
	assert.Equal(t, http.StatusOK, a.call("GET", "/api/account", phone, nil).status, "strangers sign nobody out")

	laptop := a.google(me, "", "").cookie(sessionCookie)
	assert.Equal(t, http.StatusNoContent, a.call("DELETE", "/api/account/devices", laptop, nil).status)
	for _, gone := range []string{phone, laptop} {
		assertProblem(t, a.call("GET", "/api/bookings", gone, nil), http.StatusUnauthorized, "unauthorized")
	}

	// Also a guest who was never stored.
	quiet := a.guest("Asha")
	assert.Equal(t, http.StatusNoContent, a.call("POST", "/auth/sign-out", quiet.token, nil).status)
	assertProblem(t, a.call("GET", "/api/bookings", quiet.token, nil), http.StatusUnauthorized, "unauthorized")
}

// queries counts what reaches the database.
type queries struct {
	mu   sync.Mutex
	seen []string
}

func (q *queries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.seen = append(q.seen, data.SQL)
	return ctx
}
func (q *queries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestJoiningAndWaitingAskTheDatabaseNothing(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	cfg := a.db.Config()
	count := &queries{}
	cfg.ConnConfig.Tracer = count
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(db.Close)
	slow := testRules
	slow.Rate = 0.1
	b := appWith(t, db, redis.NewClient(newRedis(t)), slow)
	signedIn := guest{tickets: map[string]string{}}
	signedIn.token = b.google(fakeid.Person{Subject: somebody()}, "", "").cookie(sessionCookie)
	signedIn.id, _ = b.whoIs(signedIn.token)
	b.join(run, b.guest("first")) // reads the run, which is then kept for a second

	count.mu.Lock()
	count.seen = nil
	count.mu.Unlock()
	for _, g := range []guest{b.guest("Asha"), signedIn} {
		require.Equal(t, http.StatusOK, b.join(run, g).status)
		for range 3 {
			assert.Equal(t, http.StatusOK, b.call("GET", "/api/runs/"+run+"/queue", g.token, nil, "Queue-Ticket", g.tickets[run]).status)
			b.whoIs(g.token)
		}
	}
	count.mu.Lock()
	defer count.mu.Unlock()
	for _, sql := range count.seen {
		assert.Contains(t, sql, "runs", "only a run may be read again, and only once a second")
		assert.NotContains(t, sql, "sessions")
	}
	assert.LessOrEqual(t, len(count.seen), 2)
}

func TestGuestsJoinBehindAccounts(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	account := guest{tickets: map[string]string{}, token: a.google(fakeid.Person{Subject: somebody()}, "", "").cookie(sessionCookie)}
	a.join(run, a.guest("Asha"))
	a.join(run, account)
	lanes := a.call("GET", "/api/runs/"+run+"/status?from=0&to=3", "", nil).json["queue"].(map[string]any)["lanes"].([]any)
	assert.EqualValues(t, 1, lanes[0].(map[string]any)["late"], "the account")
	assert.EqualValues(t, 1, lanes[1].(map[string]any)["late"], "the guest")
}

func TestEmailCodes(t *testing.T) {
	a := newApp(t)
	known, unknown := somebody()+"@example.com", somebody()+"@example.com"
	in := a.email(strings.ToUpper(known), "")
	require.Equal(t, http.StatusOK, in.status, in.body)

	ask := func(to string) reply {
		return a.elsewhere().call("POST", "/auth/email", "", map[string]string{"email": to})
	}
	check := func(id, code string) reply {
		return a.elsewhere().call("POST", "/auth/email/verify", "", map[string]string{"id": id, "code": code})
	}
	yes, no := ask(known), ask(unknown)
	assert.Equal(t, yes.status, no.status)
	blank := regexp.MustCompile(uuidPattern)
	assert.Equal(t, blank.ReplaceAllString(yes.body, ""), blank.ReplaceAllString(no.body, ""), "nobody can tell who has an account")

	code := a.post.code(unknown)
	assertProblem(t, check(yes.str("id"), code+"0"), http.StatusUnprocessableEntity, "wrong_code")
	assert.Equal(t, http.StatusOK, check(no.str("id"), code).status)
	assertProblem(t, check(no.str("id"), code), http.StatusUnprocessableEntity, "wrong_code") // one use

	for range 4 { // the fifth try is allowed, and one was used above
		check(yes.str("id"), "wrong")
	}
	assertProblem(t, check(yes.str("id"), a.post.code(known)), http.StatusUnprocessableEntity, "wrong_code")

	late := ask(unknown)
	_, err := a.db.Exec(t.Context(), `UPDATE email_codes SET expires_at = now() WHERE id = $1`, late.str("id"))
	require.NoError(t, err)
	assertProblem(t, check(late.str("id"), a.post.code(unknown)), http.StatusUnprocessableEntity, "wrong_code")

	var kept string
	require.NoError(t, a.db.QueryRow(t.Context(), `SELECT to_jsonb(c)::text FROM email_codes c WHERE id = $1`, late.str("id")).Scan(&kept))
	assert.NotContains(t, kept, a.post.code(unknown), "only a hash is stored")

	for range 3 {
		assert.Equal(t, http.StatusAccepted, ask(unknown).status)
	}
	assertProblem(t, ask(unknown), http.StatusTooManyRequests, "too_many_codes")
	for _, bad := range []string{"", "asha", "a@b", "a@b.c\r\nBcc: x@y.z", "a@b.c, d@e.f", "<a@b.c>", strings.Repeat("a", 300) + "@b.c"} {
		assertProblem(t, ask(bad), http.StatusBadRequest, "invalid_request")
	}
}

const uuidPattern = `[0-9a-f]{8}-[0-9a-f-]{27}`

// elsewhere is the same app, called from another address.
func (a app) elsewhere() app {
	u := uuid.New()
	a.from = fmt.Sprintf("10.%d.%d.%d:1", u[0], u[1], u[2])
	return a
}

func TestEachWayInWorksAlone(t *testing.T) {
	a := newApp(t)
	run := a.openRun()

	a.post.down = true
	assertProblem(t, a.call("POST", "/auth/email", "", map[string]string{"email": "asha@example.com"}), http.StatusServiceUnavailable, "email_down")
	assert.NotEmpty(t, a.google(fakeid.Person{Subject: somebody()}, "", "").cookie(sessionCookie))
	assert.Equal(t, http.StatusOK, a.join(run, a.guest("Asha")).status)
	a.post.down = false

	cfg := testConfig
	cfg.Google = identity.NewGoogle("http://127.0.0.1:1", "client", "secret", cfg.PublicURL+"/auth/google/callback", cfg.Secret)
	cfg.SendMail = a.post.send
	b := a
	b.Handler = New(a.store, identity.NewUsers(a.db, cfg.Secret), waitingroom.New(redis.NewClient(newRedis(t)), testRules, cfg.Secret), a.db.Ping, nil, nil, cfg).Router()
	assert.Equal(t, "/account?problem=google_down", b.call("GET", "/auth/google", "", nil).header.Get("Location"))
	assert.Equal(t, http.StatusOK, b.email(somebody()+"@example.com", "").status)
	assert.Equal(t, http.StatusOK, b.join(run, b.guest("Asha")).status)
}

func TestTheCodeOfATurnGoesByEmail(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	address := somebody() + "@example.com"
	g := guest{tickets: map[string]string{}, token: a.email(address, "").cookie(sessionCookie)}
	a.join(run, g)
	a.waitForTurn(run, g)
	otp := "/api/runs/" + run + "/otp"

	sent := a.call("POST", otp, g.token, nil)
	assert.Equal(t, address, sent.str("sent_to"), sent.body)
	assert.NotContains(t, sent.body, a.post.code(address))
	assertProblem(t, a.call("POST", otp, g.token, map[string]bool{"show": true}), http.StatusConflict, "email_on_its_way")
	r := a.call("POST", otp+"/verify", g.token, map[string]string{"code": a.post.code(address)})
	assert.Equal(t, http.StatusNoContent, r.status, r.body)

	a.post.down = true
	failed := a.call("POST", otp, g.token, nil)
	assert.Equal(t, true, failed.json["email_failed"], failed.body)
	r = a.call("POST", otp+"/verify", g.token, map[string]string{"code": failed.str("code")})
	assert.Equal(t, http.StatusNoContent, r.status, r.body)
	assert.Equal(t, http.StatusCreated, a.book(run, g, "k").status)
}

func TestRequestsFromOtherSitesAreRefused(t *testing.T) {
	a := newApp(t)
	g := a.guest("Asha")
	for _, headers := range [][]string{
		{"Origin", "https://evil.example"}, {"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"}, {"Origin", "null"},
	} {
		for _, path := range []string{"/auth/sign-out", "/auth/guest", "/auth/email", "/api/bookings/" + uuid.NewString() + "/release"} {
			assertProblem(t, a.call("POST", path, g.token, map[string]string{}, headers...), http.StatusForbidden, "foreign_origin")
		}
		assertProblem(t, a.call("DELETE", "/api/account", g.token, nil, headers...), http.StatusForbidden, "foreign_origin")
	}
	r := a.call("POST", "/auth/guest", "", map[string]string{"display_name": "Asha"}, "Origin", "http://example.com")
	assert.Equal(t, http.StatusCreated, r.status, r.body)
}

func TestDownloadAndDelete(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	me := fakeid.Person{Subject: somebody(), Email: somebody() + "@gmail.com", Name: "Asha Known"}
	g := a.admittedGuest(run)
	b := a.book(run, g, "k")
	g.token = a.google(me, g.token, "").cookie(sessionCookie)

	data := a.call("GET", "/api/account/data", g.token, nil)
	assert.Contains(t, data.header.Get("Content-Disposition"), "attachment")
	for _, mine := range []string{me.Email, "Asha Known", "Asha Secret", b.str("id")} {
		assert.Contains(t, data.body, mine)
	}
	assertProblem(t, a.call("DELETE", "/api/account", g.token, nil), http.StatusConflict, "tickets_open")
	a.call("POST", "/api/bookings/"+b.str("id")+"/release", g.token, nil)
	assert.Equal(t, http.StatusNoContent, a.call("DELETE", "/api/account", g.token, nil).status)
	assertProblem(t, a.call("GET", "/api/account", g.token, nil), http.StatusUnauthorized, "unauthorized")

	var left string
	require.NoError(t, a.db.QueryRow(t.Context(), `SELECT concat(
		(SELECT to_jsonb(u) FROM users u WHERE id = $1), (SELECT jsonb_agg(i) FROM identities i WHERE user_id = $1),
		(SELECT jsonb_agg(s.device) FROM sessions s WHERE user_id = $1), (SELECT jsonb_agg(p) FROM passengers p WHERE booking_id = $2))`,
		g.id, b.str("id")).Scan(&left))
	for _, name := range []string{me.Email, me.Subject, "Asha", "closed_at\": null"} {
		assert.NotContains(t, left, name)
	}
	assert.Contains(t, left, "Erased", "the booking stays")

	fresh, _ := a.whoIs(a.google(me, "", "").cookie(sessionCookie))
	assert.NotEqual(t, g.id, fresh, "the same person starts anew")
}

func TestOperatorsNeedTwoFactors(t *testing.T) {
	a := newApp(t)
	_, err := a.db.Exec(t.Context(), `DELETE FROM operator_codes`)
	require.NoError(t, err)
	mac := hmac.New(sha1.New, testConfig.OperatorKey)
	_ = binary.Write(mac, binary.BigEndian, time.Now().Unix()/30)
	sum := mac.Sum(nil)
	at := sum[19] & 15
	code := fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[at:at+4])&0x7fffffff)%1_000_000)
	try := func(password, code string) reply {
		return a.elsewhere().call("POST", "/auth/operator", "", map[string]string{"password": password, "code": code})
	}
	assertProblem(t, try(testConfig.OperatorPassword, ""), http.StatusUnauthorized, "unauthorized")
	assertProblem(t, try(testConfig.OperatorPassword, "000000x"), http.StatusUnauthorized, "unauthorized")
	assertProblem(t, try("wrong", code), http.StatusUnauthorized, "unauthorized")
	in := try(testConfig.OperatorPassword, code)
	require.Equal(t, http.StatusNoContent, in.status, in.body)
	assert.Equal(t, http.StatusOK, a.call("GET", "/admin/money", in.cookie(operatorCookie), nil).status)
	assertProblem(t, try(testConfig.OperatorPassword, code), http.StatusUnauthorized, "unauthorized") // each code works once

	// The two kinds of session cannot stand in for each other.
	_, value, _ := strings.Cut(in.cookie(operatorCookie), "=")
	assertProblem(t, a.call("GET", "/api/bookings", sessionCookie+"="+value, nil), http.StatusUnauthorized, "unauthorized")
	_, value, _ = strings.Cut(a.guest("Asha").token, "=")
	assertProblem(t, a.call("GET", "/admin/money", operatorCookie+"="+value, nil), http.StatusUnauthorized, "unauthorized")
}

func TestOldSessionsMoveToACookieOnce(t *testing.T) {
	a := newApp(t)
	old := func(user string) string {
		body, err := json.Marshal(map[string]any{"user": user, "name": "Asha", "kind": "person", "exp": time.Now().Add(time.Hour).Unix()})
		require.NoError(t, err)
		return identityToken(body)
	}
	id := uuid.NewString()
	moved := a.call("POST", "/auth/move", "", map[string]string{"token": old(id)})
	require.Equal(t, http.StatusOK, moved.status, moved.body)
	got, _ := a.whoIs(moved.cookie(sessionCookie))
	assert.Equal(t, id, got)
	assertProblem(t, a.call("GET", "/api/bookings", sessionCookie+"="+old(id), nil), http.StatusUnauthorized, "unauthorized")

	a.google(fakeid.Person{Subject: somebody()}, moved.cookie(sessionCookie), "")
	assertProblem(t, a.call("POST", "/auth/move", "", map[string]string{"token": old(id)}), http.StatusUnauthorized, "unauthorized")
	_, cookie, _ := strings.Cut(moved.cookie(sessionCookie), "=")
	assertProblem(t, a.call("POST", "/auth/move", "", map[string]string{"token": cookie}), http.StatusUnauthorized, "unauthorized")
}

// identityToken signs as the server did before sessions had an ID.
func identityToken(body []byte) string {
	payload := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, identity.DeriveKey(testConfig.Secret, "rail session"))
	mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
