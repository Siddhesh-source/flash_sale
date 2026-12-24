package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// DemoTrain is the fictional train every run uses.
var DemoTrain = uuid.MustParse("7a7ca100-0000-4000-8000-000000000001")

// demoRoute uses real cities; the train and its distances are made up.
var demoRoute = []struct {
	code, name string
	km         int
}{
	{"BCT", "Mumbai Central", 0},
	{"ST", "Surat", 260},
	{"BRC", "Vadodara", 390},
	{"RTM", "Ratlam", 650},
	{"KOTA", "Kota", 920},
	{"MTJ", "Mathura", 1240},
	{"NDLS", "New Delhi", 1380},
}

// berthKinds is one bay: two facing stacks of three, then the side pair.
var berthKinds = []string{"LB", "MB", "UB", "LB", "MB", "UB", "SL", "SU"}

const berthsPerCoach = 72

// NewRun describes a run to create on the demo train.
type NewRun struct {
	Kind       Kind // empty means Visitor
	OriginDate time.Time
	Class      Class
	Provider   string // "razorpay" or "fakepay"
	Coaches    int
	OpensAt    time.Time
	ChartAt    time.Time
}

// CreateRun adds a run with its berths, and the demo train if it is missing.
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

// EnsureDemoRuns keeps one run per class that is open and still has room for a
// party on the whole route, so a visitor always finds one. Replicas may call it together; the advisory lock lets one act at a time.
func (s *Store) EnsureDemoRuns(ctx context.Context, provider string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('demo runs'))`); err != nil {
			return fmt.Errorf("lock demo runs: %w", err)
		}
		for _, class := range []Class{ThreeAC, Sleeper} {
			var now time.Time
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT clock_timestamp(), EXISTS (SELECT 1 FROM runs
				WHERE class = $1 AND provider = $2 AND kind = 'visitor' AND charted_at IS NULL AND opens_at <= clock_timestamp()
				AND closes_at > clock_timestamp() AND $3 <= (SELECT count(*) FROM berths b WHERE b.run_id = runs.id
					AND NOT EXISTS (SELECT 1 FROM allocations a WHERE a.berth_id = b.id AND a.active)))`, string(class), provider, s.rules.MaxParty).Scan(&now, &exists); err != nil {
				return fmt.Errorf("find demo run: %w", err)
			}
			if exists {
				continue
			}
			departs := now.Add(32 * time.Hour)
			if _, err := s.createRun(ctx, tx, NewRun{
				OriginDate: departs.In(IST), Class: class, Provider: provider, Coaches: 1, OpensAt: now, ChartAt: departs.Add(-8 * time.Hour),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) createRun(ctx context.Context, tx pgx.Tx, r NewRun) (uuid.UUID, error) {
	if r.Coaches < 1 {
		return uuid.Nil, fmt.Errorf("create run: need at least one coach")
	}
	if r.Kind == "" {
		r.Kind = Visitor
	}
	prefix := "B"
	if r.Class == Sleeper {
		prefix = "S"
	}
	id := uuid.New()
	closesAt := r.ChartAt.Add(-s.rules.PayWindow - s.rules.SettleGrace)

	err := func() error {
		if _, err := tx.Exec(ctx, `INSERT INTO trains (id, name) VALUES ($1, 'Demo Express') ON CONFLICT DO NOTHING`, DemoTrain); err != nil {
			return err
		}
		for i, st := range demoRoute {
			if _, err := tx.Exec(ctx, `INSERT INTO stations (train_id, position, code, name, distance_km)
				VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`, DemoTrain, i, st.code, st.name, st.km); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO runs (id, train_id, origin_date, class, leg_count, opens_at, closes_at, chart_at, provider, waitlist_limit, kind)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			id, DemoTrain, r.OriginDate, string(r.Class), len(demoRoute)-1, r.OpensAt, closesAt, r.ChartAt, r.Provider, r.Coaches*s.rules.WaitlistPerCoach, string(r.Kind)); err != nil {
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
