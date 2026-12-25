// Package cashier moves money between passengers and bookings. It talks to the
// payment provider; package booking decides what each payment means. No call to
// a provider is made while a database lock is held.
package cashier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/razorpay"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	ErrUnavailable  = errors.New("the payment provider is not available")
	ErrBadSignature = errors.New("the signature does not match")
)

var (
	unaccounted = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "rail_payments_unaccounted", Help: "Payments captured at the provider that have no place in our records.",
	}, []string{"provider"})
	unexpectedRefunds = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "rail_refunds_unexpected", Help: "Refunds at the provider that we did not ask for.",
	}, []string{"provider"})
	missed = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "rail_payments_missed_total", Help: "Payments found only by comparing with the provider, then settled.",
	}, []string{"provider"})
	lastComparison = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "rail_comparison_last_success_timestamp_seconds", Help: "When records were last compared with the provider.",
	}, []string{"provider"})
	needsAttention = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "rail_money_needs_attention", Help: "Open reviews and refunds, by kind and whether they are overdue.",
	}, []string{"kind", "overdue"})
)

type Cashier struct {
	store   *booking.Store
	clients map[string]*razorpay.Client
	wake    chan struct{}
}

func New(store *booking.Store, clients ...*razorpay.Client) *Cashier {
	c := &Cashier{store: store, clients: map[string]*razorpay.Client{}, wake: make(chan struct{}, 1)}
	for _, client := range clients {
		c.clients[client.Name] = client
	}
	return c
}

// Checkout is what a browser needs to pay.
type Checkout struct {
	Provider    string `json:"provider"`
	Script      string `json:"script"`
	KeyID       string `json:"key_id"`
	OrderID     string `json:"order_id"`
	AmountPaise int64  `json:"amount_paise"`
	Currency    string `json:"currency"`
}

