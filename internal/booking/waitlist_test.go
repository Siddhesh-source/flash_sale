package booking

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// buy pays for a booking and returns it as it then is.
func buy(t *testing.T, s *Store, b Booking) Booking {
	t.Helper()
	require.NoError(t, s.Settle(t.Context(), paymentFor(orderOf(t, s, b))))
	return statusOf(t, s, b)
}

func orderOf(t *testing.T, s *Store, b Booking) Order {
	t.Helper()
	o, err := s.SaveOrder(context.Background(), Order{BookingID: b.ID, Provider: "fakepay", ProviderID: "order_" + uuid.NewString(), AmountPaise: b.FarePaise})
	require.NoError(t, err)
	return o
}

func waitlist(r HoldRequest) HoldRequest {
	r.Waitlist = true
	return r
}

func cancel(t *testing.T, s *Store, b Booking) Booking {
	t.Helper()
	q, err := s.CancellationQuote(t.Context(), b.ID, b.UserID)
	require.NoError(t, err)
	b, err = s.Cancel(t.Context(), b.ID, b.UserID, q)
	require.NoError(t, err)
	return b
}

func newsOf(t *testing.T, s *Store, b Booking) []string {
	t.Helper()
	news, err := s.Notifications(t.Context(), b.UserID)
	require.NoError(t, err)
	kinds := []string{}
	for _, n := range news {
		kinds = append(kinds, n.Kind)
	}
	return kinds
}

// chartNow makes a run due and charts it.
func chartNow(t *testing.T, s *Store, run uuid.UUID) {
	t.Helper()
	_, err := db.Exec(t.Context(), `UPDATE runs SET opens_at = now() - interval '2 hours', closes_at = now() - interval '1 hour', chart_at = now() WHERE id = $1`, run)
	require.NoError(t, err)
	_, err = s.ChartDue(t.Context())
	require.NoError(t, err)
}

func TestWaitlistIsForPartiesThatDoNotFit(t *testing.T) {
	s := newStore(t, func(r *Rules) { r.WaitlistPerCoach = 2 })
	run := newRun(t, s)
	keepBerths(t, run, 1)
	_, err := s.Hold(t.Context(), waitlist(request(run, 0, 6, 1)))
	assert.ErrorIs(t, err, ErrBerthsFree)
	hold(t, s, request(run, 0, 3, 1))
	_, err = s.Hold(t.Context(), waitlist(request(run, 3, 6, 1)))
	assert.ErrorIs(t, err, ErrBerthsFree, "the rest of the line is free")

	r := waitlist(request(run, 0, 6, 1))
	first := hold(t, s, r)
	assert.Equal(t, Offered, first.Status)
	assert.Empty(t, first.Berths)
	assert.Zero(t, first.WaitlistNumber, "the number comes with payment")
	assert.Equal(t, first.ID, hold(t, s, r).ID, "a retry gets the same place")
	r.Waitlist = false
	_, err = s.Hold(t.Context(), r)
	assert.ErrorIs(t, err, ErrKeyReused, "asking for berths is a different request")

	second := hold(t, s, waitlist(request(run, 0, 6, 1)))
	_, err = s.Hold(t.Context(), waitlist(request(run, 0, 6, 1)))
	assert.ErrorIs(t, err, ErrWaitlistFull, "unpaid offers count, so nobody pays for a full list")
	av, err := s.Availability(t.Context(), run, 0, 6)
	require.NoError(t, err)
	assert.Equal(t, []int{2, 0}, []int{av.WaitlistAhead, av.WaitlistPlaces})

	expire(t, s, first)
	third := hold(t, s, waitlist(request(run, 0, 6, 1)))
	assert.Equal(t, 1, buy(t, s, third).WaitlistNumber, "numbers follow payment, not asking")
	assert.Equal(t, 2, buy(t, s, second).WaitlistNumber)
	assertSound(t, s, run)
}

