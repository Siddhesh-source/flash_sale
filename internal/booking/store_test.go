package booking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tests that touch storage need a real Postgres in TEST_DATABASE_URL. Without
// it they skip on a laptop and fail in CI. Each test creates its own run.
var db *pgxpool.Pool

func TestMain(m *testing.M) {
	if url := os.Getenv("TEST_DATABASE_URL"); url != "" {
		cfg, err := pgxpool.ParseConfig(url)
		if err != nil {
			panic(err)
		}
		cfg.MaxConns = 20
		if db, err = pgxpool.NewWithConfig(context.Background(), cfg); err != nil {
			panic(err)
		}
		sqlDB := stdlib.OpenDBFromPool(db)
		if err := migrations.Up(context.Background(), sqlDB); err != nil {
			panic(err)
		}
		_ = sqlDB.Close()
	}
	code := m.Run()
	if db != nil {
		db.Close()
	}
	os.Exit(code)
}

func newStore(t *testing.T, change ...func(*Rules)) *Store {
	t.Helper()
	if db == nil {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL must be set in CI")
		}
		t.Skip("TEST_DATABASE_URL not set")
	}
	rules := DefaultRules()
	for _, c := range change {
		c(&rules)
	}
	return New(db, rules)
}

// newRun creates an open run with one coach.
func newRun(t *testing.T, s *Store) uuid.UUID {
	t.Helper()
	id, err := s.CreateRun(t.Context(), NewRun{
		OriginDate: time.Now(), Class: ThreeAC, Provider: "fakepay", Coaches: 1,
		OpensAt: time.Now().Add(-time.Hour), ChartAt: time.Now().Add(6 * time.Hour),
	})
	require.NoError(t, err)
	return id
}

// keepBerths removes all but the first n berths, to make shortages easy.
func keepBerths(t *testing.T, run uuid.UUID, n int) {
	t.Helper()
	_, err := db.Exec(t.Context(), `DELETE FROM berths WHERE run_id = $1 AND number > $2`, run, n)
	require.NoError(t, err)
}

func request(run uuid.UUID, from, to, party int) HoldRequest {
	r := HoldRequest{RunID: run, UserID: newUser("person"), From: from, To: to, IdempotencyKey: uuid.NewString()}
	for i := range party {
		r.Passengers = append(r.Passengers, Passenger{Name: fmt.Sprintf("Passenger %d", i+1), Age: 30, Gender: "X"})
	}
	return r
}

func newUser(accountType string) uuid.UUID {
	id := uuid.New()
	if _, err := db.Exec(context.Background(), `INSERT INTO users (id, display_name, account_type, recovery_hash)
		VALUES ($1, 'Test', $2, $3)`, id, accountType, id[:]); err != nil {
		panic(err)
	}
	return id
}

func hold(t *testing.T, s *Store, r HoldRequest) Booking {
	t.Helper()
	b, err := s.Hold(t.Context(), r)
	require.NoError(t, err)
	return b
}

func assertSound(t *testing.T, s *Store, run uuid.UUID) {
	t.Helper()
	a, err := s.Audit(context.Background(), run)
	require.NoError(t, err)
	assert.Equal(t, Audit{}, a)
	assertReplayMatchesTables(t, run)
}

// legal is docs/RAIL.md §5: what a booking may become, by what it is now.
var legal = map[Status][]Status{
	"":         {Held, Offered},
	Held:       {Booked, Released, Expired},
	Offered:    {Waitlisted, Released, Expired},
	Waitlisted: {Booked, Cancelled, ChartCancelled},
	Booked:     {Cancelled},
}

