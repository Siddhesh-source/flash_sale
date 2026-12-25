package railapi

import (
	"net/http"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/google/uuid"
)

// foundTrain is one train on one date, with every class on sale.
type foundTrain struct {
	Number     string       `json:"number"`
	Train      string       `json:"train"`
	OriginDate string       `json:"origin_date"`
	From       int          `json:"from"` // positions of the two stations on this train
	To         int          `json:"to"`
	DepartsAt  time.Time    `json:"departs_at"`
	ArrivesAt  time.Time    `json:"arrives_at"`
	Classes    []foundClass `json:"classes"`
}

type foundClass struct {
	RunID          uuid.UUID     `json:"run_id"`
	Class          booking.Class `json:"class"`
	OpensAt        time.Time     `json:"opens_at"`
	FreeBerths     int           `json:"free_berths"`
	FarePaise      int64         `json:"fare_paise"` // for one passenger
	WaitlistPlaces int           `json:"waitlist_places"`
}

func (a *API) stations(w http.ResponseWriter, r *http.Request) error {
	places, err := a.bookings.Places(r.Context())
	if err != nil {
		return err
	}
	if places == nil {
		places = []booking.Place{}
	}
	return writePublic(w, map[string]any{"stations": places})
}

// search answers which trains go there and what is left. What is left is
// advice, up to a second old. Only a hold is a promise.
func (a *API) search(w http.ResponseWriter, r *http.Request) error {
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if from == "" || to == "" || from == to {
		return newProblem(http.StatusBadRequest, "invalid_request", "from and to must be two different station codes.")
	}
	departures, err := a.bookings.Departures(r.Context(), a.cfg.RunProvider, from, to)
	if err != nil {
		return err
	}
	trains := []foundTrain{}
	for _, d := range departures {
		left, err := a.vacancies.get(r.Context(), d.RunID, a.bookings.Vacancy)
		if err != nil {
			return err
		}
		n := len(trains)
		if n == 0 || trains[n-1].Number != d.Number || trains[n-1].OriginDate != d.OriginDate {
			trains = append(trains, foundTrain{Number: d.Number, Train: d.Train, OriginDate: d.OriginDate,
				From: d.From, To: d.To, DepartsAt: d.DepartsAt, ArrivesAt: d.ArrivesAt})
			n++
		}
		journey := booking.Journey(d.From, d.To)
		trains[n-1].Classes = append(trains[n-1].Classes, foundClass{RunID: d.RunID, Class: d.Class, OpensAt: d.OpensAt,
			FreeBerths: left.Free[journey], FarePaise: left.Fares[journey], WaitlistPlaces: left.WaitlistPlaces})
	}
	return writePublic(w, map[string]any{"as_of": time.Now(), "trains": trains})
}
