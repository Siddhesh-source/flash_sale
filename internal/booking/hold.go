package booking

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// HoldRequest asks for one berth per passenger on every leg from From to To.
type HoldRequest struct {
	RunID          uuid.UUID
	UserID         uuid.UUID
	From, To       int
	Passengers     []Passenger
	IdempotencyKey string
}

func (r HoldRequest) validate(maxParty int) error {
	if r.UserID == uuid.Nil || r.IdempotencyKey == "" {
		return fmt.Errorf("%w: user and idempotency key are required", ErrInvalid)
	}
	if r.From < 0 || r.To <= r.From {
		return fmt.Errorf("%w: the journey must end after it starts", ErrInvalid)
	}
	if len(r.Passengers) < 1 || len(r.Passengers) > maxParty {
		return fmt.Errorf("%w: a booking has 1 to %d passengers", ErrInvalid, maxParty)
	}
	for _, p := range r.Passengers {
		if strings.TrimSpace(p.Name) == "" || p.Age < 0 || p.Age > 125 || (p.Gender != "F" && p.Gender != "M" && p.Gender != "X") {
			return fmt.Errorf("%w: each passenger needs a name, an age and a gender of F, M or X", ErrInvalid)
		}
	}
	return nil
}

// hash identifies what was asked for, so a reused key can be told from a retry.
func (r HoldRequest) hash() ([]byte, error) {
	body, err := json.Marshal([]any{r.From, r.To, r.Passengers})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	return sum[:], nil
}

// Hold reserves berths for the whole party, or none. Repeating a request with
// the same key returns the first booking in whatever state it has reached.
func (s *Store) Hold(ctx context.Context, req HoldRequest) (Booking, error) {
	if err := req.validate(s.rules.MaxParty); err != nil {
		return Booking{}, err
	}
	hash, err := req.hash()
	if err != nil {
		return Booking{}, fmt.Errorf("hash request: %w", err)
	}

	var booking Booking
	err = s.change(ctx, req.RunID, func(tx pgx.Tx, run lockedRun, writes *pgx.Batch) ([]Change, error) {
		now, err := readForHold(ctx, tx, run, req)
		if err != nil {
			return nil, err
		}
		if now.first != nil {
			if !bytes.Equal(now.firstHash, hash) {
				return nil, ErrKeyReused
			}
			booking = *now.first
			return nil, nil
		}
		if !run.open() {
			return nil, ErrNotOpen
		}
		if req.To > run.legCount {
			return nil, fmt.Errorf("%w: the journey leaves the route", ErrInvalid)
		}
		if now.active {
			return nil, ErrAlreadyBooked
		}
		chosen := chooseBerths(now.berths, req.From, req.To, run.legCount, len(req.Passengers))
		if chosen == nil {
			if everyLegHasRoom(now.berths, req.From, req.To, len(req.Passengers)) {
				return nil, ErrFragmented
			}
			return nil, ErrNoBerths
		}
		tariff, ok := s.rules.Tariffs[run.class]
		if !ok {
			return nil, fmt.Errorf("no tariff for class %s", run.class)
		}
		payBy := run.now.Add(s.rules.PayWindow)
		booking = Booking{
			ID: uuid.New(), RunID: run.id, UserID: req.UserID, From: req.From, To: req.To, Status: Held,
			FarePaise: tariff.Fare(now.km, len(req.Passengers)),
			PayBy:     payBy, HoldExpiresAt: payBy.Add(s.rules.SettleGrace),
		}
		for _, c := range chosen {
			booking.Berths = append(booking.Berths, fmt.Sprintf("%s-%d", c.coach, c.number))
		}
		queueHold(writes, run, req, hash, booking, chosen)
		return []Change{changeFor(booking, Held)}, nil
	})
	if err != nil {
		return Booking{}, err
	}
	return booking, nil
}

