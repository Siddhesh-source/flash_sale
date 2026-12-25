package railapi

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
	"github.com/google/uuid"
)

// recent remembers an answer per key for a second. When it is too old, one
// caller reads it again and the others wait for that, so the crowd's size does
// not matter to the database.
type recent[K comparable, T any] struct {
	mu   sync.Mutex
	kept map[K]*answer[T]
}

type answer[T any] struct {
	mu    sync.Mutex
	value T
	read  time.Time
}

const (
	recentFor  = time.Second
	recentKeys = 5000 // several times more runs than are ever on sale
)

func (c *recent[K, T]) get(ctx context.Context, key K, read func(context.Context, K) (T, error)) (T, error) {
	c.mu.Lock()
	if c.kept == nil || len(c.kept) >= recentKeys {
		c.kept = map[K]*answer[T]{}
	}
	a := c.kept[key]
	if a == nil {
		a = &answer[T]{}
		c.kept[key] = a
	}
	c.mu.Unlock()

	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Since(a.read) < recentFor {
		return a.value, nil
	}
	// The answer is for everyone who waits, so it must not end with the first.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	value, err := read(ctx, key)
	if err != nil {
		c.mu.Lock()
		if c.kept[key] == a { // or made-up keys would push out real ones
			delete(c.kept, key)
		}
		c.mu.Unlock()
		return value, err
	}
	a.value, a.read = value, time.Now()
	return value, nil
}

// crowdedAt is how many tickets make a crowd. Waiting pages then read the chart
// from a cache instead of each holding a stream open.
const crowdedAt = 1000

// statusResponse is all that a waiting page needs. It is the same for everyone
// with the same journey, so a cache in front of us can answer. It does not list
// the other journeys: a long route has hundreds, and a crowd reads this every
// few seconds.
type statusResponse struct {
	runStatus
	booking.Vacancy
}

type runStatus struct {
	Now       time.Time        `json:"now"`
	State     string           `json:"state"`
	OpensAt   time.Time        `json:"opens_at"`
	ProofBits int              `json:"proof_bits"`
	Crowded   bool             `json:"crowded"`
	Queue     waitingroom.Line `json:"queue"`
	left      *booking.Summary
}

func (a *API) status(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	from, to, err := journeyIn(r)
	if err != nil {
		return err
	}
	s, err := a.statuses.get(r.Context(), id, a.readStatus)
	if err != nil {
		return err
	}
	left, ok := s.left.Vacancy(from, to)
	if !ok {
		return errJourney
	}
	return writePublic(w, statusResponse{s, left})
}

var errJourney = newProblem(http.StatusBadRequest, "invalid_request", "from and to must be station positions on this train, in the order it stops.")

func journeyIn(r *http.Request) (from, to int, err error) {
	from, err1 := strconv.Atoi(r.URL.Query().Get("from"))
	to, err2 := strconv.Atoi(r.URL.Query().Get("to"))
	if err1 != nil || err2 != nil || from < 0 || to <= from || to > 62 {
		return 0, 0, errJourney
	}
	return from, to, nil
}

func (a *API) readStatus(ctx context.Context, id uuid.UUID) (runStatus, error) {
	run, err := a.recent.get(ctx, id, a.bookings.GetRun)
	if err != nil {
		return runStatus{}, err
	}
	s := runStatus{Now: time.Now(), State: run.Status, OpensAt: run.OpensAt, ProofBits: a.cfg.ProofBits}
	left, err := a.summaries.Of(ctx, id)
	if err != nil {
		return runStatus{}, err
	}
	if s.left = left[id]; s.left == nil {
		return runStatus{}, booking.ErrNotFound
	}
	if s.Queue, err = a.room.Line(ctx, id); err != nil {
		return runStatus{}, err
	}
	tickets := uint64(0)
	for _, l := range s.Queue.Lanes {
		tickets += l.Drawn + l.Late
	}
	s.Crowded = tickets >= crowdedAt
	return s, nil
}

func (a *API) snapshot(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	snap, err := a.snapshots.get(r.Context(), id, a.bookings.Snapshot)
	if err != nil {
		return err
	}
	return writePublic(w, snap)
}

// writePublic lets caches keep an answer for a second. It must hold nothing
// about the caller.
func writePublic(w http.ResponseWriter, body any) error {
	w.Header().Set("Cache-Control", "public, max-age=1")
	return writeJSON(w, http.StatusOK, body)
}
