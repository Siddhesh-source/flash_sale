package booking

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Vacancy is what is left on a run for one journey, for everyone to see. It is
// advice, not a promise: only a hold is a promise.
type Vacancy struct {
	FreeBerths     int   `json:"free_berths"` // free all the way
	FarePaise      int64 `json:"fare_paise"`  // for one passenger
	WaitlistPlaces int   `json:"waitlist_places"`
}

// Summary is what is left on a run. It never changes once made. One mask for
// each berth answers for any pair of stations, so a run keeps one summary
// however many journeys people ask about.
type Summary struct {
	revision  int64
	hasBerths bool
	tariff    Tariff
	km        []int    // from the origin, by station
	taken     []uint64 // by berth
	places    int
}

// Vacancy answers for one journey. ok is false if it is not on the route.
func (s *Summary) Vacancy(from, to int) (v Vacancy, ok bool) {
	if from < 0 || to <= from || to >= len(s.km) {
		return Vacancy{}, false
	}
	v = Vacancy{FarePaise: s.tariff.Fare(s.km[to]-s.km[from], 1), WaitlistPlaces: s.places}
	for _, taken := range s.taken {
		if taken&legMask(from, to) == 0 {
			v.FreeBerths++
		}
	}
	return v, true
}

// Summaries keeps the latest summary of each run in memory. Nothing rebuilds
// them in the background: a run that nobody asks about costs nothing, and one
// that has not changed since is not read again.
type Summaries struct {
	store   *Store
	mu      sync.Mutex
	runs    map[uuid.UUID]*Summary
	rebuilt atomic.Int64
}

func NewSummaries(store *Store) *Summaries {
	return &Summaries{store: store, runs: map[uuid.UUID]*Summary{}}
}

// maxSummaries is several times more runs than are ever on sale.
const maxSummaries = 5000

// Of returns the summaries of runs as they are now. Unknown runs are missing
// from the answer.
func (s *Summaries) Of(ctx context.Context, runs ...uuid.UUID) (map[uuid.UUID]*Summary, error) {
	type state struct {
		id        uuid.UUID
		revision  int64
		hasBerths bool
	}
	rows, err := s.store.db.Query(ctx, `SELECT id, revision, has_berths FROM runs WHERE id = ANY ($1)`, runs)
	if err != nil {
		return nil, fmt.Errorf("read revisions: %w", err)
	}
	states, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (state, error) {
		var x state
		err := row.Scan(&x.id, &x.revision, &x.hasBerths)
		return x, err
	})
	if err != nil {
		return nil, fmt.Errorf("read revisions: %w", err)
	}
	found := make(map[uuid.UUID]*Summary, len(states))
	var old []uuid.UUID
	s.mu.Lock()
	for _, x := range states {
		if have := s.runs[x.id]; have != nil && have.revision >= x.revision && have.hasBerths == x.hasBerths {
			found[x.id] = have
		} else {
			old = append(old, x.id)
		}
	}
	s.mu.Unlock()
	if len(old) == 0 {
		return found, nil
	}
	fresh, err := s.store.summarise(ctx, old)
	if err != nil {
		return nil, err
	}
	s.rebuilt.Add(int64(len(fresh)))
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.runs)+len(fresh) > maxSummaries {
		clear(s.runs)
	}
	for id, summary := range fresh {
		s.runs[id], found[id] = summary, summary
	}
	return found, nil
}

// summarise reads in one statement, so a summary fits its revision.
func (s *Store) summarise(ctx context.Context, runs []uuid.UUID) (map[uuid.UUID]*Summary, error) {
	rows, err := s.db.Query(ctx, `
		SELECT r.id, r.class, r.revision, r.has_berths,
		       (SELECT array_agg(distance_km ORDER BY position) FROM stations WHERE train_id = r.train_id),
		       (SELECT array_agg(coalesce(a.taken, 0)) FROM berths b LEFT JOIN (
		            SELECT berth_id, bit_or((1::bigint << upper(legs)) - (1::bigint << lower(legs))) AS taken
		            FROM allocations WHERE run_id = r.id AND active GROUP BY berth_id) a ON a.berth_id = b.id
		        WHERE b.run_id = r.id),
		       greatest(r.waitlist_limit - (SELECT count(*) FROM bookings WHERE run_id = r.id AND status IN ('wl_offered', 'waitlisted')), 0)
		FROM runs r WHERE r.id = ANY ($1)`, runs)
	if err != nil {
		return nil, fmt.Errorf("summarise runs: %w", err)
	}
	found := map[uuid.UUID]*Summary{}
	var id uuid.UUID
	var class Class
	var one Summary
	var taken []int64
	_, err = pgx.ForEachRow(rows, []any{&id, &class, &one.revision, &one.hasBerths, &one.km, &taken, &one.places}, func() error {
		summary := one
		summary.tariff = s.rules.Tariffs[class]
		summary.km = append([]int(nil), one.km...)
		summary.taken = make([]uint64, len(taken))
		for i, t := range taken {
			summary.taken[i] = uint64(t)
		}
		found[id] = &summary
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("summarise runs: %w", err)
	}
	return found, nil
}

// Opening is a run that is about to go on sale.
type Opening struct {
	RunID      uuid.UUID `json:"run_id"`
	Class      Class     `json:"class"`
	Number     string    `json:"number"`
	Train      string    `json:"train"`
	From       string    `json:"from"` // the ends of the route
	To         string    `json:"to"`
	OriginDate string    `json:"origin_date"`
	OpensAt    time.Time `json:"opens_at"`
}

// Openings lists the runs of the timetable that open next, soonest first.
func (s *Store) Openings(ctx context.Context, provider string) ([]Opening, error) {
	rows, err := s.db.Query(ctx, `
		SELECT r.id, r.class, t.number, t.name,
		       (SELECT c.name FROM stations s JOIN cities c USING (code) WHERE s.train_id = t.id ORDER BY s.position LIMIT 1),
		       (SELECT c.name FROM stations s JOIN cities c USING (code) WHERE s.train_id = t.id ORDER BY s.position DESC LIMIT 1),
		       to_char(r.origin_date, 'YYYY-MM-DD'), r.opens_at
		FROM runs r JOIN trains t ON t.id = r.train_id
		WHERE r.timetabled AND r.provider = $1 AND r.opens_at > clock_timestamp()
		ORDER BY r.opens_at, t.number, r.class LIMIT 4`, provider)
	if err != nil {
		return nil, fmt.Errorf("list openings: %w", err)
	}
	next, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Opening])
	if err != nil {
		return nil, fmt.Errorf("list openings: %w", err)
	}
	return next, nil
}
