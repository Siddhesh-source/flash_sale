// Package identity creates guest accounts and signs people in.
//
// An account is a random ID made by the server. The display name is only a
// label, so typing someone's name never opens their account.
package identity

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrUnauthorized = errors.New("unauthorized")

const sessionLife = 24 * time.Hour

// Session says who is calling. An operator session belongs to no passenger.
type Session struct {
	UserID   uuid.UUID `json:"user,omitzero"`
	Name     string    `json:"name,omitempty"`
	Kind     string    `json:"kind,omitempty"` // of account: person or agent
	Operator bool      `json:"operator,omitempty"`
	Expires  int64     `json:"exp"`
}

// DeriveKey makes a separate key for each purpose from one secret, so a value
// signed for one purpose is never valid for another.
func DeriveKey(secret, purpose string) []byte {
	return mac([]byte(secret), purpose)
}

func mac(key []byte, value string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(value))
	return h.Sum(nil)
}

// Sessions signs and checks session tokens.
type Sessions struct{ key []byte }

func NewSessions(secret string) Sessions {
	return Sessions{key: DeriveKey(secret, "rail session")}
}

func (s Sessions) ForUser(u User) (string, error) {
	return s.sign(Session{UserID: u.ID, Name: u.DisplayName, Kind: u.Kind, Expires: time.Now().Add(sessionLife).Unix()})
}

func (s Sessions) ForOperator() (string, error) {
	return s.sign(Session{Operator: true, Expires: time.Now().Add(sessionLife).Unix()})
}

func (s Sessions) sign(session Session) (string, error) {
	body, err := json.Marshal(session)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac(s.key, payload)), nil
}

func (s Sessions) Parse(token string) (Session, error) {
	payload, signature, _ := strings.Cut(token, ".")
	given, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(given, mac(s.key, payload)) {
		return Session{}, ErrUnauthorized
	}
	body, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return Session{}, ErrUnauthorized
	}
	var session Session
	if json.Unmarshal(body, &session) != nil || session.Expires <= time.Now().Unix() ||
		session.Operator == (session.UserID != uuid.Nil) {
		return Session{}, ErrUnauthorized
	}
	return session, nil
}
