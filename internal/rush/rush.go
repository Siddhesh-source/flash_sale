// Package rush sends bots at a run of their own, so a visitor can watch the
// opening rush at any hour. The bots use the same booking and payment code as
// people do. They skip only the queue.
package rush

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/cashier"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakepay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/razorpay"
	"github.com/google/uuid"
)

// Crowd is a group of bots, one booking attempt each. Build Store and Cashier
// with booking.RushRules.
type Crowd struct {
	Store   *booking.Store
	Cashier *cashier.Cashier
	Bank    *razorpay.Client // must be fakepay: bots never use another provider
	Bots    int
}

// working is how many bots may use the database at once. It leaves most of
// the connections to people.
const working = 6

// Run announces rushes and sends the crowd at each, until ctx ends.
func (c Crowd) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		id, opensIn, err := c.Store.NextRush(ctx)
		if err == nil && id != uuid.Nil {
			err = c.Attack(ctx, id, opensIn, booking.RushSells)
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("rush", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// attack is one crowd at one run.
type attack struct {
	Crowd
	run               uuid.UUID
	slots             chan struct{}
	attempts, noBerth atomic.Int64
}

// Attack sends every bot at a run and returns when the last one has finished.
// Most arrive soon after opening.
func (c Crowd) Attack(ctx context.Context, run uuid.UUID, opensIn, lasts time.Duration) error {
	opens := time.Now().Add(opensIn)
	bots, err := c.Store.Bots(ctx, c.Bots)
	if err != nil {
		return err
	}
	a := &attack{Crowd: c, run: run, slots: make(chan struct{}, working)}
	var crowd sync.WaitGroup
	for _, bot := range bots {
		early := rand.Float64()
		arrives := opens.Add(time.Duration(early * early * float64(lasts)))
		crowd.Go(func() {
			if err := a.visit(ctx, bot, arrives); err != nil && ctx.Err() == nil {
				slog.Warn("bot gave up", "run", run, "error", err)
			}
		})
	}
	done := make(chan struct{})
	go func() { crowd.Wait(); close(done) }()
	for finished := false; !finished; {
		select {
		case <-done:
			finished = true
		case <-time.After(time.Second):
		}
		if err := c.Store.RushTally(ctx, run, int(a.attempts.Load()), int(a.noBerth.Load())); err != nil && ctx.Err() == nil {
			slog.Error("rush", "error", err)
		}
	}
	return ctx.Err()
}

// work waits for a free slot, so the crowd cannot take every connection.
func (a *attack) work(ctx context.Context, fn func() error) error {
	select {
	case a.slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-a.slots }()
	return fn()
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func between(low, high time.Duration) time.Duration { return low + rand.N(high-low) }

// visit is one bot from arrival to the end of its interest in the train.
func (a *attack) visit(ctx context.Context, bot uuid.UUID, arrives time.Time) error {
	if err := pause(ctx, time.Until(arrives)); err != nil {
		return err
	}
	b, err := a.hold(ctx, bot)
	if err != nil || b.ID == uuid.Nil {
		return err
	}
	switch p := rand.Float64(); {
	case p < 0.08: // changes its mind
		if err := pause(ctx, between(time.Second, 4*time.Second)); err != nil {
			return err
		}
		return a.work(ctx, func() error { _, err := a.Store.Release(ctx, b.ID, bot); return err })
	case p < 0.16: // walks away, so the hold runs out
		return nil
	}
	if err := pause(ctx, between(time.Second, 5*time.Second)); err != nil {
		return err
	}
	if paid, err := a.pay(ctx, b); err != nil || !paid || rand.Float64() > 0.1 {
		return err
	}
	if err := pause(ctx, between(5*time.Second, 15*time.Second)); err != nil {
		return err
	}
	return a.work(ctx, func() error { return a.cancel(ctx, b) })
}

// hold asks for berths, and sometimes for the waitlist if there are none. It
// returns an empty booking when the bot leaves with nothing.
func (a *attack) hold(ctx context.Context, bot uuid.UUID) (booking.Booking, error) {
	from := rand.IntN(6)
	req := booking.HoldRequest{RunID: a.run, UserID: bot, IdempotencyKey: uuid.NewString(), Simulated: true,
		From: from, To: from + 1 + rand.IntN(6-from)}
	for range 1 + rand.IntN(4) {
		req.Passengers = append(req.Passengers, booking.Passenger{Name: "Bot", Age: 30, Gender: "X"})
	}
	var b booking.Booking
	err := a.work(ctx, func() error {
		var err error
		b, err = a.Store.Hold(ctx, req)
		if errors.Is(err, booking.ErrNotOpen) {
			return err
		}
		a.attempts.Add(1)
		if errors.Is(err, booking.ErrNoBerths) {
			a.noBerth.Add(1)
			if rand.Float64() < 0.25 {
				req.Waitlist = true
				b, err = a.Store.Hold(ctx, req)
			}
		}
		return err
	})
	for _, refusal := range []error{booking.ErrNotOpen, booking.ErrNoBerths, booking.ErrWaitlistFull, booking.ErrBerthsFree} {
		if errors.Is(err, refusal) {
			return booking.Booking{}, nil
		}
	}
	return b, err
}

// pay tries up to three times, as a person with a failing card would. What the
// provider accepted is noted apart from our own payment records.
func (a *attack) pay(ctx context.Context, b booking.Booking) (bool, error) {
	for range 3 {
		var checkout cashier.Checkout
		var faults booking.Faults
		err := a.work(ctx, func() error {
			var err error
			if checkout, err = a.Cashier.Start(ctx, b.ID, b.UserID, booking.TermsVersion); err != nil {
				return err
			}
			faults, err = a.Store.RushFaults(ctx, a.run)
			return err
		})
		if errors.Is(err, booking.ErrPaymentClosed) || errors.Is(err, booking.ErrAlreadyPaid) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if err := a.callBank(ctx, http.MethodPut, "/control/orders/"+checkout.OrderID+"/faults", bankFaults(faults), nil); err != nil {
			return false, err
		}
		fails := 0.05
		if faults.FailPayments {
			fails = 0.7
		}
		var receipt fakepay.Receipt
		succeed := rand.Float64() >= fails
		err = a.callBank(ctx, http.MethodPost, "/pay", map[string]any{"key_id": checkout.KeyID, "order_id": checkout.OrderID, "succeed": succeed}, &receipt)
		if err == nil {
			return true, a.work(ctx, func() error { return a.Store.RushPaid(ctx, a.run, receipt.PaymentID) })
		}
		if succeed {
			return false, err
		}
		if err := pause(ctx, between(time.Second, 3*time.Second)); err != nil {
			return false, err
		}
	}
	return false, nil
}

func (a *attack) cancel(ctx context.Context, b booking.Booking) error {
	quote, err := a.Store.CancellationQuote(ctx, b.ID, b.UserID)
	if err == nil {
		_, err = a.Store.Cancel(ctx, b.ID, b.UserID, quote)
	}
	if errors.Is(err, booking.ErrBookingChanged) || errors.Is(err, booking.ErrCharted) {
		return nil // too late, or promoted in between
	}
	return err
}

// bankFaults says how the provider should treat the order of one bot. Faults
// are set per order, so orders of people are never affected.
func bankFaults(f booking.Faults) fakepay.Faults {
	var out fakepay.Faults
	if f.LoseWebhooks {
		out.LoseWebhooks = 1
	}
	if f.RepeatWebhooks {
		out.DuplicateWebhooks = 1
	}
	if f.DelayWebhooks {
		out.DelayWebhooksMs = 8000
	}
	return out
}

var bankClient = http.Client{Timeout: 5 * time.Second}

// callBank calls the parts of fakepay that a real provider does not have.
func (a *attack) callBank(ctx context.Context, method, path string, body, into any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, a.Bank.URL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(a.Bank.KeyID, a.Bank.KeySecret)
	res, err := bankClient.Do(req)
	if err != nil {
		return fmt.Errorf("call fakepay: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("fakepay answered %d to %s", res.StatusCode, path)
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(into)
}
