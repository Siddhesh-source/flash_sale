package identity

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const secret = "a test secret that is long enough"

func TestSessionRoundTrip(t *testing.T) {
	s := NewSessions(secret)
	id := uuid.New()
	token, err := s.ForUser(id)
	require.NoError(t, err)
	session, err := s.Parse(token)
	require.NoError(t, err)
	assert.Equal(t, id, session.UserID)
	assert.False(t, session.Operator)

	token, err = s.ForOperator()
	require.NoError(t, err)
	session, err = s.Parse(token)
	require.NoError(t, err)
	assert.True(t, session.Operator)
}

func TestSessionRefusesForgeries(t *testing.T) {
	s := NewSessions(secret)
	token, err := s.ForUser(uuid.New())
	require.NoError(t, err)
	_, signature, _ := strings.Cut(token, ".")
	forged := base64.RawURLEncoding.EncodeToString([]byte(`{"operator":true,"exp":99999999999}`))
	expired, err := s.sign(Session{UserID: uuid.New(), Expires: 1})
	require.NoError(t, err)
	other, err := NewSessions("another secret entirely").ForOperator()
	require.NoError(t, err)
	// The old server signs with the same secret and trusts any typed name.
	old, err := auth.New(secret).Issue("admin")
	require.NoError(t, err)

	for name, bad := range map[string]string{
		"empty": "", "no signature": forged, "changed payload": forged + "." + signature,
		"expired": expired, "other secret": other, "old server's token": old,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := s.Parse(bad)
			assert.ErrorIs(t, err, ErrUnauthorized)
		})
	}
}
