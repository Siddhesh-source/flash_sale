package booking

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	Client         []byte   // identifies the caller's address for hold limits; nil means no limit
	Simulated      bool     // a bot; bots and people never share a run
	Waitlist       bool     // ask for a place on the waitlist instead of berths
	Berths         []string // these berths and no others, such as B1-12; nil lets the engine choose
}

func (r HoldRequest) validate(maxParty int) error {
	if r.UserID == uuid.Nil || r.IdempotencyKey == "" || len(r.IdempotencyKey) > 200 {
		return fmt.Errorf("%w: a user and an idempotency key of up to 200 characters are required", ErrInvalid)
	}
	if r.From < 0 || r.To <= r.From {
		return fmt.Errorf("%w: the journey must end after it starts", ErrInvalid)
	}
	if len(r.Passengers) < 1 || len(r.Passengers) > maxParty {
		return fmt.Errorf("%w: a booking has 1 to %d passengers", ErrInvalid, maxParty)
	}
	if err := checkPassengers(r.Passengers); err != nil {
		return err
	}
	if len(r.Berths) > 0 {
		if r.Waitlist || len(r.Berths) != len(r.Passengers) {
			return fmt.Errorf("%w: pick one berth for each passenger", ErrInvalid)
		}
		if different := slices.Compact(slices.Sorted(slices.Values(r.Berths))); len(different) != len(r.Berths) {
			return fmt.Errorf("%w: pick different berths", ErrInvalid)
		}
	}
	return nil
}

func checkPassengers(list []Passenger) error {
	for _, p := range list {
		if strings.TrimSpace(p.Name) == "" || len(p.Name) > 200 || p.Age < 0 || p.Age > 125 || (p.Gender != "F" && p.Gender != "M" && p.Gender != "X") {
			return fmt.Errorf("%w: each passenger needs a name, an age and a gender of F, M or X", ErrInvalid)
		}
		if p.Wish != "" && p.Wish != "lower" && p.Wish != "upper" && p.Wish != "side" {
			return fmt.Errorf("%w: a wish is lower, upper or side", ErrInvalid)
		}
	}
	return nil
}

// hash identifies what was asked for, so a reused key can be told from a retry.
func (r HoldRequest) hash() ([]byte, error) {
	what := []any{r.From, r.To, r.Passengers}
	if r.Waitlist {
		what = append(what, "waitlist")
	}
	if len(r.Berths) > 0 {
		what = append(what, r.Berths)
	}
	body, err := json.Marshal(what)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	return sum[:], nil
}

// Hold reserves berths for the whole party, or none. With Waitlist set it
// reserves a place on the waitlist, and only if the party does not fit. Both
// must then be paid for. Repeating a request with the same key returns the
// first booking in whatever state it has reached.
func (s *Store) Hold(ctx context.Context, req HoldRequest) (Booking, error) {
	if err := req.validate(s.rules.MaxParty); err != nil {
		return Booking{}, err
	}
	hash, err := req.hash()
	if err != nil {
		return Booking{}, fmt.Errorf("hash request: %w", err)
	}

	var booking Booking
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		booking, err = s.hold(ctx, tx, req, hash)
		return err
	})
	if err != nil {
		return Booking{}, err
	}
	return booking, nil
}

