package handlers

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	"github.com/Siddhesh-source/flash-sale/internal/problem"
	"github.com/google/uuid"
)

type AdminHandler struct {
	inventoryService *inventory.Service
}

func NewAdminHandler(inventoryService *inventory.Service) *AdminHandler {
	return &AdminHandler{inventoryService: inventoryService}
}

type AdminSnapshot struct {
	GeneratedAt time.Time       `json:"generated_at"`
	Sale        any             `json:"sale"`
	Stats       any             `json:"stats"`
	Signals     AdminSignalData `json:"signals"`
}

type AdminSignalData struct {
	QueueDepth      *int   `json:"queue_depth"`
	AdmittedUsers   *int   `json:"admitted_users"`
	BlockedBots     *int   `json:"blocked_bots"`
	Reconciliation  *int   `json:"reconciliation_drift"`
	PaymentFailures *int   `json:"payment_failures"`
	ServiceHealth   string `json:"service_health"`
}

func (h *AdminHandler) Snapshot(w http.ResponseWriter, r *http.Request) {
	saleID, err := uuid.Parse(r.URL.Query().Get("sale_id"))
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "A valid sale_id is required.")
		return
	}
	sale, stats, err := h.inventoryService.GetSale(r.Context(), saleID)
	if err != nil {
		problem.WriteError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(AdminSnapshot{
		GeneratedAt: time.Now().UTC(),
		Sale:        sale,
		Stats:       stats,
		Signals:     AdminSignalData{ServiceHealth: "ok"},
	})
}
