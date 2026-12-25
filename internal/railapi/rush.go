package railapi

import (
	"net/http"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
)

func (a *API) currentRush(w http.ResponseWriter, r *http.Request) error {
	run, next, err := a.bookings.CurrentRush(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, struct {
		Run    booking.Run `json:"run"`
		NextAt time.Time   `json:"next_at"`
	}{run, next})
}

// doubleSell is public: anyone may try. The attempt is always undone.
func (a *API) doubleSell(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var body struct {
		Coach  string `json:"coach"`
		Number int    `json:"number"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	answer, err := a.bookings.TryDoubleSell(r.Context(), id, body.Coach, body.Number)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, answer)
}

func (a *API) setFaults(w http.ResponseWriter, r *http.Request) error {
	var f booking.Faults
	if err := readJSON(w, r, &f); err != nil {
		return err
	}
	if err := a.bookings.SetFaults(r.Context(), f, "operator"); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, f)
}

func (a *API) restartRush(w http.ResponseWriter, r *http.Request) error {
	if err := a.bookings.RestartRush(r.Context(), "operator"); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
