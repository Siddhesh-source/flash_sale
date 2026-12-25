package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// berthKinds is one bay: two facing stacks of three, then the side pair.
var berthKinds = []string{"LB", "MB", "UB", "LB", "MB", "UB", "SL", "SU"}

const berthsPerCoach = 72

// NewRun describes a run to create.
type NewRun struct {
	Train      uuid.UUID // one from the timetable; empty means DemoTrain
	Kind       Kind      // empty means Visitor
	OriginDate time.Time
	Class      Class
	Provider   string // "razorpay" or "fakepay"
	Coaches    int
	OpensAt    time.Time
	ChartAt    time.Time
}

// CreateRun adds a run with its berths, and its train if that is missing.
// New holds stop early enough that every hold ends before the chart.
func (s *Store) CreateRun(ctx context.Context, r NewRun) (uuid.UUID, error) {
	var id uuid.UUID
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		id, err = s.createRun(ctx, tx, r)
		return err
	})
	if err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

func (s *Store) createRun(ctx context.Context, tx pgx.Tx, r NewRun) (uuid.UUID, error) {
	if r.Coaches < 1 {
		return uuid.Nil, fmt.Errorf("create run: need at least one coach")
	}
	if r.Kind == "" {
		r.Kind = Visitor
	}
	if r.Train == uuid.Nil {
		r.Train = DemoTrain
	}
	t, ok := trainByID(r.Train)
	if !ok {
		return uuid.Nil, fmt.Errorf("create run: train %s is not in the timetable", r.Train)
	}
	prefix := "B"
	if r.Class == Sleeper {
		prefix = "S"
	}
	id := uuid.New()
	closesAt := r.ChartAt.Add(-s.rules.PayWindow - s.rules.SettleGrace)

	err := func() error {
		if _, err := tx.Exec(ctx, `INSERT INTO trains (id, number, name) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, t.id, t.number, t.name); err != nil {
			return err
		}
		for i, st := range t.stops {
			if _, err := tx.Exec(ctx, `INSERT INTO stations (train_id, position, code, name, distance_km, arrives_min, departs_min)
				VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING`, t.id, i, st.code, st.name, st.km, st.arrives, st.departs); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO runs (id, train_id, origin_date, class, leg_count, opens_at, closes_at, chart_at, provider, waitlist_limit, kind)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			id, t.id, r.OriginDate, string(r.Class), len(t.stops)-1, r.OpensAt, closesAt, r.ChartAt, r.Provider, r.Coaches*s.rules.WaitlistPerCoach, string(r.Kind)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO berths (run_id, coach, number, bay, kind)
			SELECT $1, $2 || c, n, (n - 1) / 8 + 1, ($3::text[])[(n - 1) % 8 + 1]
			FROM generate_series(1, $4::int) c, generate_series(1, $5::int) n`,
			id, prefix, berthKinds, r.Coaches, berthsPerCoach)
		return err
	}()
	if err != nil {
		return uuid.Nil, fmt.Errorf("create run: %w", err)
	}
	return id, nil
}