// assertReplayMatchesTables replays a run's public history through a tiny
// model. Every step must be legal, nobody may be left waiting who would fit,
// and the end must equal the tables.
func assertReplayMatchesTables(t *testing.T, run uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	names, err := db.Query(ctx, `SELECT coach || '-' || number FROM berths WHERE run_id = $1`, run)
	require.NoError(t, err)
	berths, err := pgx.CollectRows(names, pgx.RowTo[string])
	require.NoError(t, err)
	party, final := map[uuid.UUID]int{}, map[uuid.UUID]Status{}
	bookings, err := db.Query(ctx, `SELECT id, party_size, status FROM bookings WHERE run_id = $1`, run)
	require.NoError(t, err)
	var id uuid.UUID
	var size int
	var status Status
	_, err = pgx.ForEachRow(bookings, []any{&id, &size, &status}, func() error {
		party[id], final[id] = size, status
		return nil
	})
	require.NoError(t, err)

	rows, err := db.Query(ctx, `SELECT revision, changes FROM run_events WHERE run_id = $1 ORDER BY revision`, run)
	require.NoError(t, err)
	defer rows.Close()
	taken := map[string]uint64{}
	seen := map[uuid.UUID]Change{}
	var last int64
	for rows.Next() {
		var revision int64
		var raw []byte
		require.NoError(t, rows.Scan(&revision, &raw))
		require.Equal(t, last+1, revision, "revisions have no gaps")
		last = revision
		var changes []Change
		require.NoError(t, json.Unmarshal(raw, &changes))
		for _, c := range changes {
			before, mask := seen[c.BookingID], legMask(c.From, c.To)
			require.Contains(t, legal[before.Kind], c.Kind, "revision %d: %s became %s", revision, before.Kind, c.Kind)
			seen[c.BookingID] = c
			switch {
			case c.Kind == Held || before.Kind == Waitlisted && c.Kind == Booked:
				require.Len(t, c.Berths, party[c.BookingID])
				for _, b := range c.Berths {
					require.Zero(t, taken[b]&mask, "revision %d sells %s twice", revision, b)
					taken[b] |= mask
				}
			case before.Kind == Held || before.Kind == Booked:
				require.Equal(t, before.Berths, c.Berths)
				if c.Kind != Booked {
					for _, b := range c.Berths {
						taken[b] &^= mask
					}
				}
			default:
				require.Empty(t, c.Berths)
			}
		}
		for id, c := range seen {
			if c.Kind != Waitlisted {
				continue
			}
			free := 0
			for _, b := range berths {
				if taken[b]&legMask(c.From, c.To) == 0 {
					free++
				}
			}
			require.Less(t, free, party[id], "revision %d leaves WL %d waiting beside free berths", revision, c.WaitlistNumber)
		}
	}
	require.NoError(t, rows.Err())
	replayed := map[uuid.UUID]Status{}
	for id, c := range seen {
		replayed[id] = c.Kind
	}
	require.Equal(t, final, replayed)

	var revision int64
	require.NoError(t, db.QueryRow(ctx, `SELECT revision FROM runs WHERE id = $1`, run).Scan(&revision))
	require.Equal(t, revision, last)
	tableRows, err := db.Query(ctx, `
		SELECT b.coach || '-' || b.number, lower(a.legs), upper(a.legs)
		FROM allocations a JOIN berths b ON b.id = a.berth_id WHERE a.run_id = $1 AND a.active`, run)
	require.NoError(t, err)
	stored := map[string]uint64{}
	var name string
	var from, to int
	_, err = pgx.ForEachRow(tableRows, []any{&name, &from, &to}, func() error {
		stored[name] |= legMask(from, to)
		return nil
	})
	require.NoError(t, err)
	for b, mask := range taken {
		if mask == 0 {
			delete(taken, b)
		}
	}
	require.Equal(t, stored, taken)
}

func TestHoldGivesBerthsFareAndDeadlines(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	r := request(run, 0, 6, 2)
	b := hold(t, s, r)

	assert.Equal(t, Held, b.Status)
	assert.Equal(t, []string{"B1-1", "B1-2"}, b.Berths)
	assert.Equal(t, DefaultRules().Tariffs[ThreeAC].Fare(1380, 2), b.FarePaise)
	assert.Equal(t, 2*time.Minute, b.HoldExpiresAt.Sub(b.PayBy))

	stored, err := s.Get(t.Context(), b.ID, r.UserID)
	require.NoError(t, err)
	assert.Equal(t, b.Berths, stored.Berths)
	assert.WithinDuration(t, b.PayBy, stored.PayBy, time.Millisecond)
	_, err = s.Get(t.Context(), b.ID, uuid.New())
	assert.ErrorIs(t, err, ErrNotFound, "another user's booking stays hidden")
	assertSound(t, s, run)
}

