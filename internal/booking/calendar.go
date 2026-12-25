package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	daysAhead       = 3  // a date opens this many days before its trains leave
	coachesPerRun   = 2  // of each class
	featuredEvery   = 15 // minutes between featured openings
	berthsAddedLead = 30 * time.Minute
)

// opensAt is when a train's run in one class goes on sale: three days ahead,
// at 10:00 for AC and 11:00 for the rest. A real opening would then be worth
// watching for a few minutes a day, so every 15 minutes one run, the featured
// opening, gets a time of its own. Each date features different runs. It
// follows from the timetable alone, so every server gets the same answer.
func opensAt(nth int, class Class, date time.Time) time.Time {
	day := time.Date(date.Year(), date.Month(), date.Day()-daysAhead, 0, 0, 0, 0, IST)
	number := int(day.Unix() / 86400)
	featured := Sleeper
	if (nth+number)%2 == 0 {
		featured = ThreeAC
	}
	if slot := ((nth-37*number)%100 + 100) % 100; class == featured && slot < 24*60/featuredEvery {
		return day.Add(time.Duration(slot*featuredEvery) * time.Minute)
	}
	if class == ThreeAC {
		return day.Add(10 * time.Hour)
	}
	return day.Add(11 * time.Hour)
}

// leaves is when the train starts on a date.
func (t train) leaves(date time.Time) time.Time {
	return time.Date(date.Year(), date.Month(), date.Day(), 0, t.stops[0].departs, 0, 0, IST)
}

// KeepOnSale loads the timetable, adds the runs of every date up to the one
// that opens tomorrow, and gives berths to those that open soon. It is cheap
// when there is nothing to do. Replicas may call it together; the lock lets
// one act at a time, and the schema allows one run for a train, date and class.
func (s *Store) KeepOnSale(ctx context.Context, provider string) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('runs on sale'))`); err != nil {
			return err
		}
		var now time.Time
		var last *time.Time
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp(), max(origin_date) FROM runs WHERE timetabled AND provider = $1`,
			provider).Scan(&now, &last); err != nil {
			return err
		}
		today, loaded := now.In(IST), false
		for ahead := 0; ahead <= daysAhead+1; ahead++ {
			date := today.AddDate(0, 0, ahead)
			if last != nil && date.Format(time.DateOnly) <= last.Format(time.DateOnly) {
				continue
			}
			if !loaded {
				if err := loadTimetable(ctx, tx); err != nil {
					return err
				}
				loaded = true
			}
			if err := s.addDate(ctx, tx, date, now, provider); err != nil {
				return err
			}
		}
		return s.addBerths(ctx, tx, now.Add(berthsAddedLead))
	})
	if err != nil {
		return fmt.Errorf("keep runs on sale: %w", err)
	}
	return nil
}

// loadTimetable adds what the database does not have yet. It never changes a
// train that exists.
func loadTimetable(ctx context.Context, tx pgx.Tx) error {
	b := &pgx.Batch{}
	for _, c := range timetable.cities {
		b.Queue(`INSERT INTO cities (code, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, c.Code, c.Name)
	}
	for _, t := range timetable.trains {
		b.Queue(`INSERT INTO trains (id, number, name) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, t.id, t.number, t.name)
		for i, st := range t.stops {
			b.Queue(`INSERT INTO stations (train_id, position, code, distance_km, arrives_min, departs_min)
				VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`, t.id, i, st.code, st.km, st.arrives, st.departs)
		}
	}
	return tx.SendBatch(ctx, b).Close()
}

// addDate adds the runs of one date, without berths. Runs that would already
// be closed are left out.
func (s *Store) addDate(ctx context.Context, tx pgx.Tx, date, now time.Time, provider string) error {
	b := &pgx.Batch{}
	for nth, t := range timetable.trains {
		chart := ChartAt(t.leaves(date))
		for _, class := range []Class{ThreeAC, Sleeper} {
			r := NewRun{Train: t.id, Kind: Visitor, OriginDate: date, Class: class, Provider: provider, Coaches: coachesPerRun,
				OpensAt: opensAt(nth, class, date), ChartAt: chart}
			if s.closesAt(r).After(now) {
				s.queueRun(b, uuid.New(), r, true)
			}
		}
	}
	return tx.SendBatch(ctx, b).Close()
}

// addBerths gives berths to the runs that open soon. Connections may have
// planned their queries while the table was small, and would go on reading all
// of it for every hold. ANALYZE makes them plan again.
func (s *Store) addBerths(ctx context.Context, tx pgx.Tx, openingBefore time.Time) error {
	added, err := tx.Exec(ctx, `
		WITH due AS (UPDATE runs SET has_berths = true WHERE timetabled AND NOT has_berths AND opens_at <= $1 RETURNING id, class)
		INSERT INTO berths (run_id, coach, number, bay, kind)
		SELECT id, CASE class WHEN 'SL' THEN 'S' ELSE 'B' END || c, n, (n - 1) / 8 + 1, ($2::text[])[(n - 1) % 8 + 1]
		FROM due, generate_series(1, $3::int) c, generate_series(1, $4::int) n`,
		openingBefore, berthKinds, coachesPerRun, berthsPerCoach)
	if err != nil || added.RowsAffected() == 0 {
		return err
	}
	_, err = tx.Exec(ctx, `ANALYZE berths, runs, stations`)
	return err
}
