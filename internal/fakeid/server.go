// Package fakeid is a pretend OpenID Connect provider for tests and for trying
// sign-in without Google. Its person has a reserved address, so no mail can reach
// a stranger. Whoever asks is signed in as the person it is set to.
package fakeid

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Person is who signs in, and what the provider gets wrong about it.
type Person struct {
	Subject, Email, Name string
	Unverified           bool // the address was never checked

	Audience string        // instead of the client that asked
	Nonce    string        // instead of the one it sent
	Issuer   string        // instead of ours
	Age      time.Duration // of the token; it lives for an hour
	WrongKey bool          // signed by somebody else
}

type Server struct {
	http.Handler
	issuer, client, secret string
	key, other             *rsa.PrivateKey

	mu     sync.Mutex
	person Person
	codes  map[string]grant
}

type grant struct {
	person                     Person
	nonce, challenge, redirect string
}

// New makes a provider that is reached at issuer.
func New(issuer, client, secret string) (*Server, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	s := &Server{issuer: issuer, client: client, secret: secret, key: key, other: other, codes: map[string]grant{},
		person: Person{Subject: "1", Email: "asha@example.com", Name: "Asha"}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", s.discovery)
	mux.HandleFunc("GET /keys", s.keys)
	mux.HandleFunc("GET /authorize", s.authorize)
	mux.HandleFunc("POST /token", s.token)
	s.Handler = mux
	return s, nil
}

// Be sets who signs in next.
func (s *Server) Be(p Person) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.person = p
}

func (s *Server) discovery(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]any{
		"issuer": s.issuer, "authorization_endpoint": s.issuer + "/authorize", "token_endpoint": s.issuer + "/token",
		"jwks_uri": s.issuer + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
		"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
	})
}

func (s *Server) keys(w http.ResponseWriter, _ *http.Request) {
	e := binary.BigEndian.AppendUint32(nil, uint32(s.key.E))
	reply(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "1", "n": encode(s.key.N.Bytes()), "e": encode(e[1:]),
	}}})
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || q.Get("client_id") != s.client || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" ||
		!strings.Contains(" "+q.Get("scope")+" ", " openid ") {
		http.Error(w, "the request is not one we accept", http.StatusBadRequest)
		return
	}
	code := rand.Text()
	s.mu.Lock()
	s.codes[code] = grant{person: s.person, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
	s.mu.Unlock()
	back.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	id, secret, basic := r.BasicAuth()
	if basic { // RFC 6749 §2.3.1 encodes both
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
	}
	code := r.PostFormValue("code")
	s.mu.Lock()
	g, known := s.codes[code]
	delete(s.codes, code) // each code works once
	s.mu.Unlock()
	proof := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if !known || id != s.client || subtle.ConstantTimeCompare([]byte(secret), []byte(s.secret)) != 1 ||
		encode(proof[:]) != g.challenge || r.PostFormValue("redirect_uri") != g.redirect {
		reply(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	signed, err := s.sign(g)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	reply(w, http.StatusOK, map[string]any{"access_token": rand.Text(), "token_type": "Bearer", "expires_in": 3600, "id_token": signed})
}

func (s *Server) sign(g grant) (string, error) {
	p, made := g.person, time.Now().Add(-g.person.Age)
	or := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	claims, err := json.Marshal(map[string]any{
		"iss": or(p.Issuer, s.issuer), "aud": or(p.Audience, s.client), "sub": p.Subject, "nonce": or(p.Nonce, g.nonce),
		"iat": made.Unix(), "exp": made.Add(time.Hour).Unix(), "email": p.Email, "email_verified": !p.Unverified, "name": p.Name,
	})
	if err != nil {
		return "", err
	}
	text := encode([]byte(`{"alg":"RS256","kid":"1","typ":"JWT"}`)) + "." + encode(claims)
	sum, key := sha256.Sum256([]byte(text)), s.key
	if p.WrongKey {
		key = s.other
	}
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return text + "." + encode(signature), err
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // a write error means the client went away
}
