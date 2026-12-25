package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Place is a city that trains stop at.
type Place struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Places lists every city with a train, by name.
func (s *Store) Places(ctx context.Context) ([]Place, error) {
	rows, err := s.db.Query(ctx, `SELECT code, name FROM cities WHERE EXISTS (SELECT 1 FROM stations s WHERE s.code = cities.code) ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list cities: %w", err)
	}
	places, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Place])
	if err != nil {
		return nil, fmt.Errorf("list cities: %w", err)
	}
	return places, nil
}

// Departure is a run that carries people from one city to another. From and
// To are its positions for them.
type Departure struct {
	RunID      uuid.UUID
	Class      Class
	Number     string
	Train      string
	OriginDate string
	From, To   int
	DepartsAt  time.Time
	ArrivesAt  time.Time
	OpensAt    time.Time
}

// Departures finds the timetabled runs that leave one city on a date, Indian
// time, and stop at another later on. They are paid through the given provider,
// and are on sale or will be. They come in order of departure, and the classes
// of one train come together.
//
// A train may have left its origin days before it gets here, so the date of a
// departure is not the date of its run.
func (s *Store) Departures(ctx context.Context, provider, from, to string, date time.Time) ([]Departure, error) {
	rows, err := s.db.Query(ctx, `
		SELECT r.id, r.class, t.number, t.name, to_char(r.origin_date, 'YYYY-MM-DD'), a.position, b.position,
		       d.midnight + make_interval(mins => a.departs_min) AS departs, d.midnight + make_interval(mins => b.arrives_min), r.opens_at
		FROM stations a
		JOIN stations b ON b.train_id = a.train_id AND b.code = $2 AND b.position > a.position
		JOIN trains t ON t.id = a.train_id
		JOIN runs r ON r.train_id = a.train_id AND r.origin_date = $4::date - a.departs_min / 1440
		CROSS JOIN LATERAL (SELECT r.origin_date::timestamp AT TIME ZONE 'Asia/Kolkata' AS midnight) d
		WHERE a.code = $1 AND r.timetabled AND r.provider = $3 AND r.charted_at IS NULL AND r.closes_at > clock_timestamp()
		ORDER BY departs, t.number, r.class`, from, to, provider, date)
	if err != nil {
		return nil, fmt.Errorf("find departures: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Departure])
	if err != nil {
		return nil, fmt.Errorf("find departures: %w", err)
	}
	return found, nil
}
