// Package identity knows who is calling: guests, people who signed in with
// Google or an email code, and operators.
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

const (
	guestLife    = 24 * time.Hour
	accountLife  = 14 * 24 * time.Hour
	operatorLife = 8 * time.Hour
)

// Session says who is calling. It travels in a cookie, so a crowd that only
// waits costs no reads. An operator session belongs to no passenger.
type Session struct {
	ID       uuid.UUID `json:"id,omitzero"`
	UserID   uuid.UUID `json:"user,omitzero"`
	Name     string    `json:"name,omitempty"`
	Kind     string    `json:"kind,omitempty"`    // person or agent
	Account  bool      `json:"account,omitempty"` // signed in; false for a guest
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

// seal writes a value as text that only the holder of the key can make. Anyone
// can read it.
func seal(key []byte, value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac(key, payload)), nil
}

func unseal(key []byte, text string, into any) error {
	payload, signature, _ := strings.Cut(text, ".")
	given, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(given, mac(key, payload)) {
		return ErrUnauthorized
	}
	body, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(body, into) != nil {
		return ErrUnauthorized
	}
	return nil
}

// Sessions signs and checks sessions.
type Sessions struct{ key []byte }

func NewSessions(secret string) Sessions {
	return Sessions{key: DeriveKey(secret, "rail session")}
}

// ForUser starts a session with an ID of its own.
func (s Sessions) ForUser(u User) (Session, string, error) {
	life := guestLife
	if u.Account {
		life = accountLife
	}
	session := Session{ID: uuid.New(), UserID: u.ID, Name: u.DisplayName, Kind: u.Kind, Account: u.Account, Expires: time.Now().Add(life).Unix()}
	text, err := seal(s.key, session)
	return session, text, err
}

func (s Sessions) ForOperator() (Session, string, error) {
	session := Session{Operator: true, Expires: time.Now().Add(operatorLife).Unix()}
	text, err := seal(s.key, session)
	return session, text, err
}

// ParseOld reads a session from before cookies, which pages kept in their own
// storage. Those had no ID and lasted a day.
func (s Sessions) ParseOld(text string) (Session, error) {
	var session Session
	if err := unseal(s.key, text, &session); err != nil {
		return Session{}, err
	}
	if session.Expires <= time.Now().Unix() || session.Operator || session.Account || session.UserID == uuid.Nil || session.ID != uuid.Nil {
		return Session{}, ErrUnauthorized
	}
	return session, nil
}

func (s Sessions) Parse(text string) (Session, error) {
	var session Session
	if err := unseal(s.key, text, &session); err != nil {
		return Session{}, err
	}
	if session.Expires <= time.Now().Unix() || session.Operator == (session.UserID != uuid.Nil) || session.Operator == (session.ID != uuid.Nil) {
		return Session{}, ErrUnauthorized
	}
	return session, nil
}
