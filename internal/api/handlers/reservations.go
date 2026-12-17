package handlers

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/problem"
	"github.com/Siddhesh-source/flash-sale/internal/reservation"
	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/Siddhesh-source/flash-sale/internal/waitlist"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type ReservationsHandler struct {
	reservationService *reservation.Service
	waitlistService    *waitlist.Service
}

func (h *ReservationsHandler) Get(w http.ResponseWriter, r *http.Request) {
	reservationID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The reservation ID is invalid.")
		return
	}
	claims, _ := auth.ClaimsFromContext(r.Context())
	current, err := h.reservationService.Get(r.Context(), reservationID)
	if err != nil {
		problem.WriteError(w, err)
		return
	}
	if current.UserID != claims.Subject {
		problem.Write(w, http.StatusForbidden, "Forbidden", "The reservation belongs to another user.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(current)
}

func NewReservationsHandler(reservationService *reservation.Service, waitlistService ...*waitlist.Service) *ReservationsHandler {
	var queue *waitlist.Service
	if len(waitlistService) > 0 {
		queue = waitlistService[0]
	}
	return &ReservationsHandler{
		reservationService: reservationService,
		waitlistService:    queue,
	}
}

func (h *ReservationsHandler) Reserve(w http.ResponseWriter, r *http.Request) {
	saleIDStr := chi.URLParam(r, "id")
	saleID, err := uuid.Parse(saleIDStr)
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The sale ID is invalid.")
		return
	}

	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		problem.Write(w, http.StatusUnauthorized, "Unauthorized", "A valid bearer token is required.")
		return
	}

	idempotencyKey := r.Header.Get("Idempotency-Key")
	if h.waitlistService != nil {
		if err := h.waitlistService.Validate(r.Context(), saleID, claims.Subject, r.Header.Get("X-Admission-Token"), r.Header.Get("X-Admission-Proof")); err != nil {
			problem.Write(w, http.StatusForbidden, "Forbidden", "A valid admission token and proof are required.")
			return
		}
	}

	reservation, err := h.reservationService.Reserve(r.Context(), claims.Subject, saleID, idempotencyKey)
	if err != nil {
		problem.WriteError(w, err)
		return
	}
	if h.waitlistService != nil {
		_ = h.waitlistService.Consume(r.Context(), saleID, claims.Subject, r.Header.Get("X-Admission-Token"))
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(reservation) // a write error means the client went away
}

func (h *ReservationsHandler) Confirm(w http.ResponseWriter, r *http.Request) {
	reservationIDStr := chi.URLParam(r, "id")
	reservationID, err := uuid.Parse(reservationIDStr)
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The reservation ID is invalid.")
		return
	}
	claims, _ := auth.ClaimsFromContext(r.Context())
	current, err := h.reservationService.Get(r.Context(), reservationID)
	if err != nil {
		problem.WriteError(w, err)
		return
	}
	if current.UserID != claims.Subject {
		problem.Write(w, http.StatusForbidden, "Forbidden", "The reservation belongs to another user.")
		return
	}
	if current.Status == store.StatusExpired || time.Now().After(current.ExpiresAt) {
		problem.Write(w, http.StatusGone, "Gone", "The reservation has expired.")
		return
	}

	order, err := h.reservationService.Confirm(r.Context(), reservationID)
	if err != nil {
		problem.WriteError(w, err)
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
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The reservation ID is invalid.")
		return
	}
	claims, _ := auth.ClaimsFromContext(r.Context())
	current, err := h.reservationService.Get(r.Context(), reservationID)
	if err != nil {
		problem.WriteError(w, err)
		return
	}
	if current.UserID != claims.Subject {
		problem.Write(w, http.StatusForbidden, "Forbidden", "The reservation belongs to another user.")
		return
	}
	if current.Status == store.StatusExpired || time.Now().After(current.ExpiresAt) {
		problem.Write(w, http.StatusGone, "Gone", "The reservation has expired.")
		return
	}

	if err := h.reservationService.Release(r.Context(), reservationID); err != nil {
		problem.WriteError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
