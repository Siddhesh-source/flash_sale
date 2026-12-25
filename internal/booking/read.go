package booking

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Run is the public view of a run. Its status follows from the database clock.
type Run struct {
	ID         uuid.UUID `json:"id"`
	Kind       Kind      `json:"kind"`
	Train      string    `json:"train"`
	Number     string    `json:"number"`
	Class      Class     `json:"class"`
	Provider   string    `json:"provider"` // who takes the payment
	OriginDate string    `json:"origin_date"`
	Status     string    `json:"status"` // scheduled, open, closed or charted
	OpensAt    time.Time `json:"opens_at"`
	ClosesAt   time.Time `json:"closes_at"`
	ChartAt    time.Time `json:"chart_at"`
	Stations   []Station `json:"stations"`

	Classes []RunClass `json:"classes,omitempty"` // every class of this train on this date
}

// RunClass names the run of a train in one class.
type RunClass struct {
	RunID uuid.UUID `json:"run_id"`
	Class Class     `json:"class"`
}

// Station is one stop. A journey is written as two positions.
type Station struct {
	Position   int    `json:"position"`
	Code       string `json:"code"`
	Name       string `json:"name"`
	DistanceKm int    `json:"distance_km"`

	ArrivesAt time.Time `json:"arrives_at"`
	DepartsAt time.Time `json:"departs_at"`
}

const selectRun = `
	SELECT r.id, r.kind, t.name, t.number, r.class, r.provider, to_char(r.origin_date, 'YYYY-MM-DD'),
	       CASE WHEN r.charted_at IS NOT NULL THEN 'charted'
	            WHEN clock_timestamp() >= r.closes_at THEN 'closed'
	            WHEN clock_timestamp() >= r.opens_at AND r.has_berths THEN 'open'
	            ELSE 'scheduled' END,
	       r.opens_at, r.closes_at, r.chart_at,
	       (SELECT json_agg(json_build_object('position', s.position, 'code', s.code, 'name', c.name,
	                                          'distance_km', s.distance_km,
	                                          'arrives_at', d.midnight + make_interval(mins => s.arrives_min),
	                                          'departs_at', d.midnight + make_interval(mins => s.departs_min)) ORDER BY s.position)
	        FROM stations s JOIN cities c USING (code) WHERE s.train_id = r.train_id),
	       (SELECT json_agg(json_build_object('run_id', o.id, 'class', o.class) ORDER BY o.class) FROM runs o
	        WHERE r.timetabled AND o.timetabled AND o.train_id = r.train_id AND o.origin_date = r.origin_date AND o.provider = r.provider)
	FROM runs r JOIN trains t ON t.id = r.train_id
	CROSS JOIN LATERAL (SELECT r.origin_date::timestamp AT TIME ZONE 'Asia/Kolkata' AS midnight) d `

func scanRun(row pgx.CollectableRow) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.Kind, &r.Train, &r.Number, &r.Class, &r.Provider, &r.OriginDate, &r.Status, &r.OpensAt, &r.ClosesAt, &r.ChartAt, &r.Stations, &r.Classes)
	return r, err
}

func (s *Store) GetRun(ctx context.Context, id uuid.UUID) (Run, error) {
	rows, err := s.db.Query(ctx, selectRun+`WHERE r.id = $1`, id)
	if err != nil {
		return Run{}, fmt.Errorf("read run: %w", err)
	}
	run, err := pgx.CollectExactlyOneRow(rows, scanRun)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("read run: %w", err)
	}
	return run, nil
}

// Availability is advice, not a promise: it is read without the run lock.
type Availability struct {
	FreeBerths int   `json:"free_berths"`
	FarePaise  int64 `json:"fare_paise"` // for one passenger

	WaitlistAhead     int   `json:"waitlist_ahead"` // parties waiting now, for any journey
	WaitlistPlaces    int   `json:"waitlist_places"`
	WaitlistDeduction int64 `json:"waitlist_deduction_paise"` // for one passenger
}

