package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/problem"
)

type AuthHandler struct{ authenticator *auth.Authenticator }

type DemoTokenRequest struct {
	Name string `json:"name"`
}

type DemoTokenResponse struct {
	Token string `json:"token"`
	Role  string `json:"role"`
}

func NewAuthHandler(authenticator *auth.Authenticator) *AuthHandler {
	return &AuthHandler{authenticator: authenticator}
}

func (h *AuthHandler) DemoToken(w http.ResponseWriter, r *http.Request) {
	var request DemoTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The request body is invalid.")
		return
	}
	token, err := h.authenticator.Issue(request.Name)
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "A user name is required.")
		return
	}
	role := "user"
	if request.Name == "admin" {
		role = "admin"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(DemoTokenResponse{Token: token, Role: role})
}