func TestOneBerthCarriesTwoPassengersOnDifferentLegs(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 1)

	first := hold(t, s, request(run, 0, 2, 1))
	second := hold(t, s, request(run, 2, 6, 1))
	assert.Equal(t, first.Berths, second.Berths)

	_, err := s.Hold(t.Context(), request(run, 1, 3, 1))
	assert.ErrorIs(t, err, ErrNoBerths)
	assertSound(t, s, run)
}

func TestFragmentedJourneyIsReported(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 2)
	hold(t, s, request(run, 0, 3, 2))
	b := hold(t, s, request(run, 3, 6, 1)) // berth 1 is now full
	hold(t, s, request(run, 4, 6, 1))      // berth 2 is free on leg 3 only
	_, err := s.Release(t.Context(), b.ID, b.UserID)
	require.NoError(t, err)
	hold(t, s, request(run, 3, 4, 1)) // takes the tight gap on berth 2

	// Berth 1 is free on [3,6) only, so nothing fits [2,6), and leg 2 is full.
	_, err = s.Hold(t.Context(), request(run, 2, 6, 1))
	require.ErrorIs(t, err, ErrNoBerths)
	assert.NotErrorIs(t, err, ErrFragmented)
	assertSound(t, s, run)

	// Two berths, each free on one half: every leg has room, no berth does.
	split := newRun(t, s)
	keepBerths(t, split, 2)
	left := hold(t, s, request(split, 0, 3, 2))
	hold(t, s, request(split, 3, 6, 1))
	_, err = s.Release(t.Context(), left.ID, left.UserID)
	require.NoError(t, err)
	hold(t, s, request(split, 0, 2, 1)) // tightest fit is berth 1
	hold(t, s, request(split, 0, 3, 1)) // berth 2
	_, err = s.Hold(t.Context(), request(split, 2, 4, 1))
	assert.ErrorIs(t, err, ErrFragmented)
	assertSound(t, s, split)
}

func TestRetryReturnsTheSameBooking(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 1)
	r := request(run, 0, 6, 1)

	const callers = 20
	ids := make(chan uuid.UUID, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			b, err := s.Hold(context.Background(), r)
			if assert.NoError(t, err) {
				ids <- b.ID
			}
		})
	}
	wg.Wait()
	close(ids)
	first := <-ids
	for id := range ids {
		assert.Equal(t, first, id)
	}

	different := r
	different.To = 5
	_, err := s.Hold(t.Context(), different)
	assert.ErrorIs(t, err, ErrKeyReused)
	different = r
	different.IdempotencyKey = "another"
	_, err = s.Hold(t.Context(), different)
	assert.ErrorIs(t, err, ErrAlreadyBooked)

	// A late retry reports what happened; it does not hold again.
	_, err = s.Release(t.Context(), first, r.UserID)
	require.NoError(t, err)
	again := hold(t, s, r)
	assert.Equal(t, first, again.ID)
	assert.Equal(t, Released, again.Status)
	assert.Empty(t, again.Berths)
	assertSound(t, s, run)
}

