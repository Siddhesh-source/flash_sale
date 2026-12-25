package booking

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Release gives up a user's own unpaid hold or waitlist offer. If the booking is in any other state it
// changes nothing and returns the booking as it is.
func (s *Store) Release(ctx context.Context, id, userID uuid.UUID) (Booking, error) {
	b, err := s.Get(ctx, id, userID)
	if err != nil {
		return Booking{}, err
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error { return s.release(ctx, tx, b.RunID, id) })
	if err != nil {
		return Booking{}, err
	}
	return s.Get(ctx, id, userID)
}

func (s *Store) release(ctx context.Context, tx pgx.Tx, runID, id uuid.UUID) error {
	return changeIn(ctx, tx, runID, &pgx.Batch{}, func(tx pgx.Tx, _ lockedRun, writes *pgx.Batch) ([]Change, error) {
		return endBookings(ctx, tx, writes, Released, `WHERE k.id = $1 AND k.status IN ('held', 'wl_offered')`, id)
	})
}

// ExpireDue ends every hold and waitlist offer whose deadline has passed and returns how many it
// ended. Any number of replicas may call it: the run lock and the status check
// let each hold expire once. A failure on one run does not stop the others.
func (s *Store) ExpireDue(ctx context.Context) (int, error) {
	rows, err := s.db.Query(ctx, `SELECT DISTINCT run_id FROM bookings
		WHERE status IN ('held', 'wl_offered') AND hold_expires_at <= clock_timestamp()
		AND NOT EXISTS (SELECT 1 FROM rushes x WHERE x.run_id = bookings.run_id AND x.pause_expiry)`)
	if err != nil {
		return 0, fmt.Errorf("find expired holds: %w", err)
	}
	runs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("find expired holds: %w", err)
	}

	return s.eachRun(ctx, runs, "expire", func(tx pgx.Tx, runID uuid.UUID) (int, error) {
		var changes []Change
		err := changeIn(ctx, tx, runID, &pgx.Batch{}, func(tx pgx.Tx, run lockedRun, writes *pgx.Batch) ([]Change, error) {
			var err error
			changes, err = endBookings(ctx, tx, writes, Expired,
				`WHERE k.run_id = $1 AND k.status IN ('held', 'wl_offered') AND k.hold_expires_at <= $2`, runID, run.now)
			return changes, err
		})
		return len(changes), err
	})
}

const (
	runsAtOnce  = 4
	runPatience = "5s" // for the lock of one run; the job comes back to it
)

// eachRun does a job on every run, each in its own transaction, and adds up the
// counts. It does a few at once and gives up on a run that stays locked, so one
// slow run does not hold up hundreds of others.
func (s *Store) eachRun(ctx context.Context, runs []uuid.UUID, job string, do func(pgx.Tx, uuid.UUID) (int, error)) (int, error) {
	counts, failures := make([]int, len(runs)), make([]error, len(runs))
	var wg sync.WaitGroup
	slots := make(chan struct{}, runsAtOnce)
	for i, id := range runs {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '`+runPatience+`'`); err != nil {
					return err
				}
				var err error
				counts[i], err = do(tx, id)
				return err
			})
			if err != nil {
				counts[i], failures[i] = 0, fmt.Errorf("%s run %s: %w", job, id, err)
			}
		})
	}
	wg.Wait()
	total := 0
	for _, n := range counts {
		total += n
	}
	return total, errors.Join(failures...)
}

// endBookings queues the matching bookings to move to an ended status and free their
// berths. The caller holds the run lock, so nothing changes in between.
func endBookings(ctx context.Context, tx pgx.Tx, writes *pgx.Batch, to Status, where string, args ...any) ([]Change, error) {
	rows, err := tx.Query(ctx, selectBooking+where+` ORDER BY k.created_at, k.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("find bookings to end: %w", err)
	}
	bookings, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Booking, error) { return scanBooking(row) })
	if err != nil {
		return nil, err
	}
	if len(bookings) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(bookings))
	changes := make([]Change, len(bookings))
	for i, b := range bookings {
		ids[i] = b.ID
		changes[i] = changeFor(b, to)
	}
	writes.Queue(`UPDATE allocations SET active = false WHERE booking_id = ANY ($1) AND active`, ids)
	writes.Queue(`UPDATE bookings SET status = $2, updated_at = now() WHERE id = ANY ($1)`, ids, string(to))
	return changes, nil
}
