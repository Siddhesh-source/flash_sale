package booking

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ordered holds a berth, accepts the terms and saves an order for it.
func ordered(t *testing.T, s *Store, run uuid.UUID) (Booking, Order) {
	t.Helper()
	b := hold(t, s, request(run, 0, 6, 1))
	o, err := s.AcceptTerms(t.Context(), b.ID, b.UserID, TermsVersion)
	require.NoError(t, err)
	require.Empty(t, o.ProviderID)
	o.ProviderID = "order_" + uuid.NewString()
	o, err = s.SaveOrder(t.Context(), o)
	require.NoError(t, err)
	return b, o
}

func paymentFor(o Order) Payment {
	return Payment{Provider: o.Provider, ID: "pay_" + uuid.NewString(), OrderID: o.ProviderID, AmountPaise: o.AmountPaise, Currency: Currency}
}

func moneyOf(t *testing.T, s *Store, b Booking) Money {
	t.Helper()
	m, err := s.MoneyFor(t.Context(), b.ID)
	require.NoError(t, err)
	return m[b.ID]
}

func statusOf(t *testing.T, s *Store, b Booking) Booking {
	t.Helper()
	b, err := s.Get(t.Context(), b.ID, b.UserID)
	require.NoError(t, err)
	return b
}

// expire ends a hold as if its time had run out.
func expire(t *testing.T, s *Store, b Booking) {
	t.Helper()
	_, err := db.Exec(t.Context(), `UPDATE bookings SET pay_by = now(), hold_expires_at = now() WHERE id = $1`, b.ID)
	require.NoError(t, err)
	_, err = s.ExpireDue(t.Context())
	require.NoError(t, err)
	require.Equal(t, Expired, statusOf(t, s, b).Status)
}

func TestCaptureInEveryState(t *testing.T) {
	s := newStore(t)
	for name, tc := range map[string]struct {
		before  func(*testing.T, Booking, Order)
		change  func(*Payment)
		status  Status
		money   string
		history int // revisions this run ends with
	}{
		"held": {status: Booked, money: "paid", history: 2},
		"after a failure": {before: func(t *testing.T, _ Booking, o Order) {
			require.NoError(t, s.PaymentFailed(t.Context(), paymentFor(o)))
		}, status: Booked, money: "paid", history: 2},
		"released": {before: func(t *testing.T, b Booking, _ Order) {
			_, err := s.Release(t.Context(), b.ID, b.UserID)
			require.NoError(t, err)
		}, status: Released, money: "refunding", history: 2},
		"expired":            {before: func(t *testing.T, b Booking, _ Order) { expire(t, s, b) }, status: Expired, money: "refunding", history: 2},
		"wrong amount":       {change: func(p *Payment) { p.AmountPaise-- }, status: Held, money: "review", history: 1},
		"wrong currency":     {change: func(p *Payment) { p.Currency = "USD" }, status: Held, money: "review", history: 1},
		"already returned":   {change: func(p *Payment) { p.AlreadyRefunded = true }, status: Held, money: "review", history: 1},
		"mismatch when over": {before: func(t *testing.T, b Booking, _ Order) { expire(t, s, b) }, change: func(p *Payment) { p.AmountPaise-- }, status: Expired, money: "review", history: 2},
	} {
		t.Run(name, func(t *testing.T) {
			run := newRun(t, s)
			b, o := ordered(t, s, run)
			if tc.before != nil {
				tc.before(t, b, o)
			}
			p := paymentFor(o)
			if tc.change != nil {
				tc.change(&p)
			}
			for range 3 { // a repeat changes nothing
				require.NoError(t, s.Settle(t.Context(), p))
			}
			require.NoError(t, s.PaymentFailed(t.Context(), p), "a late failure report changes nothing")

			got := statusOf(t, s, b)
			assert.Equal(t, tc.status, got.Status)
			assert.Equal(t, tc.status == Booked, got.PNR != "")
			m := moneyOf(t, s, b)
			assert.Equal(t, tc.money, m.State)
			assert.Equal(t, p.ID, m.Reference)
			var revision int
			require.NoError(t, db.QueryRow(t.Context(), `SELECT revision FROM runs WHERE id = $1`, run).Scan(&revision))
			assert.Equal(t, tc.history, revision)
			assertSound(t, s, run)
		})
	}
}

