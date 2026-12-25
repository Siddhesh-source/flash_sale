package railapi

import (
	"io"
	"net/http"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/razorpay"
	"github.com/go-chi/chi/v5"
)

func (a *API) startPayment(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var body struct {
		TermsVersion string `json:"terms_version"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	checkout, err := a.cashier.Start(r.Context(), id, userID(r), body.TermsVersion)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, checkout)
}

// checkPayment takes Checkout's own field names, so the page passes its reply
// through unchanged.
func (a *API) checkPayment(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var body struct {
		PaymentID string `json:"razorpay_payment_id"`
		OrderID   string `json:"razorpay_order_id"`
		Signature string `json:"razorpay_signature"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	if err := a.cashier.Submitted(r.Context(), id, userID(r), body.OrderID, body.PaymentID, body.Signature); err != nil {
		return err
	}
	return a.getBooking(w, r)
}

func (a *API) webhook(w http.ResponseWriter, r *http.Request) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		return newProblem(http.StatusBadRequest, "invalid_request", "The body could not be read.")
	}
	err = a.cashier.Receive(r.Context(), chi.URLParam(r, "provider"), r.Header.Get("X-Razorpay-Signature"), r.Header.Get("X-Razorpay-Event-Id"), body)
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusOK)
	return nil
}

// moneyToWatch lists open reviews and refunds.
func (a *API) moneyToWatch(w http.ResponseWriter, r *http.Request) error {
	items, err := a.bookings.NeedsAttention(r.Context())
	if err != nil {
		return err
	}
	if items == nil {
		items = []booking.Attention{}
	}
	return writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a *API) resolveReview(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	if body.Action != "accept" && body.Action != "refund" {
		return newProblem(http.StatusBadRequest, "invalid_request", "Use the action accept or refund.")
	}
	if err := a.bookings.ResolveReview(r.Context(), id, body.Action == "accept", "operator"); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *API) compareMoney(w http.ResponseWriter, r *http.Request) error {
	results, err := a.cashier.Compare(r.Context(), 24*time.Hour)
	if err != nil {
		return newProblem(http.StatusBadGateway, "payment_unavailable", "A provider could not be compared. The server log says why.")
	}
	return writeJSON(w, http.StatusOK, map[string]any{"comparisons": results})
}

// scriptOrigins is where Checkout scripts, frames and calls may come from.
func scriptOrigins(clients []*razorpay.Client) string {
	out := ""
	for _, c := range clients {
		if c.Name == "razorpay" {
			out += " https://checkout.razorpay.com https://api.razorpay.com https://lumberjack.razorpay.com"
		} else {
			out += " " + c.URL
		}
	}
	return out
}
