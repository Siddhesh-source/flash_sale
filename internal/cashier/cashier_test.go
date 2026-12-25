package cashier

import (
	"context"
	"fmt"
	"io"
	"log"
	mathrand "math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakepay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/razorpay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	keySecret     = "test key secret"
	webhookSecret = "test webhook secret"
)

var db *pgxpool.Pool

// The worker takes whatever is due, so these tests need a database that no
// other package writes to.
func TestMain(m *testing.M) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("CI") != "" {
			log.Fatal("TEST_DATABASE_URL must be set in CI")
		}
		os.Exit(m.Run())
	}
	os.Exit(func() int {
		ctx := context.Background()
		must := func(err error) {
			if err != nil {
				log.Fatal(err)
			}
		}
		address, drop, err := testdb.Create(ctx, base)
		must(err)
		db, err = pgxpool.New(ctx, address)
		must(err)
		defer func() {
			db.Close()
			must(drop())
		}()
		return m.Run()
	}())
}

// shop is a store, a cashier and a provider that talk over real HTTP.
type shop struct {
	*Cashier
	t        *testing.T
	store    *booking.Store
	provider *fakepay.Server
	front    *httptest.Server // the provider's address
	run      uuid.UUID
}

func newShop(t *testing.T, change ...func(*fakepay.Config)) shop {
	t.Helper()
	if db == nil {
		t.Skip("TEST_DATABASE_URL not set")
	}
	_, err := db.Exec(t.Context(), `TRUNCATE runs, users, payment_events CASCADE`)
	require.NoError(t, err)

	s := shop{t: t, store: booking.New(db, booking.DefaultRules())}
	var cash *Cashier
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := cash.Receive(r.Context(), "fakepay", r.Header.Get("X-Razorpay-Signature"), r.Header.Get("X-Razorpay-Event-Id"), body); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(hook.Close)
	cfg := fakepay.Config{KeySecret: keySecret, WebhookSecret: webhookSecret, WebhookURL: hook.URL, RefundDelay: 10 * time.Millisecond}
	for _, c := range change {
		c(&cfg)
	}
	s.provider = fakepay.New(cfg)
	t.Cleanup(s.provider.Close)
	s.front = httptest.NewServer(s.provider)
	t.Cleanup(s.front.Close)
	client, err := razorpay.New(razorpay.Config{Name: "fakepay", URL: s.front.URL, KeyID: fakepay.KeyID, KeySecret: keySecret, WebhookSecrets: []string{webhookSecret}})
	require.NoError(t, err)
	cash = New(s.store, client)
	s.Cashier = cash
	s.run, err = s.store.CreateRun(t.Context(), booking.NewRun{
		OriginDate: time.Now(), Class: booking.ThreeAC, Provider: "fakepay", Coaches: 1,
		OpensAt: time.Now().Add(-time.Hour), ChartAt: time.Now().Add(6 * time.Hour),
	})
	require.NoError(t, err)
	return s
}

func (s shop) hold() booking.Booking { s.t.Helper(); return s.ask(false) }

func (s shop) ask(waitlist bool) booking.Booking {
	s.t.Helper()
	user := uuid.New()
	_, err := db.Exec(s.t.Context(), `INSERT INTO users (id, display_name, recovery_hash) VALUES ($1, 'Test', $2)`, user, user[:])
	require.NoError(s.t, err)
	b, err := s.store.Hold(s.t.Context(), booking.HoldRequest{RunID: s.run, UserID: user, From: 0, To: 6, IdempotencyKey: "k", Waitlist: waitlist,
		Passengers: []booking.Passenger{{Name: "Test", Age: 30, Gender: "X"}}})
	require.NoError(s.t, err)
	return b
}

func (s shop) order(b booking.Booking) Checkout {
	s.t.Helper()
	c, err := s.Start(s.t.Context(), b.ID, b.UserID, booking.TermsVersion)
	require.NoError(s.t, err)
	return c
}

func (s shop) pay(c Checkout) fakepay.Receipt {
	s.t.Helper()
	receipt, problem := s.provider.Pay(c.OrderID, true)
	require.Empty(s.t, problem)
	return receipt
}

