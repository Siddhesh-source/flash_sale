// Package booking sells berths on a train, leg by leg.
//
// Two rules keep it correct. Every change to a run locks that run's row
// first, so changes to one run happen one at a time. And the schema refuses
// overlapping berths, or a ticket without a berth, even if this code is wrong.
package booking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound      = errors.New("not found")
	ErrInvalid       = errors.New("invalid booking request")
	ErrNoAccount     = errors.New("the account does not exist")
	ErrNotOpen       = errors.New("booking is not open for this run")
	ErrAlreadyBooked = errors.New("user already has an active booking on this run")
	ErrKeyReused     = errors.New("idempotency key was used for a different request")
	ErrNoBerths      = errors.New("no berths for this journey")
	ErrAgentWindow   = errors.New("agents cannot book yet")
	ErrTooManyHolds  = errors.New("too many bookings from this address")
	ErrGuest         = errors.New("only an account can do this")
	ErrAccountLimit  = errors.New("this account has too many bookings on trains still to come")

	ErrWaitlistFull   = errors.New("the waitlist is full")
	ErrBerthsFree     = errors.New("there are berths for this party, so it need not wait")
	ErrBookingChanged = errors.New("the booking has changed since it was read")
	ErrCharted        = errors.New("the chart is prepared, so nothing can be cancelled")
	// ErrFragmented is ErrNoBerths when every leg has room, but on different berths.
	ErrFragmented = fmt.Errorf("%w: free legs are on different berths", ErrNoBerths)
)

// Status is a booking's state, as in docs/RAIL.md §5.
type Status string

const (
	Held           Status = "held"
	Offered        Status = "wl_offered" // a waitlist place, kept until it is paid for
	Waitlisted     Status = "waitlisted"
	Booked         Status = "booked"
	Released       Status = "released"
	Expired        Status = "expired"
	Cancelled      Status = "cancelled"
	ChartCancelled Status = "chart_cancelled"
)

type Passenger struct {
	Name   string `json:"name"`
	Age    int    `json:"age"`
	Gender string `json:"gender"`

	NeedsLower bool   `json:"needs_lower,omitempty"`
	Wish       string `json:"wish,omitempty"` // lower, upper, side or empty
}

// Booking is one party's journey. From and To are station positions.
type Booking struct {
	ID            uuid.UUID
	RunID         uuid.UUID
	UserID        uuid.UUID
	From, To      int
	Status        Status
	FarePaise     int64
	PayBy         time.Time
	HoldExpiresAt time.Time
	Berths        []string // empty while waiting and once the booking has ended
	PNR           string   // empty until the booking has berths and is paid for

	WaitlistNumber int    // zero unless the party has been on the waitlist
	Seating        string // together, split or picked; empty for one person or no berths yet
}

// Change is one public line in a run's history. It never identifies a person.
type Change struct {
	Kind      Status    `json:"kind"`
	BookingID uuid.UUID `json:"booking_id"`
	From      int       `json:"from"`
	To        int       `json:"to"`
	Berths    []string  `json:"berths,omitempty"`

	WaitlistNumber int `json:"wl_number,omitempty"`
}

type Store struct {
	db    *pgxpool.Pool
	rules Rules
}

func New(db *pgxpool.Pool, rules Rules) *Store { return &Store{db: db, rules: rules} }

// lockedRun is a run whose row this transaction has locked.
type lockedRun struct {
	id            uuid.UUID
	trainID       uuid.UUID
	class         Class
	kind          Kind
	legCount      int
	opensAt       time.Time
	closesAt      time.Time
	chartAt       time.Time
	charted       bool
	hasBerths     bool
	waitlistLimit int
	now           time.Time // database clock, read after the lock was granted
	waiting       bool      // someone has paid for a place on the waitlist
}

func (r lockedRun) open() bool {
	return !r.charted && r.hasBerths && !r.now.Before(r.opensAt) && r.now.Before(r.closesAt)
}

// change runs changeIn in a transaction of its own.
func (s *Store) change(ctx context.Context, runID uuid.UUID, fn changeFunc) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error { return changeIn(ctx, tx, runID, &pgx.Batch{}, fn) })
}

type changeFunc func(tx pgx.Tx, run lockedRun, writes *pgx.Batch) ([]Change, error)

