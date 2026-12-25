package booking

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// waiting is a paid party on the waitlist.
type waiting struct {
	Booking
	ids        []uuid.UUID // of the passengers
	passengers []Passenger
}

// promote gives free berths to waiting parties in number order. One that does
// not fit completely is skipped, so it does not block those behind it. One pass
// is enough, because each promotion only takes berths away.
//
// Berths are read from the tables, so anything that freed one must have been
// written already.
func promote(ctx context.Context, tx pgx.Tx, run lockedRun, writes *pgx.Batch) ([]Change, error) {
	rows, err := tx.Query(ctx, `SELECT `+bookingColumns+`,
			ARRAY(SELECT p.id FROM passengers p WHERE p.booking_id = k.id ORDER BY p.id),
			(SELECT json_agg(json_build_object('age', p.age, 'gender', p.gender, 'needs_lower', p.needs_lower, 'wish', p.wish) ORDER BY p.id)
			 FROM passengers p WHERE p.booking_id = k.id)
		FROM bookings k WHERE k.run_id = $1 AND k.status = 'waitlisted' ORDER BY k.wl_number`, run.id)
	if err != nil {
		return nil, fmt.Errorf("read waitlist: %w", err)
	}
	parties, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (waiting, error) {
		var w waiting
		var err error
		w.Booking, err = scanBooking(row, &w.ids, &w.passengers)
		return w, err
	})
	if err != nil || len(parties) == 0 {
		return nil, err
	}
	rows, err = tx.Query(ctx, selectBerths, run.id)
	if err != nil {
		return nil, fmt.Errorf("read berths: %w", err)
	}
	berths, err := collectBerths(rows)
	if err != nil {
		return nil, fmt.Errorf("read berths: %w", err)
	}

	var changes []Change
	for _, w := range parties {
		chosen := chooseBerths(berths, w.From, w.To, run.legCount, partyOf(w.passengers))
		if chosen == nil {
			continue
		}
		w.Berths = labels(chosen)
		var reasons []string
		w.Seating, reasons = explain(berths, w.From, w.To, w.passengers, chosen, false)
		writes.Queue(`UPDATE bookings SET seating = $2 WHERE id = $1`, w.ID, w.Seating)
		for i, c := range chosen {
			for j := range berths {
				if berths[j].id == c.id {
					berths[j].taken |= legMask(w.From, w.To)
				}
			}
			writes.Queue(insertAllocation, run.id, w.ID, w.ids[i], c.id, w.From, w.To)
			writes.Queue(`UPDATE passengers SET reason = $2 WHERE id = $1`, w.ids[i], reasons[i])
		}
		booked, err := bookNow(writes, w.Booking)
		if err != nil {
			return nil, err
		}
		notify(writes, "promoted", w.ID)
		changes = append(changes, booked...)
	}
	return changes, nil
}