func (s *Store) hold(ctx context.Context, tx pgx.Tx, req HoldRequest, hash []byte) (Booking, error) {
	var booking Booking
	reads := &pgx.Batch{}
	now := s.queueReads(reads, req)
	err := changeIn(ctx, tx, req.RunID, reads, func(_ pgx.Tx, run lockedRun, writes *pgx.Batch) ([]Change, error) {
		if now.first != nil {
			if !bytes.Equal(now.firstHash, hash) {
				return nil, ErrKeyReused
			}
			booking = *now.first
			return nil, nil
		}
		if !now.account {
			return nil, ErrNoAccount
		}
		if !run.open() || req.Simulated != (run.kind == Rush) {
			return nil, ErrNotOpen
		}
		if now.agent && run.now.Before(run.opensAt.Add(s.rules.AgentDelay)) {
			return nil, ErrAgentWindow
		}
		if req.To > run.legCount {
			return nil, fmt.Errorf("%w: the journey leaves the route", ErrInvalid)
		}
		if now.active {
			return nil, ErrAlreadyBooked
		}
		if now.mine >= s.rules.MaxLivePerAccount {
			return nil, ErrAccountLimit
		}
		if now.live >= s.rules.MaxLivePerClient || now.expired >= s.rules.MaxExpiredPerClient {
			return nil, ErrTooManyHolds
		}
		if now.liveEverywhere >= s.rules.MaxLiveEverywhere || now.expiredEverywhere >= s.rules.MaxExpiredEverywhere {
			return nil, ErrTooManyHolds
		}
		party := partyOf(req.Passengers)
		chosen := chooseBerths(now.berths, req.From, req.To, run.legCount, party)
		switch {
		case req.Waitlist && chosen != nil:
			return nil, ErrBerthsFree
		case req.Waitlist && now.waitlist >= run.waitlistLimit:
			return nil, ErrWaitlistFull
		case !req.Waitlist && chosen == nil:
			if everyLegHasRoom(now.berths, req.From, req.To, len(req.Passengers)) {
				return nil, ErrFragmented
			}
			return nil, ErrNoBerths
		}
		picked := len(req.Berths) > 0
		if picked {
			var err error
			if chosen, err = pickBerths(now.berths, req.From, req.To, run.legCount, party, req.Berths); err != nil {
				return nil, err
			}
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
		if req.Waitlist {
			booking.Status = Offered
		}
		booking.Berths = labels(chosen)
		reasons := make([]string, len(req.Passengers))
		if chosen != nil {
			booking.Seating, reasons = explain(now.berths, req.From, req.To, req.Passengers, chosen, picked)
		}
		queueHold(writes, run, req, hash, booking, chosen, reasons)
		return []Change{changeFor(booking, booking.Status)}, nil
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
	account   bool // the user exists
	agent     bool
	waitlist  int // places taken on the waitlist, paid or not

	mine                       int // live bookings of this account, on all trains
	live, liveEverywhere       int // and of this address, on this train and on all
	expired, expiredEverywhere int // holds this address let expire recently
	berths                     []berth
	km                         int
}

// queueReads queues what a hold needs to know. The state is filled in when the
// batch runs.
//
// Bookings on two trains lock two runs, so they would not see each other's
// bookings. That is why a hold also locks its account and then its address,
// always after the run and in that order, and counts in later statements.
// Ending a booking needs neither lock, because it only lowers the counts.
func (s *Store) queueReads(reads *pgx.Batch, req HoldRequest) *holdState {
	st := &holdState{}
	reads.Queue(`SELECT account_type = 'agent' FROM users WHERE id = $1 AND closed_at IS NULL FOR NO KEY UPDATE`, req.UserID).
		QueryRow(func(row pgx.Row) error {
			err := row.Scan(&st.agent)
			st.account = err == nil
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		})
	if req.Client != nil {
		reads.Queue(`SELECT pg_advisory_xact_lock(hashtextextended(encode($1, 'hex'), 0))`, req.Client)
	}
	if !req.Simulated { // bots have a train to themselves
		s.queueLimits(reads, req, st)
	}
	reads.Queue(`SELECT `+bookingColumns+`, k.request_hash FROM bookings k
		WHERE k.run_id = $1 AND k.user_id = $2 AND k.idempotency_key = $3`, req.RunID, req.UserID, req.IdempotencyKey).
		QueryRow(func(row pgx.Row) error {
			b, err := scanBooking(row, &st.firstHash)
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			st.first = &b
			return err
		})
	reads.Queue(`SELECT
		EXISTS (SELECT 1 FROM bookings WHERE run_id = $1 AND user_id = $2
			AND status IN ('held', 'wl_offered', 'waitlisted', 'booked')),
		(SELECT count(*) FROM bookings WHERE run_id = $1 AND status IN ('wl_offered', 'waitlisted'))`, req.RunID, req.UserID).
		QueryRow(func(row pgx.Row) error { return row.Scan(&st.active, &st.waitlist) })
	reads.Queue(selectBerths, req.RunID).Query(func(rows pgx.Rows) error {
		var err error
		st.berths, err = collectBerths(rows)
		return err
	})
	// Zero when a station is not on the route; Hold rejects that journey.
	reads.Queue(`SELECT coalesce((
		SELECT b.distance_km - a.distance_km FROM stations a JOIN stations b USING (train_id)
		WHERE a.train_id = (SELECT train_id FROM runs WHERE id = $1) AND a.position = $2 AND b.position = $3), 0)`, req.RunID, req.From, req.To).
		QueryRow(func(row pgx.Row) error { return row.Scan(&st.km) })
	return st
}

func (s *Store) queueLimits(reads *pgx.Batch, req HoldRequest, st *holdState) {
	reads.Queue(`SELECT count(*) FROM bookings k JOIN runs r ON r.id = k.run_id
		WHERE k.user_id = $1 AND k.status IN ('held', 'wl_offered', 'waitlisted', 'booked') AND r.charted_at IS NULL`, req.UserID).
		QueryRow(func(row pgx.Row) error { return row.Scan(&st.mine) })
	if req.Client == nil {
		return
	}
	reads.Queue(`SELECT count(*) FILTER (WHERE k.run_id = $1), count(*) FROM bookings k JOIN runs r ON r.id = k.run_id
		WHERE k.client_hash = $2 AND k.status IN ('held', 'wl_offered', 'waitlisted', 'booked') AND r.charted_at IS NULL`, req.RunID, req.Client).
		QueryRow(func(row pgx.Row) error { return row.Scan(&st.live, &st.liveEverywhere) })
	reads.Queue(`SELECT count(*) FILTER (WHERE run_id = $1), count(*) FROM bookings
		WHERE client_hash = $2 AND status = 'expired' AND hold_expires_at > clock_timestamp() - make_interval(secs => $3)`,
		req.RunID, req.Client, s.rules.ExpiredWindow.Seconds()).
		QueryRow(func(row pgx.Row) error { return row.Scan(&st.expired, &st.expiredEverywhere) })
}

func queueHold(writes *pgx.Batch, run lockedRun, req HoldRequest, hash []byte, b Booking, chosen []berth, reasons []string) {
	writes.Queue(`
		INSERT INTO bookings (id, run_id, leg_count, user_id, legs, party_size, status, fare_paise,
		                      pay_by, hold_expires_at, idempotency_key, request_hash, client_hash, seating)
		VALUES ($1, $2, $3, $4, int4range($5, $6), $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		b.ID, run.id, run.legCount, b.UserID, b.From, b.To, len(req.Passengers), string(b.Status), b.FarePaise,
		b.PayBy, b.HoldExpiresAt, req.IdempotencyKey, hash, req.Client, b.Seating)
	for i, p := range req.Passengers {
		passengerID := uuid.New()
		writes.Queue(`INSERT INTO passengers (id, booking_id, name, age, gender, needs_lower, wish, reason) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			passengerID, b.ID, strings.TrimSpace(p.Name), p.Age, p.Gender, p.NeedsLower, p.Wish, reasons[i])
		if chosen != nil {
			writes.Queue(insertAllocation, run.id, b.ID, passengerID, chosen[i].id, b.From, b.To)
		}
	}
}

func changeFor(b Booking, kind Status) Change {
	return Change{Kind: kind, BookingID: b.ID, From: b.From, To: b.To, Berths: b.Berths, WaitlistNumber: b.WaitlistNumber}
}