// Start records consent and returns the booking's payment order, making it the
// first time.
func (c *Cashier) Start(ctx context.Context, bookingID, userID uuid.UUID, terms string) (Checkout, error) {
	o, err := c.store.AcceptTerms(ctx, bookingID, userID, terms)
	if err != nil {
		return Checkout{}, err
	}
	client := c.clients[o.Provider]
	if client == nil {
		return Checkout{}, fmt.Errorf("%w: %s is not configured", ErrUnavailable, o.Provider)
	}
	if o.ProviderID == "" {
		made, err := client.CreateOrder(ctx, bookingID.String(), o.AmountPaise, booking.Currency)
		if err != nil {
			return Checkout{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		o.ProviderID = made.ID
		// Saved even if the passenger has gone: the order can still be paid.
		if o, err = c.store.SaveOrder(context.WithoutCancel(ctx), o); err != nil {
			return Checkout{}, err
		}
	}
	return Checkout{Provider: client.Name, Script: client.CheckoutScript, KeyID: client.KeyID,
		OrderID: o.ProviderID, AmountPaise: o.AmountPaise, Currency: booking.Currency}, nil
}

// Submitted takes Checkout's word that a payment was made and asks the
// provider at once. Only the provider's answer can issue a ticket.
func (c *Cashier) Submitted(ctx context.Context, bookingID, userID uuid.UUID, orderID, paymentID, signature string) error {
	o, err := c.store.OrderFor(ctx, bookingID, userID, orderID)
	if err != nil {
		return err
	}
	client := c.clients[o.Provider]
	if client == nil {
		return fmt.Errorf("%w: %s is not configured", ErrUnavailable, o.Provider)
	}
	if !client.VerifyCheckout(orderID, paymentID, signature) {
		return ErrBadSignature
	}
	if err := c.store.MarkSubmitted(ctx, o.ID); err != nil {
		return err
	}
	if err := c.checkOrder(ctx, o); err != nil {
		slog.WarnContext(ctx, "check payment", "order", o.ProviderID, "error", err) // the worker tries again
	}
	return nil
}

// Receive verifies a webhook and saves it. Once it returns nil the event
// cannot be lost, so the provider can be told 200.
func (c *Cashier) Receive(ctx context.Context, provider, signature, eventID string, body []byte) error {
	client := c.clients[provider]
	if client == nil || !client.VerifyWebhook(body, signature) {
		return ErrBadSignature
	}
	if eventID == "" || len(eventID) > 200 {
		sum := sha256.Sum256(body)
		eventID = hex.EncodeToString(sum[:])
	}
	if err := c.store.SaveEvent(ctx, booking.Event{Provider: provider, ID: eventID, Body: body}); err != nil {
		return err
	}
	select {
	case c.wake <- struct{}{}:
	default: // the worker is already going to look
	}
	return nil
}

// Run applies webhooks, checks orders and sends refunds until ctx ends. Any
// number of replicas may run it. Each job has its own loop, so a slow provider
// cannot hold up saved webhooks.
func (c *Cashier) Run(ctx context.Context) {
	var wg sync.WaitGroup
	loop := func(name string, wake <-chan struct{}, job func(context.Context) (int, error)) {
		wg.Go(func() {
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for ctx.Err() == nil {
				n, err := job(ctx)
				if err != nil && ctx.Err() == nil {
					slog.Error(name, "error", err)
				}
				if n == batch && err == nil {
					continue // there may be more
				}
				select {
				case <-ctx.Done():
				case <-tick.C:
				case <-wake:
				}
			}
		})
	}
	loop("apply payment events", c.wake, c.applyEvents)
	loop("check payment orders", nil, c.checkOrders)
	loop("send refunds", nil, c.sendRefunds)
	wg.Wait()
}

// Work does everything that is due now, once.
func (c *Cashier) Work(ctx context.Context) error {
	var errs []error
	for _, job := range []func(context.Context) (int, error){c.applyEvents, c.checkOrders, c.sendRefunds} {
		_, err := job(ctx)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// batch is small enough that even with every call timing out, claimed refunds
// are finished before another replica may claim them again.
const batch = 32

// each runs fn on every item, eight at a time, and joins the errors.
func each[T any](items []T, fn func(T) error) error {
	var wg sync.WaitGroup
	errs := make([]error, len(items))
	slots := make(chan struct{}, 8)
	for i, item := range items {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			errs[i] = fn(item)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (c *Cashier) applyEvents(ctx context.Context) (int, error) {
	events, err := c.store.EventsToApply(ctx, batch)
	if err != nil {
		return 0, err
	}
	return len(events), each(events, func(e booking.Event) error { return c.applyEvent(ctx, e) })
}

func (c *Cashier) applyEvent(ctx context.Context, e booking.Event) error {
	var body struct {
		Event   string `json:"event"`
		Payload struct {
			Payment struct {
				Entity razorpay.Payment `json:"entity"`
			} `json:"payment"`
			Refund struct {
				Entity razorpay.Refund `json:"entity"`
			} `json:"refund"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(e.Body, &body); err != nil {
		slog.Error("payment event is not readable", "provider", e.Provider, "event", e.ID, "error", err)
		return c.store.EventDone(ctx, e, "not readable: "+err.Error())
	}
	var err error
	switch {
	case body.Event == "payment.captured", body.Event == "payment.failed":
		err = c.apply(ctx, e.Provider, body.Payload.Payment.Entity)
	case strings.HasPrefix(body.Event, "refund."):
		err = c.store.RefundNews(ctx, e.Provider, body.Payload.Refund.Entity.PaymentID)
	}
	if err != nil {
		return fmt.Errorf("apply event %s: %w", e.ID, err)
	}
	return c.store.EventDone(ctx, e, "")
}

func (c *Cashier) apply(ctx context.Context, provider string, p razorpay.Payment) error {
	seen := booking.Payment{Provider: provider, ID: p.ID, OrderID: p.OrderID, AmountPaise: p.Amount,
		Currency: p.Currency, AlreadyRefunded: p.AmountRefunded > 0}
	switch {
	case p.Captured():
		return c.store.Settle(ctx, seen)
	case p.Status == "failed":
		return c.store.PaymentFailed(ctx, seen)
	}
	return nil // created or authorized: no money has moved yet
}

func (c *Cashier) checkOrders(ctx context.Context) (int, error) {
	orders, err := c.store.OrdersToCheck(ctx, batch)
	if err != nil {
		return 0, err
	}
	return len(orders), each(orders, func(o booking.Order) error { return c.checkOrder(ctx, o) })
}

func (c *Cashier) checkOrder(ctx context.Context, o booking.Order) error {
	client := c.clients[o.Provider]
	if client == nil {
		return fmt.Errorf("check order %s: %s is not configured", o.ProviderID, o.Provider)
	}
	payments, err := client.OrderPayments(ctx, o.ProviderID)
	if err != nil {
		return fmt.Errorf("check order %s: %w", o.ProviderID, err)
	}
	var errs []error
	for _, p := range payments {
		errs = append(errs, c.apply(ctx, o.Provider, p))
	}
	return errors.Join(errs...)
}

func (c *Cashier) sendRefunds(ctx context.Context) (int, error) {
	refunds, err := c.store.RefundsToSend(ctx, batch)
	if err != nil {
		return 0, err
	}
	return len(refunds), each(refunds, func(r booking.Refund) error { return c.sendRefund(ctx, r) })
}

// sendRefund first looks at what the provider already has, so a refund whose
// reply was lost is found and never paid twice.
func (c *Cashier) sendRefund(ctx context.Context, r booking.Refund) error {
	client := c.clients[r.Provider]
	if client == nil {
		return fmt.Errorf("refund %s: %s is not configured", r.ID, r.Provider)
	}
	existing, err := client.PaymentRefunds(ctx, r.PaymentID)
	if err != nil {
		return fmt.Errorf("refund %s: %w", r.ID, err)
	}
	attemptFailed := false
	for _, x := range existing {
		ours := strings.HasPrefix(x.Receipt, r.ID.String())
		if x.Status == "failed" {
			attemptFailed = attemptFailed || x.Receipt == r.Key()
			continue
		}
		// Without our receipt it was made by hand; the same amount is this refund.
		if ours || x.Amount == r.AmountPaise {
			return c.store.RefundResult(ctx, r, x.Status, x.ID, "")
		}
	}
	if attemptFailed {
		return c.store.RefundResult(ctx, r, "failed", "", "the provider could not complete the refund")
	}
	if r.Status == "pending" {
		return fmt.Errorf("refund %s: accepted earlier but now missing at %s", r.ID, r.Provider)
	}

	made, err := client.CreateRefund(ctx, r.PaymentID, r.AmountPaise, r.Key())
	switch {
	case razorpay.Refused(err):
		return errors.Join(fmt.Errorf("refund %s: %w", r.ID, err), c.store.RefundResult(ctx, r, "failed", "", err.Error()))
	case err != nil: // unknown outcome: the same key goes out again
		return errors.Join(fmt.Errorf("refund %s: %w", r.ID, err), c.store.RefundResult(ctx, r, "requested", "", err.Error()))
	}
	return c.store.RefundResult(ctx, r, made.Status, made.ID, "")
}

// Comparison is the result of holding our records against a provider's. Both
// lists should be empty.
type Comparison struct {
	Provider          string    `json:"provider"`
	From              time.Time `json:"from"`
	To                time.Time `json:"to"`
	Payments          int       `json:"payments"` // captured at the provider
	Missed            int       `json:"missed"`   // not known here until now
	Unaccounted       []string  `json:"unaccounted"`
	UnexpectedRefunds []string  `json:"unexpected_refunds"`
}

// Compare lists what each provider did in a time window and checks that every
// captured payment has a place here. A payment we never heard about is settled
// first, by the same rules as any other.
func (c *Cashier) Compare(ctx context.Context, window time.Duration) ([]Comparison, error) {
	results := []Comparison{}
	var errs []error
	for _, client := range c.clients {
		r, err := c.compare(ctx, client, time.Now().Add(-window), time.Now())
		if err != nil {
			errs = append(errs, fmt.Errorf("compare with %s: %w", client.Name, err))
			continue
		}
		results = append(results, r)
	}
	attention, err := c.store.NeedsAttention(ctx)
	if err != nil {
		return results, errors.Join(append(errs, err)...)
	}
	needsAttention.Reset()
	for _, a := range attention {
		needsAttention.WithLabelValues(a.Kind, fmt.Sprint(a.Overdue)).Inc()
	}
	return results, errors.Join(errs...)
}

func (c *Cashier) compare(ctx context.Context, client *razorpay.Client, from, to time.Time) (Comparison, error) {
	r := Comparison{Provider: client.Name, From: from, To: to}
	payments, err := client.Payments(ctx, from, to)
	if err != nil {
		return r, err
	}
	captured := map[string]razorpay.Payment{}
	ids := []string{}
	for _, p := range payments {
		if p.Captured() {
			captured[p.ID] = p
			ids = append(ids, p.ID)
		}
	}
	r.Payments = len(ids)
	unplaced, err := c.store.Unplaced(ctx, client.Name, ids)
	if err != nil {
		return r, err
	}
	r.Missed = len(unplaced)
	for _, id := range unplaced {
		if err := c.apply(ctx, client.Name, captured[id]); err != nil {
			slog.Error("settle missed payment", "payment", id, "error", err) // stays unaccounted below
		}
	}
	if r.Unaccounted, err = c.store.Unplaced(ctx, client.Name, unplaced); err != nil {
		return r, err
	}

	refunds, err := client.Refunds(ctx, from, to)
	if err != nil {
		return r, err
	}
	refundIDs, paymentIDs := []string{}, []string{}
	for _, x := range refunds {
		if x.Status != "failed" {
			refundIDs, paymentIDs = append(refundIDs, x.ID), append(paymentIDs, x.PaymentID)
		}
	}
	if r.UnexpectedRefunds, err = c.store.UnknownRefunds(ctx, client.Name, refundIDs, paymentIDs); err != nil {
		return r, err
	}

	missed.WithLabelValues(client.Name).Add(float64(r.Missed))
	unaccounted.WithLabelValues(client.Name).Set(float64(len(r.Unaccounted)))
	unexpectedRefunds.WithLabelValues(client.Name).Set(float64(len(r.UnexpectedRefunds)))
	lastComparison.WithLabelValues(client.Name).SetToCurrentTime()
	return r, nil
}
