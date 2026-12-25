package booking

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrPaymentClosed = errors.New("the time to pay for this booking has passed")
	ErrAlreadyPaid   = errors.New("this booking is already paid for")
	ErrTerms         = errors.New("the current refund terms must be accepted")
	ErrCannotAccept  = errors.New("this payment cannot buy its booking any more; refund it")
)

// TermsVersion names the refund terms a passenger accepts before paying.
const TermsVersion = "2026-12-24.2"

// Currency is the only one we charge in.
const Currency = "INR"

// Order is a payment order at a provider, for one booking.
type Order struct {
	ID          uuid.UUID
	BookingID   uuid.UUID
	Provider    string
	ProviderID  string
	AmountPaise int64
}

// Payment is what a provider says about one attempt to pay.
type Payment struct {
	Provider        string
	ID              string // the provider's payment ID; settlement happens once per ID
	OrderID         string // the provider's order ID
	AmountPaise     int64
	Currency        string
	AlreadyRefunded bool // someone gave money back before we saw the payment
}

// AcceptTerms records consent and checks that payment may start. It returns
// the current order if there is one; otherwise only BookingID, Provider and
// AmountPaise are set, and the caller creates the order.
func (s *Store) AcceptTerms(ctx context.Context, id, userID uuid.UUID, terms string) (Order, error) {
	if terms != TermsVersion {
		return Order{}, ErrTerms
	}
	b, err := s.Get(ctx, id, userID)
	if err != nil {
		return Order{}, err
	}
	switch b.Status {
	case Held, Offered:
	case Booked, Waitlisted:
		return Order{}, ErrAlreadyPaid
	default:
		return Order{}, ErrPaymentClosed
	}
	o := Order{BookingID: id}
	var orderID *uuid.UUID
	var providerID *string
	err = s.db.QueryRow(ctx, `
		WITH agreed AS (
			UPDATE bookings SET terms_version = $2,
				terms_accepted_at = CASE WHEN terms_version = $2 THEN terms_accepted_at ELSE clock_timestamp() END
			WHERE id = $1 AND status IN ('held', 'wl_offered') AND clock_timestamp() < pay_by - make_interval(secs => $3)
			RETURNING id, run_id, fare_paise
		)
		SELECT r.provider, a.fare_paise, o.id, o.provider_order_id
		FROM agreed a JOIN runs r ON r.id = a.run_id
		LEFT JOIN payment_orders o ON o.booking_id = a.id AND o.current`,
		id, terms, s.rules.LastPayment.Seconds()).Scan(&o.Provider, &o.AmountPaise, &orderID, &providerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, ErrPaymentClosed
	}
	if err != nil {
		return Order{}, fmt.Errorf("accept terms: %w", err)
	}
	if orderID != nil {
		o.ID, o.ProviderID = *orderID, *providerID
	}
	return o, nil
}

// SaveOrder keeps an order made at the provider and returns the booking's
// current one. If two requests raced, the first saved order wins and the other
// is kept only to be watched.
func (s *Store) SaveOrder(ctx context.Context, o Order) (Order, error) {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM bookings WHERE id = $1 FOR UPDATE`, o.BookingID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO payment_orders (booking_id, provider, provider_order_id, amount_paise, current, next_check_at, watch_until)
			SELECT $1, $2, $3, $4, NOT EXISTS (SELECT 1 FROM payment_orders WHERE booking_id = $1 AND current),
			       now() + interval '10 seconds', now() + make_interval(secs => $5)
			ON CONFLICT (provider, provider_order_id) DO NOTHING`,
			o.BookingID, o.Provider, o.ProviderID, o.AmountPaise, s.rules.WatchOrders.Seconds()); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT id, provider_order_id FROM payment_orders WHERE booking_id = $1 AND current`,
			o.BookingID).Scan(&o.ID, &o.ProviderID)
	})
	if err != nil {
		return Order{}, fmt.Errorf("save order: %w", err)
	}
	return o, nil
}

// MarkSubmitted records that Checkout reported success to the browser. It is
// shown as "processing" and never issues a ticket.
func (s *Store) MarkSubmitted(ctx context.Context, orderID uuid.UUID) error {
	_, err := s.db.Exec(ctx, `UPDATE payment_orders
		SET submitted_at = coalesce(submitted_at, clock_timestamp()), next_check_at = clock_timestamp()
		WHERE id = $1`, orderID)
	if err != nil {
		return fmt.Errorf("mark order submitted: %w", err)
	}
	return nil
}

// OrderFor finds one of a user's own orders.
func (s *Store) OrderFor(ctx context.Context, bookingID, userID uuid.UUID, providerOrderID string) (Order, error) {
	var o Order
	err := s.db.QueryRow(ctx, `
		SELECT o.id, o.booking_id, o.provider, o.provider_order_id, o.amount_paise
		FROM payment_orders o JOIN bookings k ON k.id = o.booking_id
		WHERE k.id = $1 AND k.user_id = $2 AND o.provider_order_id = $3`,
		bookingID, userID, providerOrderID).Scan(&o.ID, &o.BookingID, &o.Provider, &o.ProviderID, &o.AmountPaise)
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, ErrNotFound
	}
	if err != nil {
		return Order{}, fmt.Errorf("read order: %w", err)
	}
	return o, nil
}

// orderAt finds which booking and run a provider's order belongs to.
func (s *Store) orderAt(ctx context.Context, provider, providerOrderID string) (o Order, runID uuid.UUID, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT o.id, o.booking_id, o.provider, o.provider_order_id, o.amount_paise, k.run_id
		FROM payment_orders o JOIN bookings k ON k.id = o.booking_id
		WHERE o.provider = $1 AND o.provider_order_id = $2`, provider, providerOrderID).
		Scan(&o.ID, &o.BookingID, &o.Provider, &o.ProviderID, &o.AmountPaise, &runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, uuid.Nil, ErrNotFound
	}
	if err != nil {
		return Order{}, uuid.Nil, fmt.Errorf("find order: %w", err)
	}
	return o, runID, nil
}

