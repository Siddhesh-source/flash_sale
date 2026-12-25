package railapi

import (
	"context"
	"net/http"
	"slices"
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
	RunID   uuid.UUID     `json:"run_id"`
	Class   booking.Class `json:"class"`
	OpensAt time.Time     `json:"opens_at"`
	booking.Vacancy
}

type searchResponse struct {
	AsOf   time.Time    `json:"as_of"` // when what is left was checked
	Trains []foundTrain `json:"trains"`
}

func (a *API) readPlaces(ctx context.Context, _ string) ([]booking.Place, error) {
	places, err := a.bookings.Places(ctx)
	if places == nil {
		places = []booking.Place{}
	}
	return places, err
}

func (a *API) stations(w http.ResponseWriter, r *http.Request) error {
	places, err := a.places.get(r.Context(), "", a.readPlaces)
	if err != nil {
		return err
	}
	return writePublic(w, map[string]any{"stations": places})
}

func (a *API) openings(w http.ResponseWriter, r *http.Request) error {
	next, err := a.opening.get(r.Context(), a.cfg.RunProvider, a.bookings.Openings)
	if err != nil {
		return err
	}
	if next == nil {
		next = []booking.Opening{}
	}
	return writePublic(w, map[string]any{"now": time.Now(), "openings": next})
}

type route struct {
	from, to string
	date     string // when the train leaves from, Indian time
}

// search answers which trains go there on a date and what is left. What is
// left is advice, up to a second old. Only a hold is a promise.
func (a *API) search(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	want := route{q.Get("from"), q.Get("to"), q.Get("date")}
	places, err := a.places.get(r.Context(), "", a.readPlaces)
	if err != nil {
		return err
	}
	for _, code := range []string{want.from, want.to} {
		if !slices.ContainsFunc(places, func(p booking.Place) bool { return p.Code == code }) {
			return newProblem(http.StatusBadRequest, "unknown_station", "from and to must be station codes from /api/stations.")
		}
	}
	if want.from == want.to {
		return newProblem(http.StatusBadRequest, "invalid_request", "from and to must be two different stations.")
	}
	date, err := time.Parse(time.DateOnly, want.date)
	if err != nil {
		return newProblem(http.StatusBadRequest, "invalid_date", "date must be the day you leave, such as 2027-01-31.")
	}
	if ahead := time.Until(date); ahead < -48*time.Hour || ahead > 14*24*time.Hour { // nothing is on sale then
		return writePublic(w, searchResponse{AsOf: time.Now(), Trains: []foundTrain{}})
	}
	found, err := a.searches.get(r.Context(), want, a.findTrains)
	if err != nil {
		return err
	}
	return writePublic(w, found)
}

func (a *API) findTrains(ctx context.Context, want route) (searchResponse, error) {
	date, err := time.Parse(time.DateOnly, want.date)
	if err != nil {
		return searchResponse{}, err
	}
	departures, err := a.bookings.Departures(ctx, a.cfg.RunProvider, want.from, want.to, date)
	if err != nil {
		return searchResponse{}, err
	}
	out := searchResponse{AsOf: time.Now(), Trains: []foundTrain{}}
	ids := make([]uuid.UUID, len(departures))
	for i, d := range departures {
		ids[i] = d.RunID
	}
	left, err := a.summaries.Of(ctx, ids...)
	if err != nil {
		return searchResponse{}, err
	}
	for _, d := range departures {
		summary := left[d.RunID]
		if summary == nil {
			continue
		}
		vacancy, _ := summary.Vacancy(d.From, d.To)
		n := len(out.Trains)
		if n == 0 || out.Trains[n-1].Number != d.Number {
			out.Trains = append(out.Trains, foundTrain{Number: d.Number, Train: d.Train, OriginDate: d.OriginDate,
				From: d.From, To: d.To, DepartsAt: d.DepartsAt, ArrivesAt: d.ArrivesAt})
			n++
		}
		out.Trains[n-1].Classes = append(out.Trains[n-1].Classes, foundClass{d.RunID, d.Class, d.OpensAt, vacancy})
	}
	return out, nil
}
