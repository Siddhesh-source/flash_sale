// Package store is the Postgres side of the reservation state machine.
//
// Each transition is a single SQL statement that changes the reservation and
// the sale's stock counters together, and only from the expected state
// (WHERE status = 'reserved'). Running a transition twice changes nothing the
// second time. The sales table's CHECK (held + sold <= total_stock) rejects an
// oversell even if every caller is wrong.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound       = errors.New("not found")
	ErrSaleNotActive  = errors.New("sale is not active")
	ErrSoldOut        = errors.New("sold out")
	ErrAlreadyHolding = errors.New("user already has an active reservation for this sale")
	ErrWrongState     = errors.New("reservation is not in a state that allows this")
)

// Reservation statuses, as in the state machine.
const (
	StatusReserved  = "reserved"
	StatusConfirmed = "confirmed"
	StatusReleased  = "released"
	StatusExpired   = "expired"
	StatusPaid      = "paid"
	StatusFailed    = "failed"
)

type Reservation struct {
	ID        uuid.UUID `json:"id"`
	SaleID    uuid.UUID `json:"sale_id"`
	UserID    string    `json:"user_id"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Order struct {
	ID            uuid.UUID `json:"id"`
	ReservationID uuid.UUID `json:"reservation_id"`
	AmountCents   int64     `json:"amount_cents"`
	Status        string    `json:"status"`
}

type Store struct {
	db *pgxpool.Pool
}

func New(db *pgxpool.Pool) *Store { return &Store{db: db} }

// HoldStock takes one unit of stock for userID and creates a reservation that
// expires after ttl. With a non-empty idempotencyKey, repeating the call
// returns the original reservation instead of holding more stock.
func (s *Store) HoldStock(ctx context.Context, saleID uuid.UUID, userID, idempotencyKey string, ttl time.Duration, reservationIDs ...uuid.UUID) (Reservation, error) {
	reservationID := uuid.New()
	if len(reservationIDs) > 0 {
		reservationID = reservationIDs[0]
	}
	if idempotencyKey != "" {
		if r, err := s.reservationByKey(ctx, saleID, userID, idempotencyKey); !errors.Is(err, ErrNotFound) {
			return r, err
		}
	}

	// The UPDATE only matches while stock remains; if it matches nothing, the
	// INSERT has no row to insert. Both happen in one statement, so a failed
	// INSERT (e.g. the one-per-user index) also undoes the stock change.
	const q = `
		WITH s AS (
			UPDATE sales SET held = held + 1
			WHERE id = $1 AND status = 'active' AND now() >= starts_at AND now() < ends_at
			  AND held + sold < total_stock
			RETURNING id
		), r AS (
			INSERT INTO reservations (id, sale_id, user_id, expires_at, idempotency_key)
			SELECT $2, id, $3, now() + make_interval(secs => $4), NULLIF($5, '') FROM s
			RETURNING id, sale_id, user_id, status, expires_at
		), e AS (
			INSERT INTO outbox (sale_id, event_type, payload)
			SELECT sale_id, 'reservation_reserved', jsonb_build_object('reservation_id', id, 'user_id', user_id)
			FROM r
		)
		SELECT id, sale_id, user_id, status, expires_at FROM r`

	var r Reservation
	err := s.db.QueryRow(ctx, q, saleID, reservationID, userID, ttl.Seconds(), idempotencyKey).
		Scan(&r.ID, &r.SaleID, &r.UserID, &r.Status, &r.ExpiresAt)
	switch {
	case err == nil:
		return r, nil
	case errors.Is(err, pgx.ErrNoRows):
		return Reservation{}, s.whyNoStock(ctx, saleID)
	case uniqueViolation(err, "reservations_idempotency_key"):
		// A concurrent retry with the same key won the race.
		return s.reservationByKey(ctx, saleID, userID, idempotencyKey)
	case uniqueViolation(err, "reservations_one_active_per_user"):
		return Reservation{}, ErrAlreadyHolding
	default:
		return Reservation{}, fmt.Errorf("hold stock: %w", err)
	}
}

// ConfirmReservation turns a live hold into a sale and creates its order.
// Confirming again returns the same order; confirming a released or expired
// reservation fails with ErrWrongState.
func (s *Store) ConfirmReservation(ctx context.Context, reservationID uuid.UUID) (Order, error) {
	const q = `
		WITH r AS (
			UPDATE reservations SET status = 'confirmed', updated_at = now()
			WHERE id = $1 AND status = 'reserved' AND expires_at > now()
			RETURNING id, sale_id, user_id
		), s AS (
			UPDATE sales SET held = held - 1, sold = sold + 1
			FROM r WHERE sales.id = r.sale_id
			RETURNING sales.price_cents
		), o AS (
			INSERT INTO orders (reservation_id, amount_cents)
		SELECT r.id, s.price_cents FROM r CROSS JOIN s
			RETURNING id, reservation_id, amount_cents, status
		), e AS (
			INSERT INTO outbox (sale_id, event_type, payload)
			SELECT r.sale_id, 'reservation_confirmed', jsonb_build_object('reservation_id', r.id, 'order_id', o.id, 'user_id', r.user_id)
			FROM r JOIN o ON o.reservation_id = r.id
		)
		SELECT id, reservation_id, amount_cents, status FROM o`

	o, err := scanOrder(s.db.QueryRow(ctx, q, reservationID))
	if !errors.Is(err, pgx.ErrNoRows) {
		return o, err
	}

	// Nothing changed: either it was already confirmed (return the order) or
	// it can't be confirmed.
	o, err = scanOrder(s.db.QueryRow(ctx,
		`SELECT id, reservation_id, amount_cents, status FROM orders WHERE reservation_id = $1`, reservationID))
	if !errors.Is(err, pgx.ErrNoRows) {
		return o, err
	}
	if _, err := s.Reservation(ctx, reservationID); err != nil {
		return Order{}, err
	}
	return Order{}, ErrWrongState
}

// ReleaseReservation returns a held unit to the pool at the owner's request.
// It reports whether anything changed; a second call returns false.
func (s *Store) ReleaseReservation(ctx context.Context, reservationID uuid.UUID) (bool, error) {
	return s.returnStock(ctx, reservationID, StatusReleased, false)
}

// ExpireReservation returns a held unit whose deadline has passed. It reports
// whether anything changed; a live hold or a second call returns false.
func (s *Store) ExpireReservation(ctx context.Context, reservationID uuid.UUID) (bool, error) {
	return s.returnStock(ctx, reservationID, StatusExpired, true)
}

func (s *Store) returnStock(ctx context.Context, reservationID uuid.UUID, to string, onlyIfExpired bool) (bool, error) {
	const q = `
		WITH r AS (
			UPDATE reservations SET status = $2, updated_at = now()
			WHERE id = $1 AND status = 'reserved' AND (NOT $3 OR expires_at <= now())
			RETURNING sale_id
		), s AS (
			UPDATE sales SET held = held - 1 FROM r WHERE sales.id = r.sale_id
			RETURNING sales.id
		), e AS (
			INSERT INTO outbox (sale_id, event_type, payload)
			SELECT r.sale_id, CASE WHEN $2 = 'expired' THEN 'reservation_expired' ELSE 'reservation_released' END,
				jsonb_build_object('reservation_id', $1)
			FROM r
		)
		SELECT EXISTS (SELECT 1 FROM s)`

	var changed bool
	err := s.db.QueryRow(ctx, q, reservationID, to, onlyIfExpired).Scan(&changed)
	if err != nil {
		return false, fmt.Errorf("%s reservation: %w", to, err)
	}
	return changed, nil
}

// MarkPaid settles a confirmed reservation. Repeated webhook delivery is safe.
func (s *Store) MarkPaid(ctx context.Context, reservationID uuid.UUID) error {
	const q = `
		WITH r AS (
			UPDATE reservations SET status = 'paid', updated_at = now()
			WHERE id = $1 AND status = 'confirmed'
			RETURNING id, sale_id, user_id
		), o AS (
			UPDATE orders SET status = 'paid' WHERE reservation_id = $1 AND EXISTS (SELECT 1 FROM r) RETURNING id
		), e AS (
			INSERT INTO outbox (sale_id, event_type, payload)
			SELECT sale_id, 'payment_paid', jsonb_build_object('reservation_id', r.id, 'user_id', r.user_id)
			FROM r
		)
		SELECT EXISTS (SELECT 1 FROM r)`
	var changed bool
	if err := s.db.QueryRow(ctx, q, reservationID).Scan(&changed); err != nil {
		return fmt.Errorf("mark paid: %w", err)
	}
	return nil
}

// MarkPaymentFailed fails a confirmed reservation and returns its sold unit.
// The conditional transition makes duplicate and out-of-order webhooks harmless.
func (s *Store) MarkPaymentFailed(ctx context.Context, reservationID uuid.UUID) error {
	const q = `
		WITH r AS (
			UPDATE reservations SET status = 'failed', updated_at = now()
			WHERE id = $1 AND status = 'confirmed'
			RETURNING id, sale_id, user_id
		), s AS (
			UPDATE sales SET sold = sold - 1 FROM r WHERE sales.id = r.sale_id
		), o AS (
			UPDATE orders SET status = 'failed' WHERE reservation_id = $1 AND EXISTS (SELECT 1 FROM r)
		), e AS (
			INSERT INTO outbox (sale_id, event_type, payload)
			SELECT sale_id, 'payment_failed', jsonb_build_object('reservation_id', r.id, 'user_id', r.user_id)
			FROM r
		)
		SELECT EXISTS (SELECT 1 FROM r)`
	var changed bool
	if err := s.db.QueryRow(ctx, q, reservationID).Scan(&changed); err != nil {
		return fmt.Errorf("mark payment failed: %w", err)
	}
	return nil
}

type SaleStock struct {
	Total int
	Held  int
	Sold  int
}

func (s *Store) SaleStock(ctx context.Context, saleID uuid.UUID) (SaleStock, error) {
	var stock SaleStock
	err := s.db.QueryRow(ctx, `SELECT total_stock, held, sold FROM sales WHERE id = $1`, saleID).
		Scan(&stock.Total, &stock.Held, &stock.Sold)
	if errors.Is(err, pgx.ErrNoRows) {
		return SaleStock{}, ErrNotFound
	}
	return stock, err
}

func (s *Store) SaleIDs(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM sales ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) ExpireDue(ctx context.Context, limit int) (int, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM reservations WHERE status = 'reserved' AND expires_at <= now() ORDER BY expires_at LIMIT $1`, limit)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	changed := 0
	for _, id := range ids {
		ok, err := s.ExpireReservation(ctx, id)
		if err != nil {
			return changed, err
		}
		if ok {
			changed++
		}
	}
	return changed, nil
}