func (s *Store) Availability(ctx context.Context, runID uuid.UUID, from, to int) (Availability, error) {
	if from < 0 || to <= from {
		return Availability{}, fmt.Errorf("%w: the journey must end after it starts", ErrInvalid)
	}
	var a Availability
	var class Class
	var km *int
	err := s.db.QueryRow(ctx, `
		SELECT r.class,
		       (SELECT b.distance_km - a.distance_km FROM stations a JOIN stations b USING (train_id)
		        WHERE a.train_id = r.train_id AND a.position = $2 AND b.position = $3),
		       (SELECT count(*) FROM berths b WHERE b.run_id = r.id AND NOT EXISTS (
		            SELECT 1 FROM allocations a WHERE a.berth_id = b.id AND a.active AND a.legs && int4range($2, $3))),
		       w.parties, greatest(r.waitlist_limit - w.parties, 0)
		FROM runs r, (SELECT count(*) AS parties FROM bookings WHERE run_id = $1 AND status IN ('wl_offered', 'waitlisted')) w
		WHERE r.id = $1`, runID, from, to).Scan(&class, &km, &a.FreeBerths, &a.WaitlistAhead, &a.WaitlistPlaces)
	if errors.Is(err, pgx.ErrNoRows) {
		return Availability{}, ErrNotFound
	}
	if err != nil {
		return Availability{}, fmt.Errorf("read availability: %w", err)
	}
	if km == nil {
		return Availability{}, fmt.Errorf("%w: the journey leaves the route", ErrInvalid)
	}
	a.FarePaise = s.rules.Tariffs[class].Fare(*km, 1)
	a.WaitlistDeduction = s.rules.WaitlistDeduction
	return a, nil
}

// Snapshot is the public berth grid. It never says who holds a berth.
type Snapshot struct {
	Revision int64           `json:"revision"`
	Berths   json.RawMessage `json:"berths"`
}

// Snapshot reads the grid and its revision in one statement, so they agree.
func (s *Store) Snapshot(ctx context.Context, runID uuid.UUID) (Snapshot, error) {
	var snap Snapshot
	err := s.db.QueryRow(ctx, `
		SELECT r.revision, (
			SELECT json_agg(json_build_object('berth', b.coach || '-' || b.number, 'kind', b.kind,
			                                  'taken', coalesce(a.taken, '[]')) ORDER BY b.coach, b.number)
			FROM berths b LEFT JOIN (
				SELECT a.berth_id, json_agg(json_build_object('from', lower(a.legs), 'to', upper(a.legs),
				                                              'status', k.status) ORDER BY lower(a.legs)) AS taken
				FROM allocations a JOIN bookings k ON k.id = a.booking_id
				WHERE a.run_id = $1 AND a.active GROUP BY a.berth_id
			) a ON a.berth_id = b.id
			WHERE b.run_id = r.id)
		FROM runs r WHERE r.id = $1`, runID).Scan(&snap.Revision, &snap.Berths)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, fmt.Errorf("read snapshot: %w", err)
	}
	return snap, nil
}

// List returns a user's most recent bookings, newest first.
func (s *Store) List(ctx context.Context, userID uuid.UUID) ([]Booking, error) {
	rows, err := s.db.Query(ctx, selectBooking+`WHERE k.user_id = $1 ORDER BY k.created_at DESC, k.id LIMIT 50`, userID)
	if err != nil {
		return nil, fmt.Errorf("list bookings: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Booking, error) { return scanBooking(row) })
}

// AllOf returns the IDs of every booking of a user, newest first.
func (s *Store) AllOf(ctx context.Context, userID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM bookings WHERE user_id = $1 ORDER BY created_at DESC, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list all bookings: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// ByPNR finds a user's own ticket.
func (s *Store) ByPNR(ctx context.Context, pnr string, userID uuid.UUID) (Booking, error) {
	return scanBooking(s.db.QueryRow(ctx, selectBooking+`WHERE k.pnr = $1 AND k.user_id = $2`, pnr, userID))
}

// Repeat returns the booking an earlier request with the same key made, or
// ErrNotFound. It takes no lock and does not need the caller to be admitted.
func (s *Store) Repeat(ctx context.Context, req HoldRequest) (Booking, error) {
	hash, err := req.hash()
	if err != nil {
		return Booking{}, fmt.Errorf("hash request: %w", err)
	}
	var firstHash []byte
	b, err := scanBooking(s.db.QueryRow(ctx, `SELECT `+bookingColumns+`, k.request_hash FROM bookings k
		WHERE k.run_id = $1 AND k.user_id = $2 AND k.idempotency_key = $3`, req.RunID, req.UserID, req.IdempotencyKey), &firstHash)
	if err != nil {
		return Booking{}, err
	}
	if !bytes.Equal(firstHash, hash) {
		return Booking{}, ErrKeyReused
	}
	return b, nil
}