func (s shop) status(b booking.Booking) booking.Status {
	s.t.Helper()
	got, err := s.store.Get(s.t.Context(), b.ID, b.UserID)
	require.NoError(s.t, err)
	return got.Status
}

func (s shop) money(b booking.Booking) string {
	s.t.Helper()
	m, err := s.store.MoneyFor(s.t.Context(), b.ID)
	require.NoError(s.t, err)
	return m[b.ID].State
}

// makeDue skips every wait, so a test need not sleep through a backoff.
func makeDue(ctx context.Context) error {
	_, err := db.Exec(ctx, `
		WITH a AS (UPDATE payment_orders SET next_check_at = now()),
		     b AS (UPDATE payment_events SET next_try_at = now() WHERE processed_at IS NULL)
		UPDATE refunds SET next_try_at = now()`)
	return err
}

// workUntil runs the worker by hand until done reports true.
func (s shop) workUntil(done func() bool) {
	s.t.Helper()
	// A plain loop, and not require.Eventually: that checks in a goroutine which
	// can outlive the test, and its failure would then stop every other test.
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		require.NoError(s.t, makeDue(s.t.Context()))
		_ = s.Work(s.t.Context()) // faults make some calls fail; the next pass tries again
		if done() {
			return
		}
	}
	require.Fail(s.t, "the worker did not get there in time")
}

func (s shop) assertBalanced() {
	s.t.Helper()
	results, err := s.Compare(s.t.Context(), time.Hour)
	require.NoError(s.t, err)
	require.Len(s.t, results, 1)
	assert.Empty(s.t, results[0].Unaccounted)
	assert.Empty(s.t, results[0].UnexpectedRefunds)
	a, err := s.store.Audit(s.t.Context(), s.run)
	require.NoError(s.t, err)
	assert.Equal(s.t, booking.Audit{}, a)

	// The provider's ledger is the independent witness: it kept money only for
	// tickets, exactly once each, and only the fare unless a person accepted it,
	// plus 60 rupees from everyone who left the waitlist without a berth. Only
	// bookings that once had a berth have a PNR.
	payments, refunds := s.provider.Ledger()
	kept := map[string]int64{}
	for _, p := range payments {
		if p.Captured() {
			kept[p.OrderID] += p.Amount
		}
	}
	orderOf := map[string]string{}
	for _, p := range payments {
		orderOf[p.ID] = p.OrderID
	}
	for _, r := range refunds {
		if r.Status == "processed" {
			kept[orderOf[r.PaymentID]] -= r.Amount
		}
	}
	rows, err := db.Query(s.t.Context(), `SELECT o.provider_order_id, CASE
			WHEN k.pnr IS NOT NULL OR k.status = 'waitlisted' THEN k.fare_paise
			WHEN k.wl_number IS NOT NULL THEN 6000 * k.party_size ELSE 0 END
		FROM payment_orders o JOIN bookings k ON k.id = o.booking_id`)
	require.NoError(s.t, err)
	var order string
	var want int64
	_, err = pgx.ForEachRow(rows, []any{&order, &want}, func() error {
		assert.Equal(s.t, want, kept[order], "money kept for %s", order)
		delete(kept, order)
		return nil
	})
	require.NoError(s.t, err)
	assert.Empty(s.t, kept, "money on orders we do not know")
}

func TestWebhookIssuesTheTicket(t *testing.T) {
	s := newShop(t)
	b := s.hold()
	c := s.order(b)
	assert.Equal(t, c, s.order(b), "asking again gives the same order")
	s.pay(c)
	require.Eventually(t, func() bool {
		_, err := s.applyEvents(t.Context())
		return err == nil && s.status(b) == booking.Booked
	}, 5*time.Second, 10*time.Millisecond)
	s.assertBalanced()
}