// holdState is everything Hold decides from, read under the run lock.
type holdState struct {
	first     *Booking // an earlier booking with the same key, if any
	firstHash []byte
	active    bool // the user already has a live booking on this run
	berths    []berth
	km        int
}

func readForHold(ctx context.Context, tx pgx.Tx, run lockedRun, req HoldRequest) (holdState, error) {
	var st holdState
	reads := &pgx.Batch{}
	reads.Queue(`SELECT `+bookingColumns+`, k.request_hash FROM bookings k
		WHERE k.run_id = $1 AND k.user_id = $2 AND k.idempotency_key = $3`, run.id, req.UserID, req.IdempotencyKey).
		QueryRow(func(row pgx.Row) error {
			b, err := scanBooking(row, &st.firstHash)
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			st.first = &b
			return err
		})
	reads.Queue(`SELECT EXISTS (SELECT 1 FROM bookings WHERE run_id = $1 AND user_id = $2
		AND status IN ('held', 'wl_offered', 'waitlisted', 'booked'))`, run.id, req.UserID).
		QueryRow(func(row pgx.Row) error { return row.Scan(&st.active) })
	reads.Queue(`
		SELECT b.id, b.coach, b.number, b.bay, coalesce(a.taken, 0)
		FROM berths b LEFT JOIN (
			SELECT berth_id, bit_or((1::bigint << upper(legs)) - (1::bigint << lower(legs))) AS taken
			FROM allocations WHERE run_id = $1 AND active GROUP BY berth_id
		) a ON a.berth_id = b.id
		WHERE b.run_id = $1`, run.id).
		Query(func(rows pgx.Rows) error {
			var err error
			st.berths, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (berth, error) {
				var b berth
				var taken int64
				err := row.Scan(&b.id, &b.coach, &b.number, &b.bay, &taken)
				b.taken = uint64(taken)
				return b, err
			})
			return err
		})
	// Zero when a station is not on the route; Hold rejects that journey.
	reads.Queue(`SELECT coalesce((
		SELECT b.distance_km - a.distance_km FROM stations a JOIN stations b USING (train_id)
		WHERE a.train_id = $1 AND a.position = $2 AND b.position = $3), 0)`, run.trainID, req.From, req.To).
		QueryRow(func(row pgx.Row) error { return row.Scan(&st.km) })
	if err := tx.SendBatch(ctx, reads).Close(); err != nil {
		return holdState{}, fmt.Errorf("read run: %w", err)
	}
	return st, nil
}

func queueHold(writes *pgx.Batch, run lockedRun, req HoldRequest, hash []byte, b Booking, chosen []berth) {
	writes.Queue(`
		INSERT INTO bookings (id, run_id, leg_count, user_id, legs, party_size, status, fare_paise,
		                      pay_by, hold_expires_at, idempotency_key, request_hash)
		VALUES ($1, $2, $3, $4, int4range($5, $6), $7, 'held', $8, $9, $10, $11, $12)`,
		b.ID, run.id, run.legCount, b.UserID, b.From, b.To, len(req.Passengers), b.FarePaise,
		b.PayBy, b.HoldExpiresAt, req.IdempotencyKey, hash)
	for i, p := range req.Passengers {
		passengerID := uuid.New()
		writes.Queue(`INSERT INTO passengers (id, booking_id, name, age, gender) VALUES ($1, $2, $3, $4, $5)`,
			passengerID, b.ID, strings.TrimSpace(p.Name), p.Age, p.Gender)
		writes.Queue(`INSERT INTO allocations (run_id, booking_id, passenger_id, berth_id, legs)
			VALUES ($1, $2, $3, $4, int4range($5, $6))`,
			run.id, b.ID, passengerID, chosen[i].id, b.From, b.To)
	}
}

func changeFor(b Booking, kind Status) Change {
	return Change{Kind: kind, BookingID: b.ID, From: b.From, To: b.To, Berths: b.Berths}
}