func TestSamePaymentFailsThenIsCaptured(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	b, o := ordered(t, s, run)
	p := paymentFor(o)
	require.NoError(t, s.PaymentFailed(t.Context(), p))
	assert.Equal(t, "failed", moneyOf(t, s, b).State)
	assert.Equal(t, Held, statusOf(t, s, b).Status, "a failed attempt keeps the berths")
	require.NoError(t, s.Settle(t.Context(), p))
	assert.Equal(t, Booked, statusOf(t, s, b).Status)
	assert.Equal(t, "paid", moneyOf(t, s, b).State)
}

func TestSecondCaptureIsRefunded(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	b, o := ordered(t, s, run)
	first, second := paymentFor(o), paymentFor(o)
	require.NoError(t, s.Settle(t.Context(), first))
	pnr := statusOf(t, s, b).PNR
	require.NoError(t, s.Settle(t.Context(), second))
	got := statusOf(t, s, b)
	assert.Equal(t, Booked, got.Status)
	assert.Equal(t, pnr, got.PNR)
	m := moneyOf(t, s, b)
	assert.Equal(t, first.ID, m.Reference)
	require.NotNil(t, m.ExtraRefund)
	assert.Equal(t, second.ID, m.ExtraRefund.Reference)
	assertSound(t, s, run)
}

func TestTwoOrdersAtOnceShowOne(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	b := hold(t, s, request(run, 0, 6, 1))
	var wg sync.WaitGroup
	shown, made := make([]Order, 8), make([]string, 8)
	for i := range shown {
		made[i] = "order_" + uuid.NewString()
		wg.Go(func() {
			o, err := s.AcceptTerms(context.Background(), b.ID, b.UserID, TermsVersion)
			if assert.NoError(t, err) {
				o.ProviderID = made[i]
				shown[i], err = s.SaveOrder(context.Background(), o)
				assert.NoError(t, err)
			}
		})
	}
	wg.Wait()
	for _, o := range shown {
		assert.Equal(t, shown[0].ProviderID, o.ProviderID)
	}
	// Money on an order that lost still counts, once.
	for _, id := range made {
		p := paymentFor(shown[0])
		p.OrderID = id
		require.NoError(t, s.Settle(t.Context(), p))
	}
	assert.Equal(t, Booked, statusOf(t, s, b).Status)
	var refunds int
	require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*) FROM refunds r JOIN payments p ON p.id = r.payment_id
		WHERE p.booking_id = $1`, b.ID).Scan(&refunds))
	assert.Equal(t, len(made)-1, refunds)
	assertSound(t, s, run)
}

// The hold's deadline and the money arrive together. Either may win, but the
// result is always a ticket, or a free berth with a refund.
func TestCaptureRacesExpiry(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	seen := map[Status]int{}
	for range 40 {
		b, o := ordered(t, s, run)
		_, err := db.Exec(t.Context(), `UPDATE bookings SET pay_by = now(), hold_expires_at = now() WHERE id = $1`, b.ID)
		require.NoError(t, err)
		p := paymentFor(o)
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { assert.NoError(t, s.Settle(context.Background(), p)) })
			wg.Go(func() { _, err := s.ExpireDue(context.Background()); assert.NoError(t, err) })
		}
		wg.Wait()
		got := statusOf(t, s, b)
		seen[got.Status]++
		want := map[Status]string{Booked: "paid", Expired: "refunding"}[got.Status]
		require.Equal(t, want, moneyOf(t, s, b).State, got.Status)
	}
	t.Log(seen)
	assertSound(t, s, run)
}

func TestNoPaymentStartsTooLateOrWithoutConsent(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	b := hold(t, s, request(run, 0, 6, 1))
	_, err := s.AcceptTerms(t.Context(), b.ID, b.UserID, "")
	assert.ErrorIs(t, err, ErrTerms)
	_, err = s.AcceptTerms(t.Context(), b.ID, uuid.New(), TermsVersion)
	assert.ErrorIs(t, err, ErrNotFound)

	setPayBy := func(left time.Duration) {
		_, err := db.Exec(t.Context(), `UPDATE bookings SET pay_by = clock_timestamp() + make_interval(secs => $2) WHERE id = $1`, b.ID, left.Seconds())
		require.NoError(t, err)
	}
	setPayBy(59 * time.Second)
	_, err = s.AcceptTerms(t.Context(), b.ID, b.UserID, TermsVersion)
	assert.ErrorIs(t, err, ErrPaymentClosed)
	setPayBy(70 * time.Second)
	_, err = s.AcceptTerms(t.Context(), b.ID, b.UserID, TermsVersion)
	assert.NoError(t, err)
	_, err = s.Release(t.Context(), b.ID, b.UserID)
	require.NoError(t, err)
	_, err = s.AcceptTerms(t.Context(), b.ID, b.UserID, TermsVersion)
	assert.ErrorIs(t, err, ErrPaymentClosed)
}

func TestReviewsEndByHand(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	review := func(p Payment) uuid.UUID {
		require.NoError(t, s.Settle(t.Context(), p))
		var id uuid.UUID
		require.NoError(t, db.QueryRow(t.Context(), `SELECT id FROM payments WHERE provider_payment_id = $1 AND disposition = 'review'`, p.ID).Scan(&id))
		return id
	}
	wrong := func(o Order) Payment { p := paymentFor(o); p.AmountPaise--; return p }

	accepted, o := ordered(t, s, run)
	id := review(wrong(o))
	require.NoError(t, s.ResolveReview(t.Context(), id, true, "operator"))
	require.NoError(t, s.ResolveReview(t.Context(), id, false, "operator"), "a finished review stays finished")
	assert.Equal(t, Booked, statusOf(t, s, accepted).Status)
	assert.Equal(t, "paid", moneyOf(t, s, accepted).State)

	late, o := ordered(t, s, run)
	id2 := review(wrong(o))
	expire(t, s, late)
	assert.ErrorIs(t, s.ResolveReview(t.Context(), id2, true, "operator"), ErrCannotAccept)
	require.NoError(t, s.ResolveReview(t.Context(), id2, false, "operator"))
	assert.Equal(t, "refunding", moneyOf(t, s, late).State)

	stranger := Payment{Provider: "fakepay", ID: "pay_" + uuid.NewString(), OrderID: "order_nobody_knows", AmountPaise: 500, Currency: Currency}
	id3 := review(stranger)
	assert.ErrorIs(t, s.ResolveReview(t.Context(), id3, true, "operator"), ErrCannotAccept)
	require.NoError(t, s.ResolveReview(t.Context(), id3, false, "operator"))

	var audited int
	require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*) FROM operator_actions WHERE subject = ANY ($1)`,
		[]string{"payment " + id.String(), "payment " + id2.String(), "payment " + id3.String()}).Scan(&audited))
	assert.Equal(t, 3, audited)
	_, err := db.Exec(t.Context(), `DELETE FROM operator_actions`)
	assert.Error(t, err)
	assertSound(t, s, run)
}

