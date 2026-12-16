package handlers

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	"github.com/Siddhesh-source/flash-sale/internal/models"
	"github.com/Siddhesh-source/flash-sale/internal/problem"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type SalesHandler struct {
	inventoryService *inventory.Service
}

func NewSalesHandler(inventoryService *inventory.Service) *SalesHandler {
	return &SalesHandler{
		inventoryService: inventoryService,
	}
}

type CreateSaleRequest struct {
	Name       string    `json:"name"`
	PriceCents int64     `json:"price_cents"`
	TotalStock int       `json:"total_stock"`
	StartTime  time.Time `json:"start_time"`
	EndTime    time.Time `json:"end_time"`
}

type SaleResponse struct {
	*models.Sale
	Stats *models.SaleStats `json:"stats,omitempty"`
}

type UpdateStatusRequest struct {
	Status models.SaleStatus `json:"status"`
}

func (h *SalesHandler) CreateSale(w http.ResponseWriter, r *http.Request) {
	var req CreateSaleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The request body is invalid.")
		return
	}

	sale := &models.Sale{
		Name:       req.Name,
		PriceCents: req.PriceCents,
		TotalStock: req.TotalStock,
		StartTime:  req.StartTime,
		EndTime:    req.EndTime,
	}

	if err := h.inventoryService.CreateSale(r.Context(), sale); err != nil {
		problem.WriteError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(SaleResponse{Sale: sale}) // a write error means the client went away
}

func (h *SalesHandler) GetSale(w http.ResponseWriter, r *http.Request) {
	saleIDStr := chi.URLParam(r, "id")
	saleID, err := uuid.Parse(saleIDStr)
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The sale ID is invalid.")
		return
	}

	sale, stats, err := h.inventoryService.GetSale(r.Context(), saleID)
	if err != nil {
		problem.WriteError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(SaleResponse{Sale: sale, Stats: stats}) // a write error means the client went away
}

func (h *SalesHandler) UpdateSaleStatus(w http.ResponseWriter, r *http.Request) {
	saleIDStr := chi.URLParam(r, "id")
	saleID, err := uuid.Parse(saleIDStr)
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The sale ID is invalid.")
		return
	}

	var req UpdateStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The request body is invalid.")
		return
	}

	if err := h.inventoryService.UpdateSaleStatus(r.Context(), saleID, req.Status); err != nil {
		problem.WriteError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
