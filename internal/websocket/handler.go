package websocket

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	"github.com/Siddhesh-source/flash-sale/internal/problem"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

type Handler struct {
	hub              *Hub
	inventoryService *inventory.Service
	authenticator    *auth.Authenticator
}

func NewHandler(hub *Hub, inventoryService *inventory.Service, authenticator *auth.Authenticator) *Handler {
	return &Handler{
		hub:              hub,
		inventoryService: inventoryService,
		authenticator:    authenticator,
	}
}

func (h *Handler) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	saleIDStr := chi.URLParam(r, "id")
	saleID, err := uuid.Parse(saleIDStr)
	if err != nil {
		problem.Write(w, http.StatusBadRequest, "Bad Request", "The sale ID is invalid.")
		return
	}

	claims, err := h.authenticator.Parse(auth.Token(r))
	if err != nil {
		problem.Write(w, http.StatusUnauthorized, "Unauthorized", "A valid bearer token is required.")
		return
	}
	userID := claims.Subject

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket upgrade failed: %v", err)
		return
	}

	client := NewClient(h.hub, conn)

	// Queue the current stock before subscribing: until the hub knows about
	// the client, nothing else can send to or close its channel.
	_, stats, err := h.inventoryService.GetSale(r.Context(), saleID)
	if err == nil {
		initialMsg := map[string]interface{}{
			"event": "stock_update",
			"data": map[string]interface{}{
				"remaining": stats.Available,
			},
		}
		if msgBytes, err := json.Marshal(initialMsg); err == nil {
			client.DirectSend(msgBytes)
		}
	}
	h.hub.Subscribe(saleID.String(), userID, client)

	go client.StartWritePump()
	go client.StartReadPump()

	log.Printf("WebSocket connected: sale=%s user=%s", saleID, userID)
}