// joinWaitlist queues the move from a paid offer to the waitlist. The number
// is one more than any given before on this run, also to parties who left.
func joinWaitlist(ctx context.Context, tx pgx.Tx, writes *pgx.Batch, b Booking) ([]Change, error) {
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(wl_number), 0) + 1 FROM bookings WHERE run_id = $1`,
		b.RunID).Scan(&b.WaitlistNumber); err != nil {
		return nil, fmt.Errorf("next waitlist number: %w", err)
	}
	writes.Queue(`UPDATE bookings SET status = 'waitlisted', wl_number = $2, updated_at = now() WHERE id = $1`, b.ID, b.WaitlistNumber)
	return []Change{changeFor(b, Waitlisted)}, nil
}

// Quote is what cancelling a booking would do right now.
type Quote struct {
	Status         Status `json:"status"`
	RefundPaise    int64  `json:"refund_paise"`
	DeductionPaise int64  `json:"deduction_paise"`
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// quote prices a cancellation. A confirmed ticket has no refund; a waitlisted
// one returns what was paid, minus a charge per passenger.
func (s *Store) quote(ctx context.Context, db querier, id uuid.UUID) (Quote, error) {
	var q Quote
	var paid, party int64
	err := db.QueryRow(ctx, `SELECT k.status, k.party_size, p.amount_paise
		FROM bookings k JOIN payments p ON p.booking_id = k.id AND p.disposition = 'ticket'
		WHERE k.id = $1 AND k.status IN ('booked', 'waitlisted')`, id).Scan(&q.Status, &party, &paid)
	if errors.Is(err, pgx.ErrNoRows) {
		return Quote{}, ErrBookingChanged
	}
	if err != nil {
		return Quote{}, fmt.Errorf("quote cancellation: %w", err)
	}
	q.DeductionPaise = paid
	if q.Status == Waitlisted {
		q.DeductionPaise = min(paid, s.rules.WaitlistDeduction*party)
	}
	q.RefundPaise = paid - q.DeductionPaise
	return q, nil
}

// CancellationQuote tells a user what cancelling their own ticket would return.
func (s *Store) CancellationQuote(ctx context.Context, id, userID uuid.UUID) (Quote, error) {
	if _, err := s.Get(ctx, id, userID); err != nil {
		return Quote{}, err
	}
	return s.quote(ctx, s.db, id)
}

// Cancel ends a paid booking on the terms the passenger saw. If the terms are
// no longer true, perhaps because the party was promoted a moment ago, nothing
// is cancelled and it returns ErrBookingChanged. Cancelling twice is harmless.
func (s *Store) Cancel(ctx context.Context, id, userID uuid.UUID, seen Quote) (Booking, error) {
	b, err := s.Get(ctx, id, userID)
	if err != nil {
		return Booking{}, err
	}
	err = s.change(ctx, b.RunID, func(tx pgx.Tx, run lockedRun, writes *pgx.Batch) ([]Change, error) {
		b, err := scanBooking(tx.QueryRow(ctx, selectBooking+`WHERE k.id = $1`, id))
		if err != nil || b.Status == Cancelled {
			return nil, err
		}
		if run.charted {
			return nil, ErrCharted
		}
		now, err := s.quote(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if now != seen {
			return nil, ErrBookingChanged
		}
		if now.RefundPaise > 0 {
			s.refundWaitlisted(writes, id)
		}
		return endBookings(ctx, tx, writes, Cancelled, `WHERE k.id = $1`, id)
	})
	if err != nil {
		return Booking{}, err
	}
	return s.Get(ctx, id, userID)
}

// refundWaitlisted returns what waitlist places were bought with, minus the
// charge per passenger, unless the charge is all of it.
func (s *Store) refundWaitlisted(writes *pgx.Batch, ids ...uuid.UUID) {
	writes.Queue(`INSERT INTO refunds (payment_id, payment_paise, amount_paise)
		SELECT p.id, p.amount_paise, p.amount_paise - $2 * k.party_size
		FROM payments p JOIN bookings k ON k.id = p.booking_id
		WHERE k.id = ANY ($1) AND p.disposition = 'ticket' AND p.amount_paise > $2 * k.party_size`,
		ids, s.rules.WaitlistDeduction)
}

// ChartDue prepares the chart of every run whose time has come and returns how
// many it charted. Replicas may call it together.
func (s *Store) ChartDue(ctx context.Context) (int, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM runs WHERE charted_at IS NULL AND chart_at <= clock_timestamp() ORDER BY chart_at`)
	if err != nil {
		return 0, fmt.Errorf("find runs to chart: %w", err)
	}
	runs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("find runs to chart: %w", err)
	}
	return s.eachRun(ctx, runs, "chart", func(tx pgx.Tx, id uuid.UUID) (int, error) {
		changed, err := s.chart(ctx, tx, id)
		if err != nil || !changed {
			return 0, err
		}
		return 1, nil
	})
}

// chart closes a run for good, in one transaction: unpaid bookings end, freed
// berths go to the waitlist one last time, and the rest get their refund. If
// it is interrupted, nothing has happened and it runs again.
func (s *Store) chart(ctx context.Context, tx pgx.Tx, runID uuid.UUID) (bool, error) {
	due := false
	err := changeIn(ctx, tx, runID, &pgx.Batch{}, func(tx pgx.Tx, run lockedRun, writes *pgx.Batch) ([]Change, error) {
		if due = !run.charted && !run.now.Before(run.chartAt); !due {
			return nil, nil
		}
		writes.Queue(`UPDATE runs SET charted_at = $2 WHERE id = $1`, runID, run.now)
		return endBookings(ctx, tx, writes, Expired, `WHERE k.run_id = $1 AND k.status IN ('held', 'wl_offered')`, runID)
	})
	if err != nil || !due {
		return false, err
	}
	// Promotion has run by now, so whoever still waits did not get a berth.
	err = changeIn(ctx, tx, runID, &pgx.Batch{}, func(tx pgx.Tx, _ lockedRun, writes *pgx.Batch) ([]Change, error) {
		changes, err := endBookings(ctx, tx, writes, ChartCancelled, `WHERE k.run_id = $1 AND k.status = 'waitlisted'`, runID)
		if err != nil || len(changes) == 0 {
			return nil, err
		}
		ids := make([]uuid.UUID, len(changes))
		for i, c := range changes {
			ids[i] = c.BookingID
		}
		s.refundWaitlisted(writes, ids...)
		notify(writes, "not_confirmed", ids...)
		return changes, nil
	})
	return err == nil, err
}