func TestHoldRefusesBadRequestsAndClosedRuns(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	bad := map[string]func(*HoldRequest){
		"no passengers":     func(r *HoldRequest) { r.Passengers = nil },
		"five passengers":   func(r *HoldRequest) { r.Passengers = request(run, 0, 1, 5).Passengers },
		"blank name":        func(r *HoldRequest) { r.Passengers[0].Name = " " },
		"backwards journey": func(r *HoldRequest) { r.From, r.To = 3, 3 },
		"beyond the route":  func(r *HoldRequest) { r.To = 7 },
		"no key":            func(r *HoldRequest) { r.IdempotencyKey = "" },
	}
	for name, change := range bad {
		t.Run(name, func(t *testing.T) {
			r := request(run, 0, 2, 1)
			change(&r)
			_, err := s.Hold(t.Context(), r)
			assert.ErrorIs(t, err, ErrInvalid)
		})
	}
	_, err := s.Hold(t.Context(), request(uuid.New(), 0, 2, 1))
	assert.ErrorIs(t, err, ErrNotFound)

	for name, change := range map[string]string{
		"not open yet": `UPDATE runs SET opens_at = now() + interval '1 minute' WHERE id = $1`,
		"closed":       `UPDATE runs SET closes_at = now() WHERE id = $1`,
		"charted":      `UPDATE runs SET charted_at = now() WHERE id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			run := newRun(t, s)
			_, err := db.Exec(t.Context(), change, run)
			require.NoError(t, err)
			_, err = s.Hold(t.Context(), request(run, 0, 2, 1))
			assert.ErrorIs(t, err, ErrNotOpen)
		})
	}
}

func TestReleaseTwiceFreesOnce(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 1)
	r := request(run, 0, 6, 1)
	b := hold(t, s, r)

	_, err := s.Release(t.Context(), b.ID, uuid.New())
	assert.ErrorIs(t, err, ErrNotFound)
	for range 2 {
		b, err = s.Release(t.Context(), b.ID, r.UserID)
		require.NoError(t, err)
		assert.Equal(t, Released, b.Status)
	}
	next := hold(t, s, request(run, 0, 6, 1))
	// Releasing again must not touch the berth's new owner.
	_, err = s.Release(t.Context(), b.ID, r.UserID)
	require.NoError(t, err)
	still, err := s.Get(t.Context(), next.ID, next.UserID)
	require.NoError(t, err)
	assert.Equal(t, []string{"B1-1"}, still.Berths)

	var events int
	require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*) FROM run_events WHERE run_id = $1`, run).Scan(&events))
	assert.Equal(t, 3, events, "hold, release, hold")
	assertSound(t, s, run)
}

// ExpireDue covers every run in the database, so these tests look at their own
// bookings instead of the number it returns.
func TestExpiryWaitsForTheHiddenAllowance(t *testing.T) {
	s := newStore(t, func(r *Rules) { r.PayWindow, r.SettleGrace = 0, 400*time.Millisecond })
	run := newRun(t, s)
	b := hold(t, s, request(run, 0, 6, 1))

	_, err := s.ExpireDue(t.Context())
	require.NoError(t, err)
	b, err = s.Get(t.Context(), b.ID, b.UserID)
	require.NoError(t, err)
	assert.Equal(t, Held, b.Status, "pay_by has passed but the hold has not ended")

	time.Sleep(450 * time.Millisecond)
	var wg sync.WaitGroup
	for range 4 { // replicas sweeping together
		wg.Go(func() {
			_, err := s.ExpireDue(context.Background())
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	b, err = s.Get(t.Context(), b.ID, b.UserID)
	require.NoError(t, err)
	assert.Equal(t, Expired, b.Status)
	assert.Empty(t, b.Berths)
	assertSound(t, s, run) // the replay fails if a hold expired twice
}

// A request that waited for the lock must be judged by the time it got it.
func TestClosingTimeIsCheckedAfterTheLockWait(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	_, err := db.Exec(t.Context(), `UPDATE runs SET closes_at = clock_timestamp() + interval '300 milliseconds' WHERE id = $1`, run)
	require.NoError(t, err)

	tx, err := db.Begin(t.Context())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), `SELECT 1 FROM runs WHERE id = $1 FOR UPDATE`, run)
	require.NoError(t, err)
	result := make(chan error, 1)
	go func() {
		_, err := s.Hold(context.Background(), request(run, 0, 6, 1))
		result <- err
	}()
	time.Sleep(500 * time.Millisecond)
	require.NoError(t, tx.Commit(t.Context()))
	assert.ErrorIs(t, <-result, ErrNotOpen)
}

func TestContentionNeverSellsABerthTwice(t *testing.T) {
	s := newStore(t, func(r *Rules) { r.PayWindow, r.SettleGrace = 0, 50*time.Millisecond })
	run := newRun(t, s)
	keepBerths(t, run, 24)

	stop := make(chan struct{})
	var sweeper sync.WaitGroup
	sweeper.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				if _, err := s.ExpireDue(context.Background()); err != nil {
					t.Errorf("expire: %v", err)
				}
			}
		}
	})

	var held, refused, released atomic.Int64
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			for range 25 {
				from := rand.IntN(6)
				r := request(run, from, from+1+rand.IntN(6-from), 1+rand.IntN(4))
				b, err := s.Hold(context.Background(), r)
				switch {
				case errors.Is(err, ErrNoBerths):
					refused.Add(1)
				case err != nil:
					t.Errorf("hold: %v", err)
				default:
					held.Add(1)
					if rand.IntN(4) == 0 {
						b, err = s.Release(context.Background(), b.ID, r.UserID)
						if err != nil {
							t.Errorf("release: %v", err)
						} else if b.Status == Released {
							released.Add(1)
						}
					}
				}
			}
		})
	}
	wg.Wait()
	close(stop)
	sweeper.Wait()

	t.Logf("held %d, refused %d, released %d", held.Load(), refused.Load(), released.Load())
	assert.NotZero(t, held.Load())
	assert.NotZero(t, refused.Load(), "the test must create a shortage")
	assert.NotZero(t, released.Load())
	assertSound(t, s, run)
}