func TestFreedBerthsGoToTheNextPartyThatFits(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 2)
	a, b := buy(t, s, hold(t, s, request(run, 0, 6, 1))), buy(t, s, hold(t, s, request(run, 0, 6, 1)))
	pair := buy(t, s, hold(t, s, waitlist(request(run, 0, 6, 2))))
	single := buy(t, s, hold(t, s, waitlist(request(run, 0, 4, 1))))
	unpaid := hold(t, s, waitlist(request(run, 0, 6, 1)))
	assert.Equal(t, []int{1, 2}, []int{pair.WaitlistNumber, single.WaitlistNumber})
	assert.Empty(t, single.PNR)

	assert.Equal(t, Cancelled, cancel(t, s, a).Status)
	got := statusOf(t, s, single)
	assert.Equal(t, Booked, got.Status, "the pair in front does not fit and does not block")
	assert.Equal(t, a.Berths, got.Berths)
	assert.NotEmpty(t, got.PNR)
	assert.Equal(t, []string{"promoted"}, newsOf(t, s, single))
	assert.Equal(t, Waitlisted, statusOf(t, s, pair).Status)
	_, err := s.Hold(t.Context(), request(run, 0, 1, 1))
	assert.ErrorIs(t, err, ErrNoBerths, "a new buyer cannot get in first")

	cancel(t, s, b)
	assert.Equal(t, Waitlisted, statusOf(t, s, pair).Status)
	cancel(t, s, got) // both berths are free now, so the pair fits
	assert.Equal(t, Booked, statusOf(t, s, pair).Status)
	assert.Equal(t, Offered, statusOf(t, s, unpaid).Status, "an unpaid place is not promoted")
	assertSound(t, s, run)
}

func TestReleaseAndExpiryPromoteToo(t *testing.T) {
	s := newStore(t)
	for name, end := range map[string]func(*testing.T, Booking){
		"release": func(t *testing.T, b Booking) {
			_, err := s.Release(t.Context(), b.ID, b.UserID)
			require.NoError(t, err)
		},
		"expiry": func(t *testing.T, b Booking) { expire(t, s, b) },
	} {
		t.Run(name, func(t *testing.T) {
			run := newRun(t, s)
			keepBerths(t, run, 1)
			b := hold(t, s, request(run, 0, 6, 1))
			w := buy(t, s, hold(t, s, waitlist(request(run, 0, 6, 1))))
			end(t, b)
			assert.Equal(t, Booked, statusOf(t, s, w).Status)
			assertSound(t, s, run)
		})
	}
}

func TestCaptureOnTheWaitlist(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 1)
	h := hold(t, s, request(run, 0, 6, 1))

	w := hold(t, s, waitlist(request(run, 0, 6, 1)))
	o := orderOf(t, s, w)
	first, second := paymentFor(o), paymentFor(o)
	for range 2 {
		require.NoError(t, s.Settle(t.Context(), first))
	}
	require.NoError(t, s.Settle(t.Context(), second))
	assert.Equal(t, Waitlisted, statusOf(t, s, w).Status)
	m := moneyOf(t, s, w)
	assert.Equal(t, "paid", m.State)
	require.NotNil(t, m.ExtraRefund, "paying twice gives one of them back")
	assert.Equal(t, w.FarePaise, m.ExtraRefund.AmountPaise)

	released := hold(t, s, waitlist(request(run, 0, 6, 1)))
	o = orderOf(t, s, released)
	_, err := s.Release(t.Context(), released.ID, released.UserID)
	require.NoError(t, err)
	require.NoError(t, s.Settle(t.Context(), paymentFor(o)))
	assert.Equal(t, "refunding", moneyOf(t, s, released).State)
	assert.Equal(t, []string{"payment_refunded"}, newsOf(t, s, released))

	// A berth comes free while the next one is still paying.
	paying := hold(t, s, waitlist(request(run, 0, 3, 1)))
	cancel(t, s, w)
	_, err = s.Release(t.Context(), h.ID, h.UserID)
	require.NoError(t, err)
	assert.Equal(t, Offered, statusOf(t, s, paying).Status)
	assert.Equal(t, Booked, buy(t, s, paying).Status)
	assertSound(t, s, run)
}

