package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// DemoTrain is the train that rushes and operator runs use.
var DemoTrain = uuid.MustParse("7a7ca100-0000-4000-8000-000000000001")

type train struct {
	id     uuid.UUID
	number string
	name   string
	stops  []stop
}

// stop has times in minutes after midnight, Indian time, on the day the train
// leaves its origin.
type stop struct {
	code, name       string
	km               int
	arrives, departs int
}

// timetable uses real cities. The trains, their times and distances are made up.
// A train's stops may not change once it has runs: bookings store positions.
var timetable = []train{
	{DemoTrain, "F101", "Demo Express", []stop{
		{"BCT", "Mumbai Central", 0, 1000, 1000},
		{"ST", "Surat", 260, 1210, 1215},
		{"BRC", "Vadodara", 390, 1320, 1328},
		{"RTM", "Ratlam", 650, 1540, 1550},
		{"KOTA", "Kota", 920, 1770, 1780},
		{"MTJ", "Mathura", 1240, 2030, 2033},
		{"NDLS", "New Delhi", 1380, 2150, 2150},
	}},
	{uuid.MustParse("7a7ca100-0000-4000-8000-000000000002"), "F212", "Copper Kite Express", []stop{
		{"BCT", "Mumbai Central", 0, 1380, 1380},
		{"ST", "Surat", 260, 1550, 1553},
		{"KOTA", "Kota", 920, 2010, 2015},
		{"NDLS", "New Delhi", 1380, 2340, 2340},
	}},
	{uuid.MustParse("7a7ca100-0000-4000-8000-000000000003"), "F318", "Monsoon Arrow", []stop{
		{"ST", "Surat", 0, 370, 370},
		{"BRC", "Vadodara", 130, 475, 480},
		{"RTM", "Ratlam", 390, 690, 700},
		{"KOTA", "Kota", 660, 920, 930},
		{"MTJ", "Mathura", 980, 1185, 1185},
	}},
	{uuid.MustParse("7a7ca100-0000-4000-8000-000000000004"), "F119", "Paper Boat Express", []stop{
		{"NDLS", "New Delhi", 0, 1065, 1065},
		{"MTJ", "Mathura", 140, 1180, 1183},
		{"KOTA", "Kota", 460, 1430, 1440},
		{"RTM", "Ratlam", 730, 1660, 1670},
		{"BRC", "Vadodara", 990, 1885, 1893},
		{"ST", "Surat", 1120, 2000, 2005},
		{"BCT", "Mumbai Central", 1380, 2225, 2225},
	}},
}

func trainByID(id uuid.UUID) (train, bool) {
	for _, t := range timetable {
		if t.id == id {
			return t, true
		}
	}
	return train{}, false
}

// leaves returns when the train leaves its origin on the date that day falls on.
func (t train) leaves(day time.Time) time.Time {
	d := day.In(IST)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, t.stops[0].departs, 0, 0, IST)
}

// demoNotice is how far ahead demo runs leave. A chart is prepared at most 17
// hours before, so a new run always has some hours of selling left.
const demoNotice = 20 * time.Hour

// EnsureDemoRuns keeps one run per train and class that is open and still has
// room for a party on the whole route. When a run fills up, the next date goes
// on sale and the full one stays, with its waitlist. Replicas may call it
// together; the advisory lock lets one act at a time.
func (s *Store) EnsureDemoRuns(ctx context.Context, provider string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('demo runs'))`); err != nil {
			return fmt.Errorf("lock demo runs: %w", err)
		}
		for _, t := range timetable {
			for _, class := range []Class{ThreeAC, Sleeper} {
				if err := s.ensureRun(ctx, tx, t, class, provider); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) ensureRun(ctx context.Context, tx pgx.Tx, t train, class Class, provider string) error {
	var now time.Time
	var last *time.Time // the latest date on sale
	var room bool
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp(), max(r.origin_date), coalesce(bool_or($4 <= (
			SELECT count(*) FROM berths b WHERE b.run_id = r.id
			AND NOT EXISTS (SELECT 1 FROM allocations a WHERE a.berth_id = b.id AND a.active))), false)
		FROM runs r WHERE r.train_id = $1 AND r.class = $2 AND r.provider = $3 AND r.kind = 'visitor'
		AND r.charted_at IS NULL AND r.opens_at <= clock_timestamp() AND r.closes_at > clock_timestamp()`,
		t.id, string(class), provider, s.rules.MaxParty).Scan(&now, &last, &room); err != nil {
		return fmt.Errorf("find demo run: %w", err)
	}
	if room {
		return nil
	}
	departs := t.leaves(now)
	for departs.Before(now.Add(demoNotice)) || (last != nil && departs.Format(time.DateOnly) <= last.Format(time.DateOnly)) {
		departs = departs.AddDate(0, 0, 1)
	}
	_, err := s.createRun(ctx, tx, NewRun{
		Train: t.id, OriginDate: departs, Class: class, Provider: provider, Coaches: 1, OpensAt: now, ChartAt: ChartAt(departs),
	})
	return err
}