func TestAgentsWaitForTheirWindow(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s) // opened an hour ago
	r := request(run, 0, 1, 1)
	r.UserID = newUser("agent")
	_, err := db.Exec(t.Context(), `UPDATE runs SET opens_at = now() - interval '29 minutes' WHERE id = $1`, run)
	require.NoError(t, err)
	_, err = s.Hold(t.Context(), r)
	assert.ErrorIs(t, err, ErrAgentWindow)
	hold(t, s, request(run, 0, 1, 1)) // people are not held back

	_, err = db.Exec(t.Context(), `UPDATE runs SET opens_at = now() - interval '30 minutes' WHERE id = $1`, run)
	require.NoError(t, err)
	hold(t, s, r)
}

func TestOneAddressCannotLockUpATrain(t *testing.T) {
	s := newStore(t, func(r *Rules) {
		r.PayWindow, r.SettleGrace = 0, 300*time.Millisecond
		r.MaxLivePerClient, r.MaxExpiredPerClient = 2, 2
	})
	run := newRun(t, s)
	from := func(client string) HoldRequest {
		r := request(run, 0, 1, 1)
		r.Client = []byte(client)
		return r
	}
	hold(t, s, from("a"))
	hold(t, s, from("a"))
	_, err := s.Hold(t.Context(), from("a"))
	assert.ErrorIs(t, err, ErrTooManyHolds)
	hold(t, s, from("b"))

	time.Sleep(350 * time.Millisecond)
	_, err = s.ExpireDue(t.Context())
	require.NoError(t, err)
	_, err = s.Hold(t.Context(), from("a"))
	assert.ErrorIs(t, err, ErrTooManyHolds, "two holds expired, so this address waits")
	hold(t, s, from("b"))
}

func TestPoolIsWarmAndLeavesNothingBehind(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.EnsureDemoRuns(t.Context(), "fakepay")) // the demo train exists
	pool, err := OpenPool(t.Context(), os.Getenv("TEST_DATABASE_URL"), 3)
	require.NoError(t, err)
	defer pool.Close()
	assert.EqualValues(t, 3, pool.Stat().TotalConns())
	var left int
	require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE display_name = 'Warm'`).Scan(&left))
	assert.Zero(t, left)
	var plans int
	require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_prepared_statements WHERE generic_plans > 0`).Scan(&plans))
	assert.NotZero(t, plans, "the connection has reusable plans")
}

