package identity

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The SHA-1 examples of RFC 6238, appendix B, cut to six digits.
func TestAuthenticatorCode(t *testing.T) {
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		assert.Equal(t, want, authenticatorCode([]byte("12345678901234567890"), at/30))
	}
	key, err := AuthenticatorKey("gezd gnbv gy3t qojq gezd gnbv gy3t qojq")
	assert.NoError(t, err)
	assert.Equal(t, "12345678901234567890", string(key))
	_, err = AuthenticatorKey("GEZDGNBV")
	assert.Error(t, err)
}
