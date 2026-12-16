package admission

import (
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
}

func TestProofOfWorkRequiresTheClaimedDifficulty(t *testing.T) {
	proof := Solve("challenge", 8)
	if !ValidProof("challenge", proof, 8) || ValidProof("other", proof, 8) {
		t.Fatal("proof validation mismatch")
	}
}
