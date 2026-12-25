package rush

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/cashier"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakepay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/razorpay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var db *pgxpool.Pool

// There is one current rush per database, so these tests need their own.
func TestMain(m *testing.M) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("CI") != "" {
			log.Fatal("TEST_DATABASE_URL must be set in CI")
		}
		os.Exit(m.Run())
	}
	os.Exit(func() int {
		address, drop, err := testdb.Create(context.Background(), base)
		if err != nil {
			log.Fatal(err)
		}
		if db, err = pgxpool.New(context.Background(), address); err != nil {
			log.Fatal(err)
		}
		defer func() {
			db.Close()
			if err := drop(); err != nil {
				log.Print(err)
			}
		}()
		return m.Run()
	}())
}

type stage struct {
	Crowd
	provider *fakepay.Server
	hooks    chan string // the body of every webhook that arrived
}

func newStage(t *testing.T) stage {
	t.Helper()
	if db == nil {
		t.Skip("TEST_DATABASE_URL not set")
	}
	_, err := db.Exec(t.Context(), `TRUNCATE runs, users, payment_events CASCADE`)
	require.NoError(t, err)
	s := stage{hooks: make(chan string, 10_000)}
	s.Store = booking.New(db, booking.RushRules())
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.hooks <- string(body)
		if err := s.Cashier.Receive(r.Context(), "fakepay", r.Header.Get("X-Razorpay-Signature"), r.Header.Get("X-Razorpay-Event-Id"), body); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(hook.Close)
	s.provider = fakepay.New(fakepay.Config{KeySecret: "key secret", WebhookSecret: "hook secret", WebhookURL: hook.URL, RefundDelay: 10 * time.Millisecond})
	t.Cleanup(s.provider.Close)
	front := httptest.NewServer(s.provider)
	t.Cleanup(front.Close)
	s.Bank, err = razorpay.New(razorpay.Config{Name: "fakepay", URL: front.URL, KeyID: fakepay.KeyID, KeySecret: "key secret", WebhookSecrets: []string{"hook secret"}})
	require.NoError(t, err)
	s.Cashier = cashier.New(s.Store, s.Bank)
	return s
}

// openNow announces a rush and skips the wait before it opens.
func (s stage) openNow(t *testing.T) uuid.UUID {
	t.Helper()
	id, opensIn, err := s.Store.NextRush(t.Context())
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, id)
	require.Positive(t, opensIn)
	_, err = db.Exec(t.Context(), `UPDATE runs SET opens_at = now() - interval '1 second' WHERE id = $1`, id)
	require.NoError(t, err)
	return id
}

func (s stage) visitorRun(t *testing.T) uuid.UUID {
	t.Helper()
	id, err := s.Store.CreateRun(t.Context(), booking.NewRun{OriginDate: time.Now(), Class: booking.Sleeper, Provider: "fakepay", Coaches: 1,
		OpensAt: time.Now().Add(-time.Hour), ChartAt: time.Now().Add(6 * time.Hour)})
	require.NoError(t, err)
	return id
}

func request(run, user uuid.UUID, bot bool) booking.HoldRequest {
	return booking.HoldRequest{RunID: run, UserID: user, From: 0, To: 6, IdempotencyKey: uuid.NewString(), Simulated: bot,
		Passengers: []booking.Passenger{{Name: "Test", Age: 30, Gender: "X"}}}
}