func TestCancellationFollowsTheQuote(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 2)
	ticket := buy(t, s, hold(t, s, request(run, 0, 6, 2)))
	w := buy(t, s, hold(t, s, waitlist(request(run, 0, 6, 2))))

	q, err := s.CancellationQuote(t.Context(), w.ID, w.UserID)
	require.NoError(t, err)
	assert.Equal(t, Quote{Status: Waitlisted, RefundPaise: w.FarePaise - 120_00, DeductionPaise: 120_00}, q)
	_, err = s.CancellationQuote(t.Context(), w.ID, ticket.UserID)
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = s.Cancel(t.Context(), w.ID, ticket.UserID, q)
	assert.ErrorIs(t, err, ErrNotFound)

	// The waiting party reads its terms, is promoted, and then cancels.
	tq, err := s.CancellationQuote(t.Context(), ticket.ID, ticket.UserID)
	require.NoError(t, err)
	assert.Equal(t, Quote{Status: Booked, DeductionPaise: ticket.FarePaise}, tq)
	for range 2 { // the second one changes nothing
		got, err := s.Cancel(t.Context(), ticket.ID, ticket.UserID, tq)
		require.NoError(t, err)
		assert.Equal(t, Cancelled, got.Status)
	}
	assert.Equal(t, "paid", moneyOf(t, s, ticket).State, "no refund for a confirmed ticket")
	_, err = s.Cancel(t.Context(), w.ID, w.UserID, q)
	assert.ErrorIs(t, err, ErrBookingChanged)
	assert.Equal(t, Booked, statusOf(t, s, w).Status)

	w2 := buy(t, s, hold(t, s, waitlist(request(run, 0, 6, 1))))
	assert.Equal(t, 2, w2.WaitlistNumber, "a number is never used twice")
	cancel(t, s, w2)
	m := moneyOf(t, s, w2)
	assert.Equal(t, "refunding", m.State)
	assert.Equal(t, w2.FarePaise-60_00, m.AmountPaise)

	unpaid := hold(t, s, waitlist(request(run, 0, 6, 1)))
	_, err = s.CancellationQuote(t.Context(), unpaid.ID, unpaid.UserID)
	assert.ErrorIs(t, err, ErrBookingChanged, "an unpaid place is released instead")
	assertSound(t, s, run)
}

// A waiting party cancels at the moment a berth comes free. It either gets the
// refund it was quoted or keeps the ticket, never a cancelled ticket for nothing.
func TestPromotionRacesCancel(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 1)
	seen := map[Status]int{}
	for i := range 40 {
		blocker := hold(t, s, request(run, 0, 6, 1))
		w := buy(t, s, hold(t, s, waitlist(request(run, 0, 6, 1))))
		q, err := s.CancellationQuote(t.Context(), w.ID, w.UserID)
		require.NoError(t, err)
		var wg sync.WaitGroup
		// Each side starts late in turn, by a little or by enough to lose.
		lag := func(turn int) {
			if i%2 == turn {
				time.Sleep(time.Duration(i%8) * time.Millisecond)
			}
		}
		wg.Go(func() {
			lag(0)
			_, err := s.Release(context.Background(), blocker.ID, blocker.UserID)
			assert.NoError(t, err)
		})
		wg.Go(func() {
			lag(1)
			if _, err := s.Cancel(context.Background(), w.ID, w.UserID, q); err != nil {
				assert.ErrorIs(t, err, ErrBookingChanged)
			}
		})
		wg.Wait()
		got := statusOf(t, s, w)
		seen[got.Status]++
		m := moneyOf(t, s, w)
		if got.Status == Cancelled {
			require.Equal(t, q.RefundPaise, m.AmountPaise)
			require.Equal(t, "refunding", m.State)
		} else {
			require.Equal(t, Booked, got.Status)
			require.Equal(t, "paid", m.State)
			cancel(t, s, got)
		}
	}
	t.Log(seen)
	assert.Len(t, seen, 2, "both orders must happen for this test to mean anything")
	assertSound(t, s, run)
}

func TestChartingSurvivesACrash(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 2)
	ticket := buy(t, s, hold(t, s, request(run, 0, 6, 1)))
	held := hold(t, s, request(run, 0, 6, 1))
	pair := buy(t, s, hold(t, s, waitlist(request(run, 0, 6, 2))))
	single := buy(t, s, hold(t, s, waitlist(request(run, 0, 6, 1))))
	offered := hold(t, s, waitlist(request(run, 0, 6, 1)))
	late := orderOf(t, s, held)
	all := []Booking{ticket, held, pair, single, offered}
	states := func() (out []Status) {
		for _, b := range all {
			out = append(out, statusOf(t, s, b).Status)
		}
		return out
	}
	before := states()

	_, err := s.ChartDue(t.Context()) // may chart old runs of other tests
	require.NoError(t, err)
	assert.Equal(t, before, states(), "not before its time")
	_, err = db.Exec(t.Context(), `UPDATE runs SET opens_at = now() - interval '2 hours', closes_at = now() - interval '1 hour', chart_at = now() WHERE id = $1`, run)
	require.NoError(t, err)

	// The connection dies after all the work and before the commit.
	tx, err := db.Begin(t.Context())
	require.NoError(t, err)
	charted, err := s.chart(t.Context(), tx, run)
	require.NoError(t, err)
	require.True(t, charted)
	_, err = db.Exec(t.Context(), `SELECT pg_terminate_backend($1)`, tx.Conn().PgConn().PID())
	require.NoError(t, err)
	require.Error(t, tx.Commit(t.Context()))
	require.Equal(t, before, states(), "a crash leaves nothing half done")
	assertSound(t, s, run)

	var wg sync.WaitGroup
	for range 4 { // replicas
		wg.Go(func() { _, err := s.ChartDue(context.Background()); assert.NoError(t, err) })
	}
	wg.Wait()
	assert.Equal(t, []Status{Booked, Expired, ChartCancelled, Booked, Expired}, states())
	m := moneyOf(t, s, pair)
	assert.Equal(t, "refunding", m.State)
	assert.Equal(t, pair.FarePaise-120_00, m.AmountPaise)
	assert.Equal(t, []string{"not_confirmed"}, newsOf(t, s, pair))
	assert.Equal(t, []string{"promoted"}, newsOf(t, s, single))

	require.NoError(t, s.Settle(t.Context(), paymentFor(late)))
	assert.Equal(t, "refunding", moneyOf(t, s, held).State, "money after the chart goes back")
	q, err := s.CancellationQuote(t.Context(), ticket.ID, ticket.UserID)
	require.NoError(t, err)
	_, err = s.Cancel(t.Context(), ticket.ID, ticket.UserID, q)
	assert.ErrorIs(t, err, ErrCharted)
	assertSound(t, s, run)
}

