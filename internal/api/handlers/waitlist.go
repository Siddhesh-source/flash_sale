package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/problem"
	"github.com/Siddhesh-source/flash-sale/internal/waitlist"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type WaitlistHandler struct {
	waitlistService *waitlist.Service
}

func NewWaitlistHandler(waitlistService *waitlist.Service) *WaitlistHandler {
	return &WaitlistHandler{
		waitlistService: waitlistService,
	}
}

func (h *WaitlistHandler) Join(w http.ResponseWriter, r *http.Request) {
	saleIDStr := chi.URLParam(r, "id")
	saleID, err := uuid.Parse(saleIDStr)
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The sale ID is invalid.")
		return
	}
	claims, _ := auth.ClaimsFromContext(r.Context())
	response, err := h.waitlistService.Join(r.Context(), saleID, claims.Subject)
	if err != nil {
		problem.WriteError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(response) // a write error means the client went away
}

func (h *WaitlistHandler) GetPosition(w http.ResponseWriter, r *http.Request) {
	saleIDStr := chi.URLParam(r, "id")
	saleID, err := uuid.Parse(saleIDStr)
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The sale ID is invalid.")
		return
	}
	claims, _ := auth.ClaimsFromContext(r.Context())

	response, err := h.waitlistService.GetPosition(r.Context(), saleID, claims.Subject)
	if err != nil {
		problem.WriteError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response) // a write error means the client went away
}

func (h *WaitlistHandler) Leave(w http.ResponseWriter, r *http.Request) {
	saleIDStr := chi.URLParam(r, "id")
	saleID, err := uuid.Parse(saleIDStr)
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The sale ID is invalid.")
		return
	}
	claims, _ := auth.ClaimsFromContext(r.Context())

	if err := h.waitlistService.Leave(r.Context(), saleID, claims.Subject); err != nil {
		problem.WriteError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
