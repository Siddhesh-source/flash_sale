package railapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakeid"
	"github.com/stretchr/testify/assert"
)

// These hold with the built pages and with the stand-in.
func TestEveryPageOpensFromItsAddress(t *testing.T) {
	a := app{t: t, Handler: New(nil, nil, nil, func(context.Context) error { return nil }, nil, nil, testConfig).Router()}
	for _, address := range []string{"/search", "/trains?from=PUNE&to=NDLS", "/trains/7", "/book/7", "/tickets/ABC", "/trips", "/account", "/rush"} {
		r := a.call("GET", address, "", nil, "Accept-Encoding", "gzip")
		assert.Equal(t, http.StatusOK, r.status, address)
		assert.Contains(t, r.header.Get("Content-Type"), "text/html", address)
		assert.Equal(t, "gzip", r.header.Get("Content-Encoding"), address)
		assert.Equal(t, "no-cache", r.header.Get("Cache-Control"), address)
	}
	for old, now := range map[string]string{
		"/": "/search", "/book": "/search", "/?run=7": "/book/7", "/book?run=7&from=PUNE&to=NDLS": "/book/7?from=PUNE&to=NDLS",
		"/?from=PUNE&to=NDLS&date=2027-01-31": "/trains?date=2027-01-31&from=PUNE&to=NDLS",
		"/trips?id=7":                         "/tickets/7",
		"/book?run=//evil.example":            "/book/%2F%2Fevil.example",
	} {
		r := a.call("GET", old, "", nil)
		assert.Equal(t, http.StatusFound, r.status, old)
		assert.Equal(t, now, r.header.Get("Location"), old)
	}
	missing := a.call("GET", "/assets/old.js", "", nil)
	assert.Equal(t, http.StatusNotFound, missing.status)
	assert.Empty(t, missing.header.Get("Cache-Control"), "a missing file must not be kept for a year")
	assert.Equal(t, http.StatusNotFound, a.call("GET", "/assets/", "", nil).status, "no list of files")
}

func TestSavedPassengers(t *testing.T) {
	a := newApp(t)
	const at = "/api/account/passengers"
	ravi := map[string]any{"name": "Ravi", "age": 64, "gender": "M", "needs_lower": true}
	guest := a.guest("Asha")
	guestID, _ := a.whoIs(guest.token)
	_, err := a.db.Exec(t.Context(), `INSERT INTO users (id, display_name, recovery_hash) VALUES ($1, 'Asha', sha256(gen_random_uuid()::text::bytea))`, guestID)
	assert.NoError(t, err, "a guest has a row after the first booking")
	assertProblem(t, a.call("PUT", at, guest.token, object{"passengers": []any{ravi}}), http.StatusForbidden, "account_required")
	assert.JSONEq(t, `{"passengers":[]}`, a.call("GET", at, guest.token, nil).body)

	me := a.google(fakeid.Person{Subject: somebody(), Name: "Asha"}, "", "").cookie(sessionCookie)
	assert.Equal(t, http.StatusNoContent, a.call("PUT", at, me, object{"passengers": []any{ravi}}).status)
	assert.JSONEq(t, `{"passengers":[{"name":"Ravi","age":64,"gender":"M","needs_lower":true}]}`, a.call("GET", at, me, nil).body)
	assert.Contains(t, a.call("GET", "/api/account/data", me, nil).body, "Ravi")

	for _, wrong := range [][]any{{object{"name": "", "age": 1, "gender": "M"}}, {ravi, ravi, ravi, ravi, ravi, ravi, ravi, ravi, ravi}} {
		assertProblem(t, a.call("PUT", at, me, object{"passengers": wrong}), http.StatusBadRequest, "invalid_request")
	}
	id, _ := a.whoIs(me)
	assert.Equal(t, http.StatusNoContent, a.call("DELETE", "/api/account", me, nil).status)
	var left string
	assert.NoError(t, a.db.QueryRow(t.Context(), `SELECT passengers::text FROM users WHERE id = $1`, id).Scan(&left))
	assert.Equal(t, "[]", left, "they go with the account")
}