// Reservation returns one reservation by ID.
func (s *Store) Reservation(ctx context.Context, id uuid.UUID) (Reservation, error) {
	return scanReservation(s.db.QueryRow(ctx,
		`SELECT id, sale_id, user_id, status, expires_at FROM reservations WHERE id = $1`, id))
}

func (s *Store) reservationByKey(ctx context.Context, saleID uuid.UUID, userID, key string) (Reservation, error) {
	return scanReservation(s.db.QueryRow(ctx,
		`SELECT id, sale_id, user_id, status, expires_at FROM reservations
		 WHERE sale_id = $1 AND user_id = $2 AND idempotency_key = $3`, saleID, userID, key))
}

// whyNoStock explains why HoldStock matched no sale row.
func (s *Store) whyNoStock(ctx context.Context, saleID uuid.UUID) error {
	var active, soldOut bool
	err := s.db.QueryRow(ctx,
		`SELECT status = 'active' AND now() >= starts_at AND now() < ends_at, held + sold >= total_stock
		 FROM sales WHERE id = $1`, saleID).Scan(&active, &soldOut)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return fmt.Errorf("hold stock: %w", err)
	case !active:
		return ErrSaleNotActive
	default:
		return ErrSoldOut
	}
}

func scanReservation(row pgx.Row) (Reservation, error) {
	var r Reservation
	err := row.Scan(&r.ID, &r.SaleID, &r.UserID, &r.Status, &r.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Reservation{}, ErrNotFound
	}
	return r, err
}

func scanOrder(row pgx.Row) (Order, error) {
	var o Order
	err := row.Scan(&o.ID, &o.ReservationID, &o.AmountCents, &o.Status)
	return o, err
}

func uniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraint
}
