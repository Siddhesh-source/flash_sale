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
	Client         []byte // identifies the caller's address for hold limits; nil means no limit
	Simulated      bool   // a bot; bots and people never share a run
	Waitlist       bool   // ask for a place on the waitlist instead of berths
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
	for _, p := range r.Passengers {
		if strings.TrimSpace(p.Name) == "" || len(p.Name) > 200 || p.Age < 0 || p.Age > 125 || (p.Gender != "F" && p.Gender != "M" && p.Gender != "X") {
			return fmt.Errorf("%w: each passenger needs a name, an age and a gender of F, M or X", ErrInvalid)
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
		if now.live >= s.rules.MaxLivePerClient || now.expired >= s.rules.MaxExpiredPerClient {
			return nil, ErrTooManyHolds
		}
		chosen := chooseBerths(now.berths, req.From, req.To, run.legCount, len(req.Passengers))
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
		for _, c := range chosen {
			booking.Berths = append(booking.Berths, c.String())
		}
		queueHold(writes, run, req, hash, booking, chosen)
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
	live      int // bookings this client has now, paid or not
	expired   int // holds this client let expire recently
	waitlist  int // places taken on the waitlist, paid or not
	berths    []berth
	km        int
}

// queueReads queues what a hold needs to know. The state is filled in when the
// batch runs.
func (s *Store) queueReads(reads *pgx.Batch, req HoldRequest) *holdState {
	st := &holdState{}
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
		EXISTS (SELECT 1 FROM users WHERE id = $2),
		EXISTS (SELECT 1 FROM users WHERE id = $2 AND account_type = 'agent'),
		(SELECT count(*) FROM bookings WHERE run_id = $1 AND client_hash = $3 AND status IN ('held', 'wl_offered', 'waitlisted', 'booked')),
		(SELECT count(*) FROM bookings WHERE run_id = $1 AND client_hash = $3 AND status = 'expired'
			AND hold_expires_at > clock_timestamp() - make_interval(secs => $4)),
		(SELECT count(*) FROM bookings WHERE run_id = $1 AND status IN ('wl_offered', 'waitlisted'))`, req.RunID, req.UserID, req.Client, s.rules.ExpiredWindow.Seconds()).
		QueryRow(func(row pgx.Row) error {
			return row.Scan(&st.active, &st.account, &st.agent, &st.live, &st.expired, &st.waitlist)
		})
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

func queueHold(writes *pgx.Batch, run lockedRun, req HoldRequest, hash []byte, b Booking, chosen []berth) {
	writes.Queue(`
		INSERT INTO bookings (id, run_id, leg_count, user_id, legs, party_size, status, fare_paise,
		                      pay_by, hold_expires_at, idempotency_key, request_hash, client_hash)
		VALUES ($1, $2, $3, $4, int4range($5, $6), $7, $8, $9, $10, $11, $12, $13, $14)`,
		b.ID, run.id, run.legCount, b.UserID, b.From, b.To, len(req.Passengers), string(b.Status), b.FarePaise,
		b.PayBy, b.HoldExpiresAt, req.IdempotencyKey, hash, req.Client)
	for i, p := range req.Passengers {
		passengerID := uuid.New()
		writes.Queue(`INSERT INTO passengers (id, booking_id, name, age, gender) VALUES ($1, $2, $3, $4, $5)`,
			passengerID, b.ID, strings.TrimSpace(p.Name), p.Age, p.Gender)
		if chosen != nil {
			writes.Queue(insertAllocation, run.id, b.ID, passengerID, chosen[i].id, b.From, b.To)
		}
	}
}

func changeFor(b Booking, kind Status) Change {
	return Change{Kind: kind, BookingID: b.ID, From: b.From, To: b.To, Berths: b.Berths, WaitlistNumber: b.WaitlistNumber}
}
