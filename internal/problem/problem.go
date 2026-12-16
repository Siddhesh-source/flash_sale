package problem

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/Siddhesh-source/flash-sale/internal/waitlist"
)

type Document struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail,omitempty"`
}

func Write(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Document{Type: "about:blank", Title: title, Status: status, Detail: detail})
}

func WriteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, inventory.ErrNotFound), errors.Is(err, waitlist.ErrNotFound):
		Write(w, http.StatusNotFound, "Not Found", "The requested resource was not found.")
	case errors.Is(err, store.ErrSoldOut), errors.Is(err, store.ErrAlreadyHolding), errors.Is(err, store.ErrWrongState), errors.Is(err, waitlist.ErrStockAvailable), errors.Is(err, waitlist.ErrAlreadyQueued):
		Write(w, http.StatusConflict, "Conflict", "The requested state transition is not allowed.")
	default:
		Write(w, http.StatusInternalServerError, "Internal Server Error", "The server could not complete the request.")
	}
}