func TestDatabaseRefusesImpossibleMoney(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	b, o := ordered(t, s, run)
	p := paymentFor(o)
	require.NoError(t, s.Settle(t.Context(), p))
	for name, q := range map[string]string{
		"refunds_payment_id_key":       `INSERT INTO refunds (payment_id, payment_paise, amount_paise) SELECT id, amount_paise, 1 FROM payments WHERE provider_payment_id = $1 UNION ALL SELECT id, amount_paise, 1 FROM payments WHERE provider_payment_id = $1`,
		"refund_within_payment":        `INSERT INTO refunds (payment_id, payment_paise, amount_paise) SELECT id, amount_paise, amount_paise + 1 FROM payments WHERE provider_payment_id = $1`,
		"refunds_payment_id_payment_p": `INSERT INTO refunds (payment_id, payment_paise, amount_paise) SELECT id, amount_paise + 1, amount_paise + 1 FROM payments WHERE provider_payment_id = $1`,
		"captured_money_has_a_place":   `UPDATE payments SET disposition = NULL WHERE provider_payment_id = $1`,
		"payments_one_per_ticket":      `INSERT INTO payments (order_id, booking_id, provider, provider_payment_id, amount_paise, currency, status, disposition) SELECT order_id, booking_id, provider, provider_payment_id || 'x', amount_paise, currency, status, disposition FROM payments WHERE provider_payment_id = $1`,
	} {
		_, err := db.Exec(t.Context(), q, p.ID)
		assert.ErrorContains(t, err, name, name)
	}
	assert.Equal(t, Booked, statusOf(t, s, b).Status)
}
