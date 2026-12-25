package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Place is a station that some train stops at.
type Place struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Places lists every station once, by name.
func (s *Store) Places(ctx context.Context) ([]Place, error) {
	rows, err := s.db.Query(ctx, `SELECT code, min(name) AS name FROM stations GROUP BY code ORDER BY name, code`)
	if err != nil {
		return nil, fmt.Errorf("list stations: %w", err)
	}
	places, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Place])
	if err != nil {
		return nil, fmt.Errorf("list stations: %w", err)
	}
	return places, nil
}

// Departure is a run that carries people from one station to another. From and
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

// Departures finds the visitor runs on sale, or about to be, that stop at both
// stations in this order and are paid through the given provider. They come in order of departure, and runs of one
// train on one date come together.
func (s *Store) Departures(ctx context.Context, provider, from, to string) ([]Departure, error) {
	rows, err := s.db.Query(ctx, `
		SELECT r.id, r.class, t.number, t.name, to_char(r.origin_date, 'YYYY-MM-DD'), a.position, b.position,
		       d.midnight + make_interval(mins => a.departs_min) AS departs, d.midnight + make_interval(mins => b.arrives_min), r.opens_at
		FROM runs r
		JOIN trains t ON t.id = r.train_id
		JOIN stations a ON a.train_id = r.train_id AND a.code = $1
		JOIN stations b ON b.train_id = r.train_id AND b.code = $2 AND b.position > a.position
		CROSS JOIN LATERAL (SELECT r.origin_date::timestamp AT TIME ZONE 'Asia/Kolkata' AS midnight) d
		WHERE r.kind = 'visitor' AND r.provider = $3 AND r.charted_at IS NULL AND r.closes_at > clock_timestamp()
		ORDER BY departs, t.number, r.class, r.opens_at, r.id LIMIT 100`, from, to, provider)
	if err != nil {
		return nil, fmt.Errorf("find departures: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Departure])
	if err != nil {
		return nil, fmt.Errorf("find departures: %w", err)
	}
	return found, nil
}
