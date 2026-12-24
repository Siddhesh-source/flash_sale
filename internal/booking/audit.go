package booking

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Audit is an independent check of a run. Every count must always be zero.
type Audit struct {
	DoubleSold    int // pairs of live bookings that share a berth on some leg
	WithoutBerths int // live bookings without exactly one berth per passenger
	Unpaid        int // tickets and waitlist places without a payment
	Overlooked    int // parties left waiting although they would fit
	Unfinished    int // bookings a finished chart should have ended
}

// Audit counts from live bookings and their allocations, ignoring the active
// flag. A ticket whose berth was wrongly freed and sold again still shows up.
func (s *Store) Audit(ctx context.Context, runID uuid.UUID) (Audit, error) {
	return audit(ctx, s.db, runID)
}

// audit also accepts a transaction, so a test can check damage it rolls back.
func audit(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, runID uuid.UUID) (Audit, error) {
	var a Audit
	err := db.QueryRow(ctx, `
		WITH live AS (
			SELECT id, party_size FROM bookings WHERE run_id = $1 AND status IN ('held', 'booked')
		), seats AS (
			SELECT a.id, a.booking_id, a.berth_id, a.legs, a.active
			FROM allocations a JOIN live ON live.id = a.booking_id
		)
		SELECT (SELECT count(*) FROM seats x JOIN seats y
		          ON x.berth_id = y.berth_id AND x.booking_id < y.booking_id AND x.legs && y.legs),
		       (SELECT count(*) FROM live
		         WHERE party_size <> (SELECT count(DISTINCT berth_id) FROM seats WHERE booking_id = live.id AND active)),
		       (SELECT count(*) FROM bookings k WHERE k.run_id = $1 AND k.status IN ('booked', 'waitlisted') AND NOT EXISTS (
		            SELECT 1 FROM payments p WHERE p.booking_id = k.id AND p.disposition = 'ticket')),
		       (SELECT count(*) FROM bookings k WHERE k.run_id = $1 AND k.status = 'waitlisted' AND k.party_size <= (
		            SELECT count(*) FROM berths b WHERE b.run_id = $1 AND NOT EXISTS (
		                SELECT 1 FROM seats WHERE seats.berth_id = b.id AND seats.legs && k.legs))),
		       (SELECT count(*) FROM bookings k JOIN runs r ON r.id = k.run_id
		         WHERE r.id = $1 AND r.charted_at IS NOT NULL AND k.status IN ('held', 'wl_offered', 'waitlisted'))`,
		runID).Scan(&a.DoubleSold, &a.WithoutBerths, &a.Unpaid, &a.Overlooked, &a.Unfinished)
	if err != nil {
		return Audit{}, fmt.Errorf("audit run: %w", err)
	}
	return a, nil
}
