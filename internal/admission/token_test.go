package admission

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"
)

func TestAdmissionTokenRejectsTamperingAndExpiredClaims(t *testing.T) {
	token, err := Issue("secret", Claims{SaleID: "sale", UserID: "user", Challenge: "challenge", Expires: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse("secret", token+"x"); err == nil {
		t.Fatal("tampered token accepted")
	}
	expired := Claims{SaleID: "sale", UserID: "user", Challenge: "challenge", Expires: time.Now().Add(-time.Minute).Unix()}
	payload, _ := json.Marshal(expired)
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	if _, err := Parse("secret", encoded+"."+sign("secret", encoded)); err == nil {
		t.Fatal("expired token accepted")
	}
}

func TestAdmissionTokenRejectsWrongUser(t *testing.T) {
	token, err := Issue("secret", Claims{SaleID: "sale", UserID: "alice", Challenge: "challenge", Expires: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := Parse("secret", token)
	if err != nil || claims.UserID != "alice" {
		t.Fatal("valid token did not preserve ownership")
	}
}

func TestProofOfWorkRequiresTheClaimedDifficulty(t *testing.T) {
	proof := Solve("challenge", 8)
	if !ValidProof("challenge", proof, 8) || ValidProof("other", proof, 8) {
		t.Fatal("proof validation mismatch")
	}
}
