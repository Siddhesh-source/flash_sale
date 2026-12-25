package booking

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrNoRush        = errors.New("no rush is on")
	ErrNothingBooked = errors.New("no ticket has been sold on this berth yet")
)

// Kind says who books on a run.
type Kind string

const (
	Visitor Kind = "visitor" // people
	Rush    Kind = "rush"    // bots, on a shortened timeline
)

// The demo clock. A rush is announced, sells, and has its chart prepared.
const (
	rushAnnounced = 15 * time.Second
	RushSells     = time.Minute
	rushPause     = 40 * time.Second // to read the result before the next one
)

// RushRules are the normal rules with short deadlines, so that a whole run
// fits in two minutes.
func RushRules() Rules {
	r := DefaultRules()
	r.PayWindow, r.SettleGrace, r.LastPayment = 14*time.Second, 6*time.Second, 2*time.Second
	r.WatchOrders = 15 * time.Minute // a bot never pays later than this
	return r
}

// NextRush announces a rush if the last one is over, and returns its ID and the
// time until it opens. Replicas may call it together; one of them gets the run.
func (s *Store) NextRush(ctx context.Context) (id uuid.UUID, opensIn time.Duration, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('rush runs'))`); err != nil {
			return err
		}
		var now time.Time
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp(), EXISTS (SELECT 1 FROM rushes x JOIN runs r ON r.id = x.run_id
			WHERE r.charted_at IS NULL OR x.next_at > clock_timestamp())`).Scan(&now, &busy); err != nil || busy {
			return err
		}
		opens := now.Add(rushAnnounced)
		chart := opens.Add(RushSells + s.rules.PayWindow + s.rules.SettleGrace)
		id, err = s.createRun(ctx, tx, NewRun{
			Kind: Rush, OriginDate: now.Add(32 * time.Hour).In(IST), Class: ThreeAC, Provider: "fakepay", Coaches: 1,
			OpensAt: opens, ChartAt: chart,
		})
		if err != nil {
			return err
		}
		opensIn = rushAnnounced
		_, err = tx.Exec(ctx, `INSERT INTO rushes (run_id, next_at) VALUES ($1, $2)`, id, chart.Add(rushPause))
		return err
	})
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("announce rush: %w", err)
	}
	return id, opensIn, nil
}

const latestRush = `(SELECT x.run_id FROM rushes x JOIN runs r ON r.id = x.run_id ORDER BY r.opens_at DESC LIMIT 1)`

// CurrentRush returns the latest rush run and when the next is announced.
func (s *Store) CurrentRush(ctx context.Context) (Run, time.Time, error) {
	var id uuid.UUID
	var next time.Time
	err := s.db.QueryRow(ctx, `SELECT run_id, next_at FROM rushes WHERE run_id = `+latestRush).Scan(&id, &next)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, time.Time{}, ErrNoRush
	}
	if err != nil {
		return Run{}, time.Time{}, fmt.Errorf("find rush: %w", err)
	}
	run, err := s.GetRun(ctx, id)
	return run, next, err
}

// RestartRush ends the rush that is on, so its chart is prepared now and the
// next rush is announced. One that has not opened yet is left alone.
func (s *Store) RestartRush(ctx context.Context, actor string) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE runs SET closes_at = least(closes_at, clock_timestamp()), chart_at = clock_timestamp()
			WHERE id = `+latestRush+` AND charted_at IS NULL AND opens_at < clock_timestamp()`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE rushes SET next_at = clock_timestamp() WHERE run_id = `+latestRush); err != nil {
			return err
		}
		return logAction(ctx, tx, actor, "rush restarted", "rush")
	})
	if err != nil {
		return fmt.Errorf("restart rush: %w", err)
	}
	return nil
}

func logAction(ctx context.Context, tx pgx.Tx, actor, action, subject string) error {
	_, err := tx.Exec(ctx, `INSERT INTO operator_actions (actor, action, subject) VALUES ($1, $2, $3)`, actor, action, subject)
	return err
}

// Faults an operator can switch on for the rush that is on. The next rush
// starts without them.
type Faults struct {
	LoseWebhooks   bool `json:"lose_webhooks"`
	RepeatWebhooks bool `json:"repeat_webhooks"`
	DelayWebhooks  bool `json:"delay_webhooks"` // by random times, so they also change order
	FailPayments   bool `json:"fail_payments"`
	PauseExpiry    bool `json:"pause_expiry"`
}