// The schema refuses each kind of bad data with no help from Go.
func TestDatabaseRefusesBadRows(t *testing.T) {
	s := newStore(t)
	run, other := newRun(t, s), newRun(t, s)
	a := hold(t, s, request(run, 0, 3, 1))
	b := hold(t, s, request(run, 1, 4, 1))

	tests := []struct {
		name, constraint, sql string
		args                  []any
	}{
		{"overlap on one berth", "berth_never_double_sold",
			`UPDATE allocations SET berth_id = (SELECT berth_id FROM allocations WHERE booking_id = $1) WHERE booking_id = $2`, []any{a.ID, b.ID}},
		{"ticket loses its berth", "booking_has_its_berths",
			`UPDATE allocations SET active = false WHERE booking_id = $1`, []any{a.ID}},
		{"allocation deleted", "booking_has_its_berths",
			`DELETE FROM allocations WHERE booking_id = $1`, []any{a.ID}},
		{"ended booking keeps its berth", "booking_has_its_berths",
			`UPDATE bookings SET status = 'released' WHERE id = $1`, []any{a.ID}},
		{"passenger without a berth", "booking_has_its_passengers",
			`INSERT INTO passengers (id, booking_id, name, age, gender) VALUES (gen_random_uuid(), $1, 'Extra', 30, 'X')`, []any{a.ID}},
		{"two berths for one passenger", "allocations_one_berth_per_passenger",
			`INSERT INTO allocations (run_id, booking_id, passenger_id, berth_id, legs)
			 SELECT run_id, booking_id, passenger_id, (SELECT id FROM berths WHERE run_id = $2 AND number = 60), legs
			 FROM allocations WHERE booking_id = $1`, []any{a.ID, run}},
		{"berth from another run", "allocations_berth_id_run_id_fkey",
			`UPDATE allocations SET berth_id = (SELECT id FROM berths WHERE run_id = $2 AND number = 60) WHERE booking_id = $1`, []any{a.ID, other}},
		{"another booking's passenger", "allocations_passenger_id_booking_id_fkey",
			`UPDATE allocations SET active = false, passenger_id = (SELECT passenger_id FROM allocations WHERE booking_id = $2) WHERE booking_id = $1`, []any{a.ID, b.ID}},
		{"different legs from the booking", "allocations_booking_id_run_id_legs_fkey",
			`UPDATE allocations SET legs = '[0,2)' WHERE booking_id = $1`, []any{a.ID}},
		{"journey beyond the route", "legs_within_route",
			`UPDATE bookings SET legs = '[0,9)' WHERE id = $1`, []any{a.ID}},
		{"unbounded journey", "legs_within_route",
			`UPDATE bookings SET legs = '[0,)' WHERE id = $1`, []any{a.ID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := db.Exec(t.Context(), tt.sql, tt.args...)
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, tt.constraint, pgErr.ConstraintName)
		})
	}
	assertSound(t, s, run)
}

// Proves Audit can fail: with the guards off, it must see the damage.
func TestAuditSeesDamageWhenTheGuardsAreOff(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 1)
	hold(t, s, request(run, 0, 6, 1))

	tx, err := db.Begin(t.Context())
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	// Deferred triggers never fire, because this transaction never commits.
	_, err = tx.Exec(t.Context(), `UPDATE allocations SET active = false WHERE run_id = $1`, run)
	require.NoError(t, err)
	second := uuid.New()
	passenger := uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO bookings (id, run_id, leg_count, user_id, legs, party_size, status, fare_paise, pay_by, hold_expires_at, idempotency_key, request_hash)
		  SELECT $2, run_id, leg_count, $3, legs, 1, 'booked', 1, now(), now(), 'x', '' FROM bookings WHERE run_id = $1`, []any{run, second, newUser("person")}},
		{`INSERT INTO passengers (id, booking_id, name, age, gender) VALUES ($1, $2, 'Second', 30, 'X')`, []any{passenger, second}},
		{`INSERT INTO allocations (run_id, booking_id, passenger_id, berth_id, legs)
		  SELECT run_id, $2, $3, berth_id, legs FROM allocations WHERE run_id = $1`, []any{run, second, passenger}},
	} {
		_, err = tx.Exec(t.Context(), q.sql, q.args...)
		require.NoError(t, err)
	}
	a, err := audit(t.Context(), tx, run)
	require.NoError(t, err)
	assert.Equal(t, Audit{DoubleSold: 1, WithoutBerths: 1, Unpaid: 1}, a)
}