// PaymentFailed records a failed attempt. The hold stays and may be paid
// again. A failure reported after a capture changes nothing.
func (s *Store) PaymentFailed(ctx context.Context, p Payment) error {
	o, _, err := s.orderAt(ctx, p.Provider, p.OrderID)
	if errors.Is(err, ErrNotFound) {
		return nil // no money moved
	}
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `
		INSERT INTO payments (order_id, booking_id, provider, provider_payment_id, amount_paise, currency, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'failed') ON CONFLICT (provider, provider_payment_id) DO NOTHING`,
		o.ID, o.BookingID, p.Provider, p.ID, p.AmountPaise, p.Currency)
	if err != nil {
		return fmt.Errorf("record failed payment: %w", err)
	}
	return nil
}

// Settle gives captured money its place: a ticket, a refund or a review. The
// webhook, the poller and the comparison with the provider all end here, and
// a repeat for the same payment ID changes nothing.
//
// One rule decides a late payment: it buys the ticket, or the place on the
// waitlist, if that is still kept when this runs, whatever time the provider
// reports.
func (s *Store) Settle(ctx context.Context, p Payment) error {
	o, runID, err := s.orderAt(ctx, p.Provider, p.OrderID)
	if errors.Is(err, ErrNotFound) {
		_, err := s.db.Exec(ctx, insertCaptured, nil, nil, p.Provider, p.ID, p.AmountPaise, p.Currency, "review", "unknown order")
		if err != nil {
			return fmt.Errorf("record payment for unknown order: %w", err)
		}
		return nil
	}
	if err != nil {
		return err
	}

	return s.change(ctx, runID, func(tx pgx.Tx, _ lockedRun, writes *pgx.Batch) ([]Change, error) {
		var settled bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payments
			WHERE provider = $1 AND provider_payment_id = $2 AND status = 'captured')`, p.Provider, p.ID).Scan(&settled); err != nil {
			return nil, fmt.Errorf("find payment: %w", err)
		}
		if settled {
			return nil, nil
		}
		b, err := scanBooking(tx.QueryRow(ctx, selectBooking+`WHERE k.id = $1`, o.BookingID))
		if err != nil {
			return nil, err
		}

		disposition, reason := "ticket", ""
		switch {
		case p.AmountPaise != o.AmountPaise || p.Currency != Currency:
			disposition, reason = "review", "amount or currency does not match the order"
		case p.AlreadyRefunded:
			disposition, reason = "review", "money was returned at the provider first"
		case b.Status == Booked || b.Status == Waitlisted:
			disposition, reason = "refund", "the ticket was already paid for"
		case !b.unpaid():
			disposition, reason = "refund", "the booking had ended"
		}
		writes.Queue(insertCaptured, o.ID, o.BookingID, p.Provider, p.ID, p.AmountPaise, p.Currency, disposition, reason)
		switch disposition {
		case "refund":
			writes.Queue(refundInFull, p.Provider, p.ID)
			notify(writes, "payment_refunded", b.ID)
		case "ticket":
			return paidFor(ctx, tx, writes, b)
		}
		return nil, nil
	})
}

const insertCaptured = `
	INSERT INTO payments (order_id, booking_id, provider, provider_payment_id, amount_paise, currency, status, disposition, reason)
	VALUES ($1, $2, $3, $4, $5, $6, 'captured', $7, $8)
	ON CONFLICT (provider, provider_payment_id) DO UPDATE
		SET status = 'captured', disposition = excluded.disposition, reason = excluded.reason,
		    amount_paise = excluded.amount_paise, currency = excluded.currency, updated_at = now()
		WHERE payments.status = 'failed'`

const refundInFull = `
	INSERT INTO refunds (payment_id, payment_paise, amount_paise)
	SELECT id, amount_paise, amount_paise FROM payments WHERE provider = $1 AND provider_payment_id = $2`

// unpaid reports whether captured money may still buy this booking.
func (b Booking) unpaid() bool { return b.Status == Held || b.Status == Offered }

// paidFor queues what the money bought: a ticket or a place on the waitlist.
func paidFor(ctx context.Context, tx pgx.Tx, writes *pgx.Batch, b Booking) ([]Change, error) {
	if b.Status == Offered {
		return joinWaitlist(ctx, tx, writes, b)
	}
	return bookNow(writes, b)
}

// bookNow queues the ticket for a paid booking that has its berths.
func bookNow(writes *pgx.Batch, b Booking) ([]Change, error) {
	pnr, err := newPNR()
	if err != nil {
		return nil, err
	}
	writes.Queue(`UPDATE bookings SET status = 'booked', pnr = $2, updated_at = now() WHERE id = $1`, b.ID, pnr)
	return []Change{changeFor(b, Booked)}, nil
}

// newPNR is random, so one ticket's number says nothing about another's. A
// clash is refused by the database and the settlement is tried again.
func newPNR() (string, error) {
	const letters = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ" // 32, without lookalikes
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("make PNR: %w", err)
	}
	for i, b := range raw {
		raw[i] = letters[b%32]
	}
	return "DEMO-" + string(raw), nil
}

// ResolveReview ends a review by hand: accept lets the payment buy its
// booking, otherwise the money goes back. Doing it twice changes nothing.
func (s *Store) ResolveReview(ctx context.Context, paymentID uuid.UUID, accept bool, actor string) error {
	var runID *uuid.UUID
	err := s.db.QueryRow(ctx, `SELECT k.run_id FROM payments p LEFT JOIN bookings k ON k.id = p.booking_id
		WHERE p.id = $1`, paymentID).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("find review: %w", err)
	}
	resolve := func(tx pgx.Tx, writes *pgx.Batch) ([]Change, error) {
		var bookingID *uuid.UUID
		var provider, providerID, disposition string
		err := tx.QueryRow(ctx, `SELECT booking_id, provider, provider_payment_id, coalesce(disposition, '')
			FROM payments WHERE id = $1 FOR UPDATE`, paymentID).Scan(&bookingID, &provider, &providerID, &disposition)
		if err != nil {
			return nil, fmt.Errorf("read review: %w", err)
		}
		if disposition != "review" {
			return nil, nil
		}
		action, next := "review refunded", "refund"
		var changes []Change
		if accept {
			if bookingID == nil {
				return nil, ErrCannotAccept
			}
			b, err := scanBooking(tx.QueryRow(ctx, selectBooking+`WHERE k.id = $1`, *bookingID))
			if err != nil {
				return nil, err
			}
			if !b.unpaid() {
				return nil, ErrCannotAccept
			}
			action, next = "review accepted", "ticket"
			if changes, err = paidFor(ctx, tx, writes, b); err != nil {
				return nil, err
			}
		}
		writes.Queue(`UPDATE payments SET disposition = $2, updated_at = now() WHERE id = $1`, paymentID, next)
		if !accept {
			writes.Queue(refundInFull, provider, providerID)
			if bookingID != nil {
				notify(writes, "payment_refunded", *bookingID)
			}
		}
		writes.Queue(`INSERT INTO operator_actions (actor, action, subject) VALUES ($1, $2, $3)`, actor, action, "payment "+paymentID.String())
		return changes, nil
	}
	if runID != nil {
		return s.change(ctx, *runID, func(tx pgx.Tx, _ lockedRun, writes *pgx.Batch) ([]Change, error) { return resolve(tx, writes) })
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		writes := &pgx.Batch{}
		if _, err := resolve(tx, writes); err != nil || writes.Len() == 0 {
			return err
		}
		return tx.SendBatch(ctx, writes).Close()
	})
}

// OrdersToCheck claims orders whose payments should be read from the provider.
// Each claim sets the next check, so replicas share the work. Checks are
// frequent while berths are held, then slow down until the order is too old to
// be paid.
func (s *Store) OrdersToCheck(ctx context.Context, limit int) ([]Order, error) {
	rows, err := s.db.Query(ctx, `
		WITH due AS (
			SELECT o.id FROM payment_orders o
			WHERE o.next_check_at <= clock_timestamp() AND o.watch_until > clock_timestamp()
			ORDER BY o.next_check_at LIMIT $1 FOR UPDATE SKIP LOCKED
		)
		UPDATE payment_orders o SET next_check_at = clock_timestamp() + CASE
			WHEN k.status IN ('held', 'wl_offered') THEN interval '10 seconds'
			ELSE least(greatest((clock_timestamp() - o.created_at) / 4, interval '1 minute'), interval '1 hour') END
		FROM due, bookings k WHERE o.id = due.id AND k.id = o.booking_id
		RETURNING o.id, o.booking_id, o.provider, o.provider_order_id, o.amount_paise`, limit)
	if err != nil {
		return nil, fmt.Errorf("find orders to check: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Order, error) {
		var o Order
		err := row.Scan(&o.ID, &o.BookingID, &o.Provider, &o.ProviderID, &o.AmountPaise)
		return o, err
	})
}

// Refund is money on its way back.
type Refund struct {
	ID          uuid.UUID
	Provider    string
	PaymentID   string // the provider's
	AmountPaise int64
	Status      string
	Attempt     int
}

// Key identifies one attempt at the provider. A timeout repeats the same key; a
// definite failure moves to the next attempt and so to a new key.
func (r Refund) Key() string { return fmt.Sprintf("%s-%d", r.ID, r.Attempt) }

// RefundsToSend claims refunds that need a call to the provider. The new
// attempt number is saved before anything is sent, so a crash cannot reuse it.
func (s *Store) RefundsToSend(ctx context.Context, limit int) ([]Refund, error) {
	rows, err := s.db.Query(ctx, `
		WITH due AS (
			SELECT id FROM refunds WHERE status <> 'processed' AND next_try_at <= clock_timestamp()
			ORDER BY next_try_at LIMIT $1 FOR UPDATE SKIP LOCKED
		)
		UPDATE refunds r SET
			attempt = r.attempt + (r.status = 'failed')::int,
			status = CASE r.status WHEN 'failed' THEN 'requested' ELSE r.status END,
			provider_refund_id = CASE r.status WHEN 'failed' THEN NULL ELSE r.provider_refund_id END,
			tries = r.tries + 1,
			next_try_at = clock_timestamp() + least(interval '1 minute' * power(2, least(r.tries, 6)), interval '1 hour')
		FROM due, payments p WHERE r.id = due.id AND p.id = r.payment_id
		RETURNING r.id, p.provider, p.provider_payment_id, r.amount_paise, r.status, r.attempt`, limit)
	if err != nil {
		return nil, fmt.Errorf("find refunds to send: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Refund, error) {
		var r Refund
		err := row.Scan(&r.ID, &r.Provider, &r.PaymentID, &r.AmountPaise, &r.Status, &r.Attempt)
		return r, err
	})
}

// RefundResult saves what the provider said about one attempt. A processed
// refund never changes again. The passenger is told about a failure.
func (s *Store) RefundResult(ctx context.Context, r Refund, status, providerRefundID, problem string) error {
	_, err := s.db.Exec(ctx, `
		WITH saved AS (
			UPDATE refunds SET status = $3, provider_refund_id = coalesce(nullif($4, ''), provider_refund_id),
			                   last_error = $5, updated_at = clock_timestamp()
			WHERE id = $1 AND attempt = $2 AND status <> 'processed'
			RETURNING payment_id, status
		)
		INSERT INTO notifications (user_id, booking_id, kind)
		SELECT k.user_id, k.id, 'refund_problem'
		FROM saved JOIN payments p ON p.id = saved.payment_id JOIN bookings k ON k.id = p.booking_id
		WHERE saved.status = 'failed' ON CONFLICT DO NOTHING`, r.ID, r.Attempt, status, providerRefundID, problem)
	if err != nil {
		return fmt.Errorf("save refund result: %w", err)
	}
	return nil
}

// RefundNews makes a payment's refund due now, because the provider said
// something about it. The worker then reads the refund's true state.
func (s *Store) RefundNews(ctx context.Context, provider, providerPaymentID string) error {
	_, err := s.db.Exec(ctx, `
		UPDATE refunds r SET next_try_at = clock_timestamp() FROM payments p
		WHERE p.id = r.payment_id AND p.provider = $1 AND p.provider_payment_id = $2 AND r.status <> 'processed'`,
		provider, providerPaymentID)
	if err != nil {
		return fmt.Errorf("refund news: %w", err)
	}
	return nil
}

// Event is a verified webhook waiting to be applied.
type Event struct {
	Provider, ID string
	Body         []byte
}

// SaveEvent keeps a webhook before we answer it. A repeat is dropped.
func (s *Store) SaveEvent(ctx context.Context, e Event) error {
	_, err := s.db.Exec(ctx, `INSERT INTO payment_events (provider, event_id, body) VALUES ($1, $2, $3)
		ON CONFLICT DO NOTHING`, e.Provider, e.ID, e.Body)
	if err != nil {
		return fmt.Errorf("save payment event: %w", err)
	}
	return nil
}

// EventsToApply claims saved webhooks. One that is not marked done comes back,
// also after a crash.
func (s *Store) EventsToApply(ctx context.Context, limit int) ([]Event, error) {
	rows, err := s.db.Query(ctx, `
		WITH due AS (
			SELECT provider, event_id FROM payment_events
			WHERE processed_at IS NULL AND next_try_at <= clock_timestamp()
			ORDER BY next_try_at LIMIT $1 FOR UPDATE SKIP LOCKED
		)
		UPDATE payment_events e SET tries = e.tries + 1,
			next_try_at = clock_timestamp() + least(interval '5 seconds' * power(2, least(e.tries, 10)), interval '1 hour')
		FROM due WHERE e.provider = due.provider AND e.event_id = due.event_id
		RETURNING e.provider, e.event_id, e.body`, limit)
	if err != nil {
		return nil, fmt.Errorf("find payment events: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Event])
}

// EventDone marks a webhook applied, or records why it could not be read. The
// body of an applied one goes, because it may hold the payer's email and phone.
func (s *Store) EventDone(ctx context.Context, e Event, problem string) error {
	_, err := s.db.Exec(ctx, `UPDATE payment_events SET processed_at = clock_timestamp(), last_error = $3,
			body = CASE WHEN $3 = '' THEN ''::bytea ELSE body END
		WHERE provider = $1 AND event_id = $2`, e.Provider, e.ID, problem)
	if err != nil {
		return fmt.Errorf("finish payment event: %w", err)
	}
	return nil
}

// Money is what a passenger is told about their payment.
type Money struct {
	State       string    `json:"state"` // none, processing, failed, paid, refunding, refund_delayed, refunded or review
	AmountPaise int64     `json:"amount_paise,omitempty"`
	Reference   string    `json:"reference,omitempty"` // the provider's payment ID
	ExtraRefund *Money    `json:"extra_refund,omitempty"`
	at          time.Time // when it was recorded
	bought      bool      // this money paid for the ticket or waitlist place
}

// MoneyFor reads the payment state of several bookings at once.
func (s *Store) MoneyFor(ctx context.Context, bookingIDs ...uuid.UUID) (map[uuid.UUID]Money, error) {
	rows, err := s.db.Query(ctx, `
		SELECT p.booking_id, p.provider_payment_id, coalesce(r.amount_paise, p.amount_paise), p.updated_at,
		       CASE WHEN p.status = 'failed' THEN 'failed'
		            WHEN p.disposition = 'ticket' AND r.id IS NULL THEN 'paid'
		            WHEN p.disposition = 'review' THEN 'review'
		            WHEN r.status = 'processed' THEN 'refunded'
		            WHEN r.status = 'failed' OR r.attempt > 1 OR r.requested_at < clock_timestamp() - make_interval(secs => $2) THEN 'refund_delayed'
		            ELSE 'refunding' END, coalesce(p.disposition = 'ticket', false)
		FROM payments p LEFT JOIN refunds r ON r.payment_id = p.id
		WHERE p.booking_id = ANY ($1)
		UNION ALL
		SELECT booking_id, '', amount_paise, submitted_at, 'processing', false FROM payment_orders
		WHERE booking_id = ANY ($1) AND submitted_at IS NOT NULL
		ORDER BY 4`, bookingIDs, s.rules.RefundLimit.Seconds())
	if err != nil {
		return nil, fmt.Errorf("read payment state: %w", err)
	}
	out := map[uuid.UUID]Money{}
	for _, id := range bookingIDs {
		out[id] = Money{State: "none"}
	}
	// Captured money outranks an attempt that failed or has no answer yet.
	captured := func(m Money) bool { return m.State != "none" && m.State != "failed" && m.State != "processing" }
	var id uuid.UUID
	var next Money
	_, err = pgx.ForEachRow(rows, []any{&id, &next.Reference, &next.AmountPaise, &next.at, &next.State, &next.bought}, func() error {
		now, m := out[id], next
		switch {
		case !captured(now):
			out[id] = m
		case !captured(m):
		case now.bought:
			now.ExtraRefund = &m
			out[id] = now
		case m.bought:
			m.ExtraRefund = &now
			out[id] = m
		default:
			out[id] = m
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read payment state: %w", err)
	}
	return out, nil
}

// Attention is money that a person must look at. Its goal is to be empty.
type Attention struct {
	PaymentID   uuid.UUID `json:"payment_id"`
	Provider    string    `json:"provider"`
	Reference   string    `json:"reference"`
	AmountPaise int64     `json:"amount_paise"`
	Kind        string    `json:"kind"` // review or refund
	Reason      string    `json:"reason"`
	Since       time.Time `json:"since"`
	Overdue     bool      `json:"overdue"`
}

// NeedsAttention lists reviews and unfinished refunds, oldest first. Overdue
// means a failed refund, or anything open past its limit.
func (s *Store) NeedsAttention(ctx context.Context) ([]Attention, error) {
	rows, err := s.db.Query(ctx, `
		SELECT * FROM (
			SELECT id, provider, provider_payment_id, amount_paise, 'review', reason, updated_at AS since,
			       updated_at < clock_timestamp() - make_interval(secs => $1)
			FROM payments WHERE disposition = 'review'
			UNION ALL
			SELECT p.id, p.provider, p.provider_payment_id, r.amount_paise, 'refund',
			       p.reason || CASE WHEN r.last_error = '' THEN '' ELSE ': ' || r.last_error END, r.requested_at,
			       r.status = 'failed' OR r.attempt > 1 OR r.requested_at < clock_timestamp() - make_interval(secs => $2)
			FROM refunds r JOIN payments p ON p.id = r.payment_id WHERE r.status <> 'processed'
		) x ORDER BY since LIMIT 500`, s.rules.ReviewLimit.Seconds(), s.rules.RefundLimit.Seconds())
	if err != nil {
		return nil, fmt.Errorf("list money needing attention: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Attention])
}

// Unplaced returns the captured payment IDs that have no place in our records.
func (s *Store) Unplaced(ctx context.Context, provider string, paymentIDs []string) ([]string, error) {
	rows, err := s.db.Query(ctx, `
		SELECT x FROM unnest($2::text[]) x WHERE NOT EXISTS (
			SELECT 1 FROM payments p LEFT JOIN bookings k ON k.id = p.booking_id
			WHERE p.provider = $1 AND p.provider_payment_id = x AND (
				p.disposition = 'review'
				OR (p.disposition = 'ticket' AND k.status IN ('booked', 'waitlisted', 'cancelled', 'chart_cancelled'))
				OR EXISTS (SELECT 1 FROM refunds r WHERE r.payment_id = p.id)))`, provider, paymentIDs)
	if err != nil {
		return nil, fmt.Errorf("compare payments: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// UnknownRefunds takes the provider's refunds, as matching lists of refund and
// payment IDs. It returns those that took money from our payments without us
// asking.
func (s *Store) UnknownRefunds(ctx context.Context, provider string, refundIDs, paymentIDs []string) ([]string, error) {
	rows, err := s.db.Query(ctx, `
		SELECT x.refund FROM unnest($2::text[], $3::text[]) x (refund, payment)
		JOIN payments p ON p.provider = $1 AND p.provider_payment_id = x.payment
		WHERE NOT EXISTS (SELECT 1 FROM refunds r WHERE r.payment_id = p.id AND r.provider_refund_id = x.refund)`,
		provider, refundIDs, paymentIDs)
	if err != nil {
		return nil, fmt.Errorf("compare refunds: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
