package railapi

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
	"github.com/google/uuid"
)

// recent remembers an answer per run for a second. When it is too old, one
// caller reads it again and the others wait for that, so the crowd's size does
// not matter to the database.
type recent[T any] struct {
	mu   sync.Mutex
	runs map[uuid.UUID]*answer[T]
}

type answer[T any] struct {
	mu    sync.Mutex
	value T
	read  time.Time
}

const recentFor = time.Second

func (c *recent[T]) get(ctx context.Context, run uuid.UUID, read func(context.Context, uuid.UUID) (T, error)) (T, error) {
	c.mu.Lock()
	if c.runs == nil || len(c.runs) >= 1000 { // more runs than we ever have open
		c.runs = map[uuid.UUID]*answer[T]{}
	}
	a := c.runs[run]
	if a == nil {
		a = &answer[T]{}
		c.runs[run] = a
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
	value, err := read(ctx, run)
	if err != nil {
		return value, err
	}
	a.value, a.read = value, time.Now()
	return value, nil
}

// crowdedAt is how many tickets make a crowd. Waiting pages then read the chart
// from a cache instead of each holding a stream open.
const crowdedAt = 1000

// statusResponse is all that a waiting page needs. It is the same for everyone,
// so a cache in front of us can answer.
type statusResponse struct {
	Now       time.Time        `json:"now"`
	State     string           `json:"state"`
	OpensAt   time.Time        `json:"opens_at"`
	ProofBits int              `json:"proof_bits"`
	Crowded   bool             `json:"crowded"`
	Queue     waitingroom.Line `json:"queue"`
	booking.Vacancy
}

func (a *API) status(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	s, err := a.statuses.get(r.Context(), id, a.readStatus)
	if err != nil {
		return err
	}
	return writePublic(w, s)
}

func (a *API) readStatus(ctx context.Context, id uuid.UUID) (statusResponse, error) {
	run, err := a.recent.get(ctx, id, a.bookings.GetRun)
	if err != nil {
		return statusResponse{}, err
	}
	s := statusResponse{Now: time.Now(), State: run.Status, OpensAt: run.OpensAt, ProofBits: a.cfg.ProofBits}
	if s.Vacancy, err = a.bookings.Vacancy(ctx, id); err != nil {
		return statusResponse{}, err
	}
	if s.Queue, err = a.room.Line(ctx, id); err != nil {
		return statusResponse{}, err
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
