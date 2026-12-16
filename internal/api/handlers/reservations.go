package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Siddhesh-source/flash-sale/internal/reservation"
	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type ReservationsHandler struct {
	reservationService *reservation.Service
}

func NewReservationsHandler(reservationService *reservation.Service) *ReservationsHandler {
	return &ReservationsHandler{
		reservationService: reservationService,
	}
}

func (h *ReservationsHandler) Reserve(w http.ResponseWriter, r *http.Request) {
	saleIDStr := chi.URLParam(r, "id")
	saleID, err := uuid.Parse(saleIDStr)
	if err != nil {
		http.Error(w, "Invalid sale ID", http.StatusBadRequest)
		return
	}

	userID := r.Header.Get("X-User-ID") // TODO(phase5): derive identity from JWT.
	if userID == "" {
		http.Error(w, "X-User-ID is required", http.StatusBadRequest)
		return
	}

	idempotencyKey := r.Header.Get("Idempotency-Key")

	reservation, err := h.reservationService.Reserve(r.Context(), userID, saleID, idempotencyKey)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrSoldOut) || errors.Is(err, store.ErrAlreadyHolding) {
			status = http.StatusConflict
		}
		http.Error(w, err.Error(), status)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(reservation) // a write error means the client went away
}

func (h *ReservationsHandler) Confirm(w http.ResponseWriter, r *http.Request) {
	reservationIDStr := chi.URLParam(r, "id")
	reservationID, err := uuid.Parse(reservationIDStr)
	if err != nil {
		http.Error(w, "Invalid reservation ID", http.StatusBadRequest)
		return
	}

	order, err := h.reservationService.Confirm(r.Context(), reservationID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(order) // a write error means the client went away
}

func (h *ReservationsHandler) Release(w http.ResponseWriter, r *http.Request) {
	reservationIDStr := chi.URLParam(r, "id")
	reservationID, err := uuid.Parse(reservationIDStr)
	if err != nil {
		http.Error(w, "Invalid reservation ID", http.StatusBadRequest)
		return
	}

	if err := h.reservationService.Release(r.Context(), reservationID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