func TestCheckoutReplyOnlyTriggersACheck(t *testing.T) {
	s := newShop(t)
	s.provider.SetFaults(fakepay.Faults{LoseWebhooks: 1})
	b := s.hold()
	c := s.order(b)

	// A well-signed reply for a payment the provider does not have.
	invented := razorpay.Sign([]byte(c.OrderID+"|pay_invented"), keySecret)
	require.NoError(t, s.Submitted(t.Context(), b.ID, b.UserID, c.OrderID, "pay_invented", invented))
	assert.Equal(t, booking.Held, s.status(b), "a reply never issues a ticket by itself")
	assert.Equal(t, "processing", s.money(b))

	r := s.pay(c)
	assert.ErrorIs(t, s.Submitted(t.Context(), b.ID, b.UserID, c.OrderID, r.PaymentID, "forged"), ErrBadSignature)
	assert.ErrorIs(t, s.Submitted(t.Context(), b.ID, uuid.New(), c.OrderID, r.PaymentID, r.Signature), booking.ErrNotFound)
	require.NoError(t, s.Submitted(t.Context(), b.ID, b.UserID, c.OrderID, r.PaymentID, r.Signature))
	assert.Equal(t, booking.Booked, s.status(b))
	s.assertBalanced()
}

func TestMissingWebhookIsFoundByPolling(t *testing.T) {
	s := newShop(t)
	s.provider.SetFaults(fakepay.Faults{LoseWebhooks: 1})
	b := s.hold()
	s.pay(s.order(b))
	s.workUntil(func() bool { return s.status(b) == booking.Booked })
	s.assertBalanced()
}

func TestComparisonFindsAPaymentNobodyReported(t *testing.T) {
	s := newShop(t)
	s.provider.SetFaults(fakepay.Faults{LoseWebhooks: 1})
	b := s.hold()
	s.pay(s.order(b))
	got, err := s.Compare(t.Context(), time.Hour)
	require.NoError(t, err)
	assert.Equal(t, 1, got[0].Missed)
	assert.Empty(t, got[0].Unaccounted)
	assert.Equal(t, booking.Booked, s.status(b))
	got, err = s.Compare(t.Context(), time.Hour)
	require.NoError(t, err)
	assert.Zero(t, got[0].Missed)
	s.assertBalanced()
}

