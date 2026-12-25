package identity

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// AuthenticatorKey reads the secret of an authenticator app.
func AuthenticatorKey(text string) ([]byte, error) {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimRight(strings.ReplaceAll(text, " ", ""), "=")))
	if err != nil || len(key) < 16 {
		return nil, errors.New("must be at least 26 characters of base32")
	}
	return key, nil
}

// authenticatorCode is RFC 6238 with the settings every app uses: SHA-1, six
// digits, 30 seconds.
func authenticatorCode(key []byte, step int64) string {
	h := hmac.New(sha1.New, key)
	_ = binary.Write(h, binary.BigEndian, step)
	sum := h.Sum(nil)
	at := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[at:])&0x7fffffff)%1_000_000)
}

// OperatorCode accepts the code of now or of a step to either side, for clocks
// that are a little off. Each code works once.
func (u *Users) OperatorCode(ctx context.Context, key []byte, code string) error {
	now := time.Now().Unix() / 30
	for step := now - 1; step <= now+1; step++ {
		if subtle.ConstantTimeCompare([]byte(authenticatorCode(key, step)), []byte(strings.TrimSpace(code))) != 1 {
			continue
		}
		tag, err := u.db.Exec(ctx, `INSERT INTO operator_codes (step) VALUES ($1) ON CONFLICT DO NOTHING`, step)
		if err != nil {
			return fmt.Errorf("use operator code: %w", err)
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
	}
	return ErrUnauthorized
}
