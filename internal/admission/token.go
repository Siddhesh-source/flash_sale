package admission

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var ErrInvalidToken = errors.New("invalid admission token")

type Claims struct {
	SaleID     string `json:"sale"`
	UserID     string `json:"user"`
	Challenge  string `json:"challenge"`
	Difficulty int    `json:"difficulty"`
	Expires    int64  `json:"exp"`
}

func Issue(secret string, claims Claims) (string, error) {
	if claims.SaleID == "" || claims.UserID == "" || claims.Challenge == "" || claims.Expires <= time.Now().Unix() {
		return "", ErrInvalidToken
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("encode admission claims: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + sign(secret, encoded), nil
}

func Parse(secret, token string) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 || !hmac.Equal([]byte(parts[1]), []byte(sign(secret, parts[0]))) {
		return Claims{}, ErrInvalidToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	var claims Claims
	if json.Unmarshal(payload, &claims) != nil || claims.SaleID == "" || claims.UserID == "" || claims.Challenge == "" || claims.Expires <= time.Now().Unix() || claims.Difficulty < 0 || claims.Difficulty > 20 {
		return Claims{}, ErrInvalidToken
	}
	return claims, nil
}

func ValidProof(challenge, proof string, difficulty int) bool {
	if difficulty == 0 {
		return proof != ""
	}
	sum := sha256.Sum256([]byte(challenge + ":" + proof))
	leading := 0
	for _, b := range sum {
		if b == 0 {
			leading += 8
			continue
		}
		for bit := byte(0x80); bit != 0 && b&bit == 0; bit >>= 1 {
			leading++
		}
		break
	}
	return leading >= difficulty
}

func Solve(challenge string, difficulty int) string {
	for nonce := int64(0); ; nonce++ {
		proof := strconv.FormatInt(nonce, 10)
		if ValidProof(challenge, proof, difficulty) {
			return proof
		}
	}
}

func sign(secret, value string) string {
	h := hmac.New(sha256.New, []byte(secret))
	_, _ = h.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}
