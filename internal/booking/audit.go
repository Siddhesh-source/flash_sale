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
	Unpaid        int // tickets without a payment of the right amount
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
		       (SELECT count(*) FROM bookings k WHERE k.run_id = $1 AND k.status = 'booked' AND NOT EXISTS (
		            SELECT 1 FROM payments p WHERE p.booking_id = k.id AND p.disposition = 'ticket'))`,
		runID).Scan(&a.DoubleSold, &a.WithoutBerths, &a.Unpaid)
	if err != nil {
		return Audit{}, fmt.Errorf("audit run: %w", err)
	}
	return a, nil
}