// SetFaults replaces the faults of the rush that is on, never of a visitor run.
func (s *Store) SetFaults(ctx context.Context, f Faults, actor string) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE rushes SET lose_webhooks = $1, repeat_webhooks = $2, delay_webhooks = $3,
				fail_payments = $4, pause_expiry = $5
			WHERE run_id = `+latestRush+` AND EXISTS (SELECT 1 FROM runs WHERE id = rushes.run_id AND charted_at IS NULL)`,
			f.LoseWebhooks, f.RepeatWebhooks, f.DelayWebhooks, f.FailPayments, f.PauseExpiry)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNoRush
		}
		return logAction(ctx, tx, actor, fmt.Sprintf("faults %+v", f), "rush")
	})
	if err != nil {
		return fmt.Errorf("set faults: %w", err)
	}
	return nil
}

// RushFaults reads the faults of one rush.
func (s *Store) RushFaults(ctx context.Context, runID uuid.UUID) (Faults, error) {
	rows, err := s.db.Query(ctx, `SELECT lose_webhooks, repeat_webhooks, delay_webhooks, fail_payments, pause_expiry
		FROM rushes WHERE run_id = $1`, runID)
	if err != nil {
		return Faults{}, fmt.Errorf("read faults: %w", err)
	}
	f, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Faults])
	if err != nil {
		return Faults{}, fmt.Errorf("read faults: %w", err)
	}
	return f, nil
}

// Bots makes sure n simulated users exist and returns their IDs. Every rush
// uses the same ones. Nobody knows their recovery codes.
func (s *Store) Bots(ctx context.Context, n int) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = uuid.NewSHA1(DemoTrain, fmt.Appendf(nil, "bot %d", i))
	}
	_, err := s.db.Exec(ctx, `
		INSERT INTO users (id, display_name, recovery_hash)
		SELECT id, 'Bot', sha256(gen_random_uuid()::text::bytea) FROM unnest($1::uuid[]) id ON CONFLICT (id) DO NOTHING`, ids)
	if err != nil {
		return nil, fmt.Errorf("create bots: %w", err)
	}
	return ids, nil
}

// RushTally saves how many attempts the bots have made so far, and how many
// found no berth.
func (s *Store) RushTally(ctx context.Context, runID uuid.UUID, attempts, noBerth int) error {
	_, err := s.db.Exec(ctx, `UPDATE rushes SET attempts = $2, no_berth = $3 WHERE run_id = $1`, runID, attempts, noBerth)
	if err != nil {
		return fmt.Errorf("save tally: %w", err)
	}
	return nil
}

// RushPaid notes a payment the provider accepted from a bot.
func (s *Store) RushPaid(ctx context.Context, runID uuid.UUID, providerPaymentID string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO rush_payments (provider_payment_id, run_id) VALUES ($1, $2)`, providerPaymentID, runID)
	if err != nil {
		return fmt.Errorf("note bot payment: %w", err)
	}
	return nil
}

// Proof is what the rush screen shows: each count that must be zero, with the
// volume behind it.
type Proof struct {
	Attempts   int `json:"attempts"`
	NoBerth    int `json:"no_berth"`
	DoubleSold int `json:"double_sold"`

	Paid       int `json:"paid"`       // payments the provider accepted from bots
	Tickets    int `json:"tickets"`    // of those, how many bought a ticket
	Waiting    int `json:"waiting"`    // or a place on the waitlist
	Returned   int `json:"returned"`   // or are going back
	InReview   int `json:"in_review"`  // or wait for a person
	Confirming int `json:"confirming"` // we have not heard of them yet
	Lost       int `json:"lost"`       // still unknown after two minutes, or without a place

	Faults Faults `json:"faults"`
}