// Everyone does everything at once, and then the chart is prepared.
func TestRandomLifeOfARun(t *testing.T) {
	s := newStore(t, func(r *Rules) {
		r.PayWindow, r.SettleGrace = 0, 60*time.Millisecond
		r.WaitlistPerCoach = 60
	})
	run := newRun(t, s)
	keepBerths(t, run, 12)
	ctx := context.Background()
	stop := make(chan struct{})
	var sweeper sync.WaitGroup
	sweeper.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				if _, err := s.ExpireDue(ctx); err != nil {
					t.Errorf("expire: %v", err)
				}
			}
		}
	})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 20 {
				from := rand.IntN(6)
				r := request(run, from, from+1+rand.IntN(6-from), 1+rand.IntN(4))
				b, err := s.Hold(ctx, r)
				if errors.Is(err, ErrNoBerths) {
					r.Waitlist = true
					b, err = s.Hold(ctx, r)
				}
				if errors.Is(err, ErrBerthsFree) || errors.Is(err, ErrWaitlistFull) {
					continue
				}
				if !assert.NoError(t, err) {
					return
				}
				if rand.IntN(5) == 0 {
					continue // never pays
				}
				o, err := s.SaveOrder(ctx, Order{BookingID: b.ID, Provider: "fakepay", ProviderID: "order_" + uuid.NewString(), AmountPaise: b.FarePaise})
				assert.NoError(t, err)
				time.Sleep(time.Duration(rand.IntN(70)) * time.Millisecond)
				assert.NoError(t, s.Settle(ctx, paymentFor(o)))
				if rand.IntN(3) == 0 {
					q, err := s.CancellationQuote(ctx, b.ID, b.UserID)
					if err == nil {
						_, err = s.Cancel(ctx, b.ID, b.UserID, q)
					}
					if err != nil {
						assert.ErrorIs(t, err, ErrBookingChanged)
					}
				}
			}
		})
	}
	wg.Wait()
	close(stop)
	sweeper.Wait()
	assertSound(t, s, run)
	chartNow(t, s, run)
	assertSound(t, s, run)

	rows, err := db.Query(ctx, `SELECT status, count(*) FROM bookings WHERE run_id = $1 GROUP BY 1
		UNION ALL -- also those cancelled later
		SELECT 'booked from waitlist', count(DISTINCT k.id) FROM bookings k JOIN run_events e ON e.run_id = k.run_id,
			jsonb_array_elements(e.changes) c
		WHERE k.run_id = $1 AND k.wl_number IS NOT NULL AND (c->>'booking_id')::uuid = k.id AND c->>'kind' = 'booked'`, run)
	require.NoError(t, err)
	counts := map[string]int{}
	var kind string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&kind, &n}, func() error { counts[kind] = n; return nil })
	require.NoError(t, err)
	t.Log(counts)
	for _, kind := range []string{"booked", "booked from waitlist", "cancelled", "chart_cancelled", "expired"} {
		assert.Positive(t, counts[kind], kind)
	}
	// Every captured payment is kept for a ticket or a cancelled ticket, or goes back.
	var stray int
	require.NoError(t, db.QueryRow(ctx, `SELECT count(*) FROM payments p JOIN bookings k ON k.id = p.booking_id
		LEFT JOIN refunds r ON r.payment_id = p.id WHERE k.run_id = $1 AND r.id IS NULL
		AND NOT (p.disposition = 'ticket' AND k.status IN ('booked', 'cancelled'))`, run).Scan(&stray))
	assert.Zero(t, stray)
}