// The process dies after answering the webhook: a new one finishes the work.
func TestSavedWebhookSurvivesACrash(t *testing.T) {
	s := newShop(t)
	b := s.hold()
	s.pay(s.order(b))
	require.Eventually(t, func() bool {
		var saved int
		return db.QueryRow(t.Context(), `SELECT count(*) FROM payment_events`).Scan(&saved) == nil && saved == 1
	}, 5*time.Second, 10*time.Millisecond)
	// Claimed, then lost.
	claimed, err := s.store.EventsToApply(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.NoError(t, makeDue(t.Context()))
	_, err = New(s.store).applyEvents(t.Context())
	require.NoError(t, err)
	assert.Equal(t, booking.Booked, s.status(b))
	var kept int
	require.NoError(t, db.QueryRow(t.Context(), `SELECT sum(length(body)) FROM payment_events WHERE processed_at IS NOT NULL`).Scan(&kept))
	assert.Zero(t, kept, "an applied webhook keeps nothing about the payer")
}

func TestWebhooksNeedASignature(t *testing.T) {
	s := newShop(t)
	body := []byte(`{"event":"payment.captured"}`)
	assert.ErrorIs(t, s.Receive(t.Context(), "fakepay", "forged", "e", body), ErrBadSignature)
	assert.ErrorIs(t, s.Receive(t.Context(), "razorpay", razorpay.Sign(body, webhookSecret), "e", body), ErrBadSignature, "wrong provider")

	junk := []byte(`not json`)
	require.NoError(t, s.Receive(t.Context(), "fakepay", razorpay.Sign(junk, webhookSecret), "", junk))
	n, err := s.applyEvents(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	n, err = s.applyEvents(t.Context())
	require.NoError(t, err)
	assert.Zero(t, n, "an unreadable event is set aside, not retried forever")
}

func TestLostOrderReplyCanBeRetried(t *testing.T) {
	for _, unique := range []bool{false, true} {
		t.Run(fmt.Sprintf("unique receipts %t", unique), func(t *testing.T) {
			s := newShop(t, func(c *fakepay.Config) { c.UniqueReceipts = unique })
			b := s.hold()
			s.provider.SetFaults(fakepay.Faults{LoseReplies: 1})
			_, err := s.Start(t.Context(), b.ID, b.UserID, booking.TermsVersion)
			require.ErrorIs(t, err, ErrUnavailable)
			assert.Equal(t, booking.Held, s.status(b))
			s.provider.SetFaults(fakepay.Faults{})
			s.pay(s.order(b))
			s.workUntil(func() bool { return s.status(b) == booking.Booked })
			s.assertBalanced()
		})
	}
}

func TestProviderDownKeepsTheHold(t *testing.T) {
	s := newShop(t)
	b := s.hold()
	s.front.Close()
	_, err := s.Start(t.Context(), b.ID, b.UserID, booking.TermsVersion)
	assert.ErrorIs(t, err, ErrUnavailable)
	assert.Equal(t, booking.Held, s.status(b))
}

func TestRefundsGoOutOnce(t *testing.T) {
	for name, fault := range map[string]fakepay.Faults{
		"no fault":      {},
		"lost replies":  {LoseReplies: 1}, // every refund call seems to fail
		"lost webhooks": {LoseWebhooks: 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShop(t)
			b := s.hold()
			c := s.order(b)
			_, err := s.store.Release(t.Context(), b.ID, b.UserID)
			require.NoError(t, err)
			s.provider.SetFaults(fault)
			s.pay(c)
			s.workUntil(func() bool { return s.money(b) == "refunded" })
			_, refunds := s.provider.Ledger()
			assert.Len(t, refunds, 1)
			assert.Equal(t, booking.Released, s.status(b))
			s.assertBalanced()
		})
	}
}

// The charge for leaving the waitlist must match the provider's ledger, also
// when refunds fail and replies are lost.
func TestWaitlistRefundsMatchTheLedger(t *testing.T) {
	s := newShop(t)
	_, err := db.Exec(t.Context(), `DELETE FROM berths WHERE run_id = $1 AND number > 1`, s.run)
	require.NoError(t, err)
	cancel := func(b booking.Booking) {
		q, err := s.store.CancellationQuote(t.Context(), b.ID, b.UserID)
		require.NoError(t, err)
		_, err = s.store.Cancel(t.Context(), b.ID, b.UserID, q)
		require.NoError(t, err)
	}
	ticket := s.hold()
	s.pay(s.order(ticket))
	s.workUntil(func() bool { return s.status(ticket) == booking.Booked })
	var waiting []booking.Booking
	for range 4 {
		b := s.ask(true)
		s.pay(s.order(b))
		s.workUntil(func() bool { return s.status(b) == booking.Waitlisted })
		waiting = append(waiting, b)
	}
	s.assertBalanced()

	s.provider.SetFaults(fakepay.Faults{FailRefunds: 0.5, LoseReplies: 0.3, LoseWebhooks: 0.5})
	cancel(waiting[0])
	cancel(ticket)
	assert.Equal(t, booking.Booked, s.status(waiting[1]))
	_, err = db.Exec(t.Context(), `UPDATE runs SET opens_at = now() - interval '2 hours', closes_at = now() - interval '1 hour', chart_at = now()`)
	require.NoError(t, err)
	n, err := s.store.ChartDue(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	back := []booking.Booking{waiting[0], waiting[2], waiting[3]}
	s.workUntil(func() bool {
		for _, b := range back {
			if s.money(b) != "refunded" {
				return false
			}
		}
		return true
	})
	s.provider.SetFaults(fakepay.Faults{})
	s.assertBalanced()
}

func TestFailedRefundIsRetriedAndReported(t *testing.T) {
	s := newShop(t)
	b := s.hold()
	c := s.order(b)
	_, err := s.store.Release(t.Context(), b.ID, b.UserID)
	require.NoError(t, err)
	s.provider.SetFaults(fakepay.Faults{FailRefunds: 1})
	s.pay(c)
	s.workUntil(func() bool { return s.money(b) == "refund_delayed" })
	open, err := s.store.NeedsAttention(t.Context())
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.True(t, open[0].Overdue)

	s.provider.SetFaults(fakepay.Faults{})
	s.workUntil(func() bool { return s.money(b) == "refunded" })
	open, err = s.store.NeedsAttention(t.Context())
	require.NoError(t, err)
	assert.Empty(t, open)
	s.assertBalanced()
}

func TestComparisonSeesARefundMadeByHand(t *testing.T) {
	s := newShop(t)
	b := s.hold()
	r := s.pay(s.order(b))
	s.workUntil(func() bool { return s.status(b) == booking.Booked })
	_, err := s.clients["fakepay"].CreateRefund(t.Context(), r.PaymentID, b.FarePaise, "made by hand")
	require.NoError(t, err)
	got, err := s.Compare(t.Context(), time.Hour)
	require.NoError(t, err)
	assert.Len(t, got[0].UnexpectedRefunds, 1)
}

// Everything goes wrong at once, for many passengers. Afterwards our records
// must match the provider's ledger with nothing overdue.
func TestMoneySurvivesEveryFault(t *testing.T) {
	s := newShop(t)
	s.provider.SetFaults(fakepay.Faults{LoseWebhooks: 0.3, DuplicateWebhooks: 0.3, DelayWebhooksMs: 200, LoseReplies: 0.2, WrongAmounts: 0.1, FailRefunds: 0.4})

	ctx, stop := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	defer func() { stop(); workers.Wait() }()
	for range 2 { // two replicas
		workers.Go(func() { s.Run(ctx) })
	}
	workers.Go(func() {
		for ctx.Err() == nil {
			_ = makeDue(ctx)
			_, _ = s.store.ExpireDue(ctx)
			time.Sleep(100 * time.Millisecond)
		}
	})

	holds := make([]booking.Booking, 72)
	for i := range holds {
		holds[i] = s.hold()
	}
	var passengers sync.WaitGroup
	for i, b := range holds {
		passengers.Go(func() {
			var c Checkout
			if !assert.Eventually(t, func() bool {
				var err error
				c, err = s.Start(ctx, b.ID, b.UserID, booking.TermsVersion)
				return err == nil
			}, 10*time.Second, 20*time.Millisecond) {
				return
			}
			switch i % 4 {
			case 0: // gives up, then pays anyway
				_, err := s.store.Release(ctx, b.ID, b.UserID)
				assert.NoError(t, err)
			case 1: // the hold runs out at about the time of paying
				_, err := db.Exec(ctx, `UPDATE bookings SET pay_by = now(), hold_expires_at = now() + interval '100 milliseconds' WHERE id = $1`, b.ID)
				assert.NoError(t, err)
				time.Sleep(time.Duration(mathrand.IntN(200)) * time.Millisecond)
			case 2: // fails once first
				_, problem := s.provider.Pay(c.OrderID, false)
				assert.NotEmpty(t, problem)
			}
			r, problem := s.provider.Pay(c.OrderID, true)
			assert.Empty(t, problem)
			if i%2 == 0 { // half the browsers close before reporting back
				assert.NoError(t, s.Submitted(ctx, b.ID, b.UserID, c.OrderID, r.PaymentID, r.Signature))
			}
		})
	}
	passengers.Wait()

	// The provider recovers, and an operator refunds what is under review.
	s.provider.SetFaults(fakepay.Faults{})
	require.Eventually(t, func() bool {
		open, err := s.store.NeedsAttention(ctx)
		require.NoError(t, err)
		for _, a := range open {
			if a.Kind == "review" {
				require.NoError(t, s.store.ResolveReview(ctx, a.PaymentID, false, "operator"))
			}
		}
		var unsettled int
		require.NoError(t, db.QueryRow(ctx, `SELECT count(*) FROM payment_orders o WHERE NOT EXISTS (
			SELECT 1 FROM payments p WHERE p.order_id = o.id AND p.status = 'captured')`).Scan(&unsettled))
		return len(open) == 0 && unsettled == 0
	}, 40*time.Second, 100*time.Millisecond)

	s.assertBalanced()
	counts := map[string]int{}
	for _, b := range holds {
		counts[fmt.Sprintf("%s, %s", s.status(b), s.money(b))]++
	}
	t.Log(counts)
	assert.Positive(t, counts["booked, paid"])
	assert.Positive(t, counts["released, refunded"])
}