// Every fault at once, on the crowd only: nothing is sold twice, no payment
// is lost, and a visitor who pays the same provider notices nothing.
func TestCrowdWithEveryFault(t *testing.T) {
	s := newStage(t)
	s.Bots = 250
	run, visitors := s.openNow(t), s.visitorRun(t)
	require.NoError(t, s.Store.SetFaults(t.Context(), booking.Faults{LoseWebhooks: true, RepeatWebhooks: true, DelayWebhooks: true, FailPayments: true}, "test"))
	ctx, stop := context.WithCancel(t.Context())
	var work sync.WaitGroup
	defer work.Wait()
	defer stop()
	work.Go(func() { s.Cashier.Run(ctx) })
	work.Go(func() {
		for ctx.Err() == nil {
			_, err := s.Store.ExpireDue(ctx)
			if ctx.Err() == nil {
				assert.NoError(t, err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	})
	work.Go(func() { _ = s.Attack(ctx, run, 0, 2*time.Second) /* ends with ctx */ })

	people, err := s.Store.Bots(t.Context(), 1)
	require.NoError(t, err)
	b, err := s.Store.Hold(t.Context(), request(visitors, people[0], false))
	require.NoError(t, err)
	checkout, err := s.Cashier.Start(t.Context(), b.ID, b.UserID, booking.TermsVersion)
	require.NoError(t, err)
	receipt, problem := s.provider.Pay(checkout.OrderID, true)
	require.Empty(t, problem)
	select {
	case body := <-s.hooks: // the bots' webhooks are all lost, so this is the visitor's
		assert.Contains(t, body, receipt.PaymentID)
	case <-time.After(5 * time.Second):
		t.Error("the visitor's webhook was lost")
	}

	var proof booking.Proof
	require.Eventually(t, func() bool {
		proof, err = s.Store.Proof(t.Context(), run)
		return assert.NoError(t, err) && proof.Attempts == s.Bots && proof.Paid > 20 && proof.Confirming == 0
	}, 40*time.Second, 200*time.Millisecond)
	t.Logf("%+v", proof)
	assert.Empty(t, s.hooks)
	assert.Zero(t, proof.DoubleSold)
	assert.Zero(t, proof.Lost)
	assert.Positive(t, proof.NoBerth)
	assert.Equal(t, proof.Paid, proof.Tickets+proof.Waiting+proof.Returned+proof.InReview)
	audit, err := s.Store.Audit(t.Context(), run)
	require.NoError(t, err)
	assert.Equal(t, booking.Audit{}, audit)

	// A payment nobody told us about must show, first as open and then as lost.
	require.NoError(t, s.Store.RushPaid(t.Context(), run, "pay_unheard_of"))
	proof, err = s.Store.Proof(t.Context(), run)
	require.NoError(t, err)
	assert.Equal(t, 1, proof.Confirming)
	_, err = db.Exec(t.Context(), `UPDATE rush_payments SET paid_at = now() - interval '3 minutes' WHERE provider_payment_id = 'pay_unheard_of'`)
	require.NoError(t, err)
	proof, err = s.Store.Proof(t.Context(), run)
	require.NoError(t, err)
	assert.Equal(t, 1, proof.Lost)
}

func TestFaultsAndRestartsNeverTouchVisitors(t *testing.T) {
	s := newStage(t)
	visitors := s.visitorRun(t)
	_, err := db.Exec(t.Context(), `INSERT INTO rushes (run_id, next_at) VALUES ($1, now())`, visitors)
	assert.ErrorContains(t, err, "foreign key", "the schema refuses faults on a visitor run")
	assert.ErrorIs(t, s.Store.SetFaults(t.Context(), booking.Faults{PauseExpiry: true}, "test"), booking.ErrNoRush)

	run := s.openNow(t)
	require.NoError(t, s.Store.SetFaults(t.Context(), booking.Faults{PauseExpiry: true}, "test"))
	users, err := s.Store.Bots(t.Context(), 2)
	require.NoError(t, err)
	held, err := s.Store.Hold(t.Context(), request(run, users[0], true))
	require.NoError(t, err)
	kept, err := s.Store.Hold(t.Context(), request(visitors, users[0], false))
	require.NoError(t, err)
	_, err = s.Store.Hold(t.Context(), request(run, users[1], false))
	assert.ErrorIs(t, err, booking.ErrNotOpen, "a person cannot book on a rush run")
	_, err = s.Store.Hold(t.Context(), request(visitors, users[1], true))
	assert.ErrorIs(t, err, booking.ErrNotOpen, "a bot cannot book on a visitor run")

	_, err = db.Exec(t.Context(), `UPDATE bookings SET pay_by = now() - interval '2 seconds', hold_expires_at = now() - interval '1 second'`)
	require.NoError(t, err)
	n, err := s.Store.ExpireDue(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	status := func(b booking.Booking) booking.Status {
		now, err := s.Store.Get(t.Context(), b.ID, b.UserID)
		require.NoError(t, err)
		return now.Status
	}
	assert.Equal(t, booking.Held, status(held), "expiry is paused here")
	assert.Equal(t, booking.Expired, status(kept), "and works as always for visitors")

	require.NoError(t, s.Store.RestartRush(t.Context(), "test"))
	charted, err := s.Store.ChartDue(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, charted)
	assert.Equal(t, booking.Expired, status(held), "a chart ends every hold")
	runs, err := s.Store.Runs(t.Context())
	require.NoError(t, err)
	require.Len(t, runs, 1, "rush runs are not offered to visitors")
	assert.Equal(t, visitors, runs[0].ID)
	assert.Equal(t, "open", runs[0].Status)

	next := s.openNow(t)
	assert.NotEqual(t, run, next)
	faults, err := s.Store.RushFaults(t.Context(), next)
	require.NoError(t, err)
	assert.Equal(t, booking.Faults{}, faults, "a new rush starts without faults")
}

func TestOneRushAtATime(t *testing.T) {
	s := newStage(t)
	made := make(chan uuid.UUID, 20)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			id, _, err := s.Store.NextRush(context.Background())
			assert.NoError(t, err)
			if id != uuid.Nil {
				made <- id
			}
		})
	}
	wg.Wait()
	assert.Len(t, made, 1)
}

func TestDoubleSellIsRefusedAndLeavesNothing(t *testing.T) {
	s := newStage(t)
	run := s.openNow(t)
	users, err := s.Store.Bots(t.Context(), 1)
	require.NoError(t, err)
	_, err = s.Store.TryDoubleSell(t.Context(), run, "B1", 1)
	assert.ErrorIs(t, err, booking.ErrNothingBooked)
	b, err := s.Store.Hold(t.Context(), request(run, users[0], true))
	require.NoError(t, err)
	checkout, err := s.Cashier.Start(t.Context(), b.ID, b.UserID, booking.TermsVersion)
	require.NoError(t, err)
	_, problem := s.provider.Pay(checkout.OrderID, true)
	require.Empty(t, problem)
	require.Eventually(t, func() bool {
		assert.NoError(t, s.Cashier.Work(t.Context()))
		now, err := s.Store.Get(t.Context(), b.ID, b.UserID)
		return err == nil && now.Status == booking.Booked
	}, 5*time.Second, 50*time.Millisecond)

	count := func() (n int) {
		require.NoError(t, db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM bookings)
			+ (SELECT count(*) FROM passengers) + (SELECT count(*) FROM allocations) + (SELECT sum(revision) FROM runs)`).Scan(&n))
		return n
	}
	before := count()
	d, err := s.Store.TryDoubleSell(t.Context(), run, "B1", 1)
	require.NoError(t, err)
	assert.True(t, d.Refused)
	assert.Equal(t, "berth_never_double_sold", d.Constraint)
	assert.Equal(t, before, count())

	// Without the constraint it must say so, or the button proves nothing.
	_, err = db.Exec(t.Context(), `ALTER TABLE allocations DROP CONSTRAINT berth_never_double_sold`)
	require.NoError(t, err)
	d, err = s.Store.TryDoubleSell(t.Context(), run, "B1", 1)
	require.NoError(t, err)
	assert.False(t, d.Refused)
	assert.Equal(t, before, count())
	_, err = db.Exec(t.Context(), `ALTER TABLE allocations ADD CONSTRAINT berth_never_double_sold
		EXCLUDE USING gist (berth_id WITH =, legs WITH &&) WHERE (active)`)
	require.NoError(t, err)
}

func TestVisitorsAlwaysFindARunWithRoom(t *testing.T) {
	s := newStage(t)
	runs := func() []booking.Run {
		require.NoError(t, s.Store.EnsureDemoRuns(t.Context(), "fakepay"))
		runs, err := s.Store.Runs(t.Context())
		require.NoError(t, err)
		return runs
	}
	first := runs()
	require.Len(t, first, 8, "four trains in two classes")
	assert.Len(t, runs(), 8)
	_, err := db.Exec(t.Context(), `DELETE FROM berths WHERE run_id = $1 AND number > 3`, first[0].ID)
	require.NoError(t, err)
	full := first[0]
	successor := slices.IndexFunc(runs(), func(r booking.Run) bool {
		return r.Number == full.Number && r.Class == full.Class && r.OriginDate > full.OriginDate
	})
	assert.NotEqual(t, -1, successor, "when a run is almost full, a later date goes on sale")
	assert.Len(t, runs(), 9)
}
