package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const GoogleIssuer = "https://accounts.google.com"

var (
	ErrProviderDown = errors.New("the sign-in provider is not answering")
	ErrSignIn       = errors.New("sign-in did not finish")
)

const attemptLife = 10 * time.Minute

// Google signs people in with OpenID Connect: an authorization code, PKCE,
// state and a nonce.
type Google struct {
	issuer string
	oauth  oauth2.Config
	http   *http.Client
	key    []byte

	mu       sync.Mutex
	provider *oidc.Provider
}

// NewGoogle asks nothing of Google yet, so the server starts without it.
func NewGoogle(issuer, clientID, clientSecret, redirectURL, secret string) *Google {
	return &Google{issuer: issuer, http: &http.Client{Timeout: 5 * time.Second}, key: DeriveKey(secret, "google attempt"),
		oauth: oauth2.Config{ClientID: clientID, ClientSecret: clientSecret, RedirectURL: redirectURL, Scopes: []string{oidc.ScopeOpenID, "email", "profile"}}}
}

// Attempt is one sign-in that was started. It waits in a cookie of the browser
// that started it, so nobody can finish it anywhere else.
type Attempt struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Next     string `json:"next"` // the page to go back to
	Expires  int64  `json:"exp"`
}

// connect reads Google's addresses and keys once, and tries again after a failure.
func (g *Google) connect(ctx context.Context) (*oidc.Provider, oauth2.Config, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.provider == nil {
		p, err := oidc.NewProvider(oidc.ClientContext(ctx, g.http), g.issuer)
		if err != nil {
			return nil, oauth2.Config{}, fmt.Errorf("%w: %w", ErrProviderDown, err)
		}
		g.provider = p
	}
	config := g.oauth
	config.Endpoint = g.provider.Endpoint()
	return g.provider, config, nil
}

// Begin returns where to send the browser and what it must bring back.
func (g *Google) Begin(ctx context.Context, next string) (url, attempt string, err error) {
	_, config, err := g.connect(ctx)
	if err != nil {
		return "", "", err
	}
	a := Attempt{State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(), Next: next, Expires: time.Now().Add(attemptLife).Unix()}
	if attempt, err = seal(g.key, a); err != nil {
		return "", "", err
	}
	return config.AuthCodeURL(a.State, oidc.Nonce(a.Nonce), oauth2.S256ChallengeOption(a.Verifier), oauth2.SetAuthURLParam("prompt", "select_account")), attempt, nil
}

// Finish checks what came back and says who it is.
func (g *Google) Finish(ctx context.Context, attempt, state, code string) (Person, string, error) {
	var a Attempt
	if err := unseal(g.key, attempt, &a); err != nil || a.Expires <= time.Now().Unix() {
		return Person{}, "", fmt.Errorf("%w: it was not started here, or too long ago", ErrSignIn)
	}
	if subtle.ConstantTimeCompare([]byte(a.State), []byte(state)) != 1 {
		return Person{}, "", fmt.Errorf("%w: wrong state", ErrSignIn)
	}
	provider, config, err := g.connect(ctx)
	if err != nil {
		return Person{}, "", err
	}
	ctx = oidc.ClientContext(ctx, g.http)
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(a.Verifier))
	var refused *oauth2.RetrieveError
	if errors.As(err, &refused) && refused.Response.StatusCode < 500 {
		return Person{}, "", fmt.Errorf("%w: the code was refused: %s", ErrSignIn, refused.ErrorCode)
	}
	if err != nil {
		return Person{}, "", fmt.Errorf("%w: %w", ErrProviderDown, err)
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := provider.VerifierContext(ctx, &oidc.Config{ClientID: config.ClientID}).Verify(ctx, raw) // signature, issuer, audience, expiry
	if err != nil {
		return Person{}, "", fmt.Errorf("%w: %w", ErrSignIn, err)
	}
	if subtle.ConstantTimeCompare([]byte(a.Nonce), []byte(id.Nonce)) != 1 { // Verify leaves this to us
		return Person{}, "", fmt.Errorf("%w: wrong nonce", ErrSignIn)
	}
	var claims struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
		Name     string `json:"name"`
	}
	if err := id.Claims(&claims); err != nil {
		return Person{}, "", fmt.Errorf("%w: %w", ErrSignIn, err)
	}
	p := Person{Provider: "google", Subject: id.Subject, Name: claims.Name}
	if email := strings.ToLower(claims.Email); claims.Verified && address.MatchString(email) {
		p.Email = email
		// A company may give the address of someone who left to someone new, and
		// other providers' addresses were checked once, long ago. Gmail never
		// gives an address to a second person.
		p.OwnsEmail = strings.HasSuffix(email, "@gmail.com")
	}
	return p, a.Next, nil
}
