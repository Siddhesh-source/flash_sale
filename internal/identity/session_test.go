package identity

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const secret = "a test secret that is long enough"

func TestSessionRoundTrip(t *testing.T) {
	s := NewSessions(secret)
	id := uuid.New()
	started, token, err := s.ForUser(User{ID: id, Account: true})
	require.NoError(t, err)
	session, err := s.Parse(token)
	require.NoError(t, err)
	assert.Equal(t, id, session.UserID)
	assert.Equal(t, started, session)
	assert.True(t, session.Account)

	again, _, err := s.ForUser(User{ID: id})
	require.NoError(t, err)
	assert.NotEqual(t, started.ID, again.ID, "every session has an ID of its own")

	_, token, err = s.ForOperator()
	require.NoError(t, err)
	session, err = s.Parse(token)
	require.NoError(t, err)
	assert.True(t, session.Operator)
}

func TestSessionRefusesForgeries(t *testing.T) {
	s := NewSessions(secret)
	_, token, err := s.ForUser(User{ID: uuid.New()})
	require.NoError(t, err)
	_, signature, _ := strings.Cut(token, ".")
	forged := base64.RawURLEncoding.EncodeToString([]byte(`{"operator":true,"exp":99999999999}`))
	expired, err := seal(s.key, Session{ID: uuid.New(), UserID: uuid.New(), Expires: 1})
	require.NoError(t, err)
	_, other, err := NewSessions("another secret entirely").ForOperator()
	require.NoError(t, err)
	// Sessions use a key derived from the secret, so another use of the same
	// secret cannot make one.
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(forged))
	raw := forged + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	for name, bad := range map[string]string{
		"empty": "", "no signature": forged, "changed payload": forged + "." + signature,
		"expired": expired, "other secret": other, "signed with the raw secret": raw,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := s.Parse(bad)
			assert.ErrorIs(t, err, ErrUnauthorized)
		})
	}
}