// changeIn locks the run, runs reads and calls fn, which decides and queues its
// writes. The writes are then saved in the same transaction. If fn returns
// changes, the run's next revision is saved with them.
//
// The reads travel with the lock but start only once it is granted. Each
// statement sees what was committed before it started, so they see everything
// that earlier holders of the lock did.
//
// If berths were freed or someone joined the waitlist, promotion follows in
// the same transaction. It is done here so that no caller can forget it: after
// any change, nobody on the waitlist would fit in the free berths.
//
// Statements travel in batches because everyone else on this run waits while
// the lock is held, and each round trip would add to that wait.
func changeIn(ctx context.Context, tx pgx.Tx, runID uuid.UUID, reads *pgx.Batch, fn changeFunc) error {
	run := lockedRun{id: runID}
	lock := &pgx.Batch{}
	lock.Queue(`
			SELECT train_id, class, kind, leg_count, opens_at, closes_at, chart_at, charted_at IS NOT NULL, has_berths, waitlist_limit
			FROM runs WHERE id = $1 FOR UPDATE`, runID).QueryRow(func(row pgx.Row) error {
		return row.Scan(&run.trainID, &run.class, &run.kind, &run.legCount, &run.opensAt, &run.closesAt, &run.chartAt, &run.charted, &run.hasBerths, &run.waitlistLimit)
	})
	// A separate statement, so it runs once the lock is granted. now() is
	// fixed when the transaction starts, which may be long before that.
	lock.Queue(`SELECT clock_timestamp(), EXISTS (SELECT 1 FROM bookings WHERE run_id = $1 AND status = 'waitlisted')`, runID).
		QueryRow(func(row pgx.Row) error { return row.Scan(&run.now, &run.waiting) })
	lock.QueuedQueries = append(lock.QueuedQueries, reads.QueuedQueries...)
	if err := tx.SendBatch(ctx, lock).Close(); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return fmt.Errorf("lock run: %w", err)
	}

	writes := &pgx.Batch{}
	changes, err := fn(tx, run, writes)
	if err != nil {
		return err
	}
	if !run.charted && mayPromote(run, changes) {
		if err := tx.SendBatch(ctx, writes).Close(); err != nil {
			return fmt.Errorf("save changes: %w", err)
		}
		writes = &pgx.Batch{}
		promoted, err := promote(ctx, tx, run, writes)
		if err != nil {
			return err
		}
		changes = append(changes, promoted...)
	}
	if len(changes) > 0 {
		payload, err := json.Marshal(changes)
		if err != nil {
			return fmt.Errorf("encode changes: %w", err)
		}
		writes.Queue(`
			WITH r AS (UPDATE runs SET revision = revision + 1 WHERE id = $1 RETURNING id, revision)
			INSERT INTO run_events (run_id, revision, changes) SELECT id, revision, $2 FROM r`, runID, payload)
	}
	if writes.Len() == 0 {
		return nil
	}
	if err := tx.SendBatch(ctx, writes).Close(); err != nil {
		return fmt.Errorf("save changes: %w", err)
	}
	return nil
}

func mayPromote(run lockedRun, changes []Change) bool {
	for _, c := range changes {
		freed := c.Kind != Held && c.Kind != Booked && len(c.Berths) > 0
		if c.Kind == Waitlisted || (run.waiting && freed) {
			return true
		}
	}
	return false
}

const bookingColumns = `
	k.id, k.run_id, k.user_id, lower(k.legs), upper(k.legs), k.status, k.fare_paise, k.pay_by, k.hold_expires_at, coalesce(k.pnr, ''), coalesce(k.wl_number, 0), k.seating,
	       ARRAY(SELECT b.coach || '-' || b.number FROM allocations a JOIN berths b ON b.id = a.berth_id
	             WHERE a.booking_id = k.id AND a.active ORDER BY b.coach, b.number)`

const selectBooking = `SELECT ` + bookingColumns + ` FROM bookings k `

func scanBooking(row pgx.Row, extra ...any) (Booking, error) {
	var b Booking
	dest := append([]any{&b.ID, &b.RunID, &b.UserID, &b.From, &b.To, &b.Status, &b.FarePaise, &b.PayBy, &b.HoldExpiresAt, &b.PNR, &b.WaitlistNumber, &b.Seating, &b.Berths}, extra...)
	err := row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Booking{}, ErrNotFound
	}
	if err != nil {
		return Booking{}, fmt.Errorf("read booking: %w", err)
	}
	return b, nil
}

// Get returns a user's own booking. Someone else's booking is ErrNotFound.
func (s *Store) Get(ctx context.Context, id, userID uuid.UUID) (Booking, error) {
	return scanBooking(s.db.QueryRow(ctx, selectBooking+`WHERE k.id = $1 AND k.user_id = $2`, id, userID))
}