// Proof counts from what the bots paid, not from the payments we know about, so
// a payment we never heard of shows up.
func (s *Store) Proof(ctx context.Context, runID uuid.UUID) (Proof, error) {
	var p Proof
	f := &p.Faults
	err := s.db.QueryRow(ctx, `
		WITH paid AS (
			SELECT CASE
				WHEN p.id IS NULL AND b.paid_at > clock_timestamp() - interval '2 minutes' THEN 'confirming'
				WHEN EXISTS (SELECT 1 FROM refunds r WHERE r.payment_id = p.id) THEN 'returned'
				WHEN p.disposition = 'review' THEN 'review'
				WHEN p.disposition = 'ticket' AND k.status = 'waitlisted' THEN 'waiting'
				WHEN p.disposition = 'ticket' AND k.status IN ('booked', 'cancelled') THEN 'ticket'
				ELSE 'lost' END AS place
			FROM rush_payments b
			LEFT JOIN payments p ON p.provider = 'fakepay' AND p.provider_payment_id = b.provider_payment_id
			LEFT JOIN bookings k ON k.id = p.booking_id
			WHERE b.run_id = $1
		)
		SELECT x.attempts, x.no_berth, x.lose_webhooks, x.repeat_webhooks, x.delay_webhooks, x.fail_payments, x.pause_expiry, n.*
		FROM rushes x, (
			SELECT count(*), count(*) FILTER (WHERE place = 'ticket'), count(*) FILTER (WHERE place = 'waiting'),
			       count(*) FILTER (WHERE place = 'returned'), count(*) FILTER (WHERE place = 'review'),
			       count(*) FILTER (WHERE place = 'confirming'), count(*) FILTER (WHERE place = 'lost') FROM paid
		) n WHERE x.run_id = $1`, runID).
		Scan(&p.Attempts, &p.NoBerth, &f.LoseWebhooks, &f.RepeatWebhooks, &f.DelayWebhooks, &f.FailPayments, &f.PauseExpiry,
			&p.Paid, &p.Tickets, &p.Waiting, &p.Returned, &p.InReview, &p.Confirming, &p.Lost)
	if errors.Is(err, pgx.ErrNoRows) {
		return Proof{}, ErrNotFound
	}
	if err != nil {
		return Proof{}, fmt.Errorf("read proof: %w", err)
	}
	a, err := s.Audit(ctx, runID)
	if err != nil {
		return Proof{}, err
	}
	p.DoubleSold = a.DoubleSold
	return p, nil
}

// DoubleSell is the database's answer to an attempt to sell a berth twice.
type DoubleSell struct {
	Berth      string `json:"berth"`
	From       int    `json:"from"`
	To         int    `json:"to"`
	Refused    bool   `json:"refused"`
	Constraint string `json:"constraint"`
	Message    string `json:"message"` // from Postgres, word for word
}

var errUndo = errors.New("always undone")

// TryDoubleSell gives a berth that carries a ticket on a rush run to a second
// passenger for the same journey. It skips every check in this package, so only
// the schema can refuse. The transaction is undone whatever happens.
func (s *Store) TryDoubleSell(ctx context.Context, runID uuid.UUID, coach string, number int) (DoubleSell, error) {
	var d DoubleSell
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '1s'`); err != nil {
			return err
		}
		// The run first, as everywhere. Sales wait a moment, and until we are done
		// the ticket cannot go away.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM runs WHERE id = $1 FOR KEY SHARE`, runID); err != nil {
			return err
		}
		run := lockedRun{id: runID}
		var seat berth
		var fare int64
		err := tx.QueryRow(ctx, `
			SELECT b.id, b.coach || '-' || b.number, lower(a.legs), upper(a.legs), r.leg_count, k.fare_paise
			FROM allocations a JOIN berths b ON b.id = a.berth_id JOIN bookings k ON k.id = a.booking_id JOIN runs r ON r.id = a.run_id
			WHERE a.run_id = $1 AND r.kind = 'rush' AND a.active AND k.status = 'booked' AND b.coach = $2 AND b.number = $3
			ORDER BY lower(a.legs) LIMIT 1`, runID, coach, number).
			Scan(&seat.id, &d.Berth, &d.From, &d.To, &run.legCount, &fare)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNothingBooked
		}
		if err != nil {
			return err
		}
		b := Booking{ID: uuid.New(), UserID: uuid.New(), From: d.From, To: d.To, Status: Held, FarePaise: fare,
			PayBy: time.Now().Add(time.Minute), HoldExpiresAt: time.Now().Add(time.Minute)}
		hash := sha256.Sum256(b.ID[:])
		writes := &pgx.Batch{}
		writes.Queue(`INSERT INTO users (id, display_name, recovery_hash) VALUES ($1, 'Second passenger', $2)`, b.UserID, hash[:])
		queueHold(writes, run, HoldRequest{IdempotencyKey: "double sell", Passengers: []Passenger{{Name: "Second passenger", Age: 30, Gender: "X"}}},
			hash[:], b, []berth{seat}, []string{""})
		err = tx.SendBatch(ctx, writes).Close()
		var refusal *pgconn.PgError
		switch {
		case errors.As(err, &refusal) && refusal.ConstraintName == "berth_never_double_sold":
			d.Refused, d.Constraint, d.Message = true, refusal.ConstraintName, refusal.Message
		case err != nil:
			return err
		}
		return errUndo
	})
	if errors.Is(err, errUndo) {
		return d, nil
	}
	if errors.Is(err, ErrNothingBooked) {
		return DoubleSell{}, err
	}
	return DoubleSell{}, fmt.Errorf("try to double-sell: %w", err)
}
