package auth

import (
	"testing"
	"time"
)

func TestIssueAndParse(t *testing.T) {
	authenticator := New("test-secret")
	token, err := authenticator.Issue("alice")
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	claims, err := authenticator.Parse(token)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if claims.Subject != "alice" || claims.Role != "user" || claims.Expires <= time.Now().Unix() {
		t.Fatalf("unexpected claims: %+v", claims)
	}
}

func TestParseRejectsTamperedToken(t *testing.T) {
	authenticator := New("test-secret")
	token, err := authenticator.Issue("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authenticator.Parse(token + "tampered"); err == nil {
		t.Fatal("Parse() accepted a tampered token")
	}
}

func TestAdminNameGetsAdminRole(t *testing.T) {
	token, err := New("test-secret").Issue("admin")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := New("test-secret").Parse(token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Role != "admin" {
		t.Fatalf("role = %q, want admin", claims.Role)
	}
}
