package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Seat is one passenger and their berth.
type Seat struct {
	Passenger
	Berth string `json:"berth,omitempty"` // empty while waiting and once the booking has ended
	Kind  string `json:"kind,omitempty"`

	Reason string `json:"reason,omitempty"` // why this berth, as a code
}

// Step is one thing that happened to a booking or its money.
type Step struct {
	At          time.Time `json:"at"`
	Kind        string    `json:"kind"` // reserved, paid, payment_failed, confirmed, ended, refund_started or refunded
	AmountPaise int64     `json:"amount_paise,omitempty"`
	Reference   string    `json:"reference,omitempty"` // the provider's payment ID
}

// Ticket is a booking with what its owner may see and nobody else.
type Ticket struct {
	Booking Booking
	Seats   []Seat
	History []Step // oldest first
}

// Ticket reads a user's own booking in full.
func (s *Store) Ticket(ctx context.Context, id, userID uuid.UUID) (Ticket, error) {
	b, err := s.Get(ctx, id, userID)
	if err != nil {
		return Ticket{}, err
	}
	t := Ticket{Booking: b}
	reads := &pgx.Batch{}
	reads.Queue(`SELECT p.name, p.age, p.gender, p.needs_lower, p.wish, p.reason, coalesce(b.coach || '-' || b.number, ''), coalesce(b.kind, '')
		FROM passengers p LEFT JOIN allocations a ON a.passenger_id = p.id AND a.active LEFT JOIN berths b ON b.id = a.berth_id
		WHERE p.booking_id = $1 ORDER BY b.coach, b.number, p.id`, id).Query(func(rows pgx.Rows) (err error) {
		t.Seats, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Seat, error) {
			var p Seat
			err := row.Scan(&p.Name, &p.Age, &p.Gender, &p.NeedsLower, &p.Wish, &p.Reason, &p.Berth, &p.Kind)
			return p, err
		})
		return err
	})
	// nth orders steps that one transaction made, which share their time.
	reads.Queue(`
		SELECT at, kind, amount, reference FROM (
			SELECT created_at AS at, 1 AS nth, 'reserved' AS kind, 0::bigint AS amount, '' AS reference FROM bookings WHERE id = $1
			UNION ALL
			SELECT updated_at, 2, CASE status WHEN 'captured' THEN 'paid' ELSE 'payment_failed' END, amount_paise, provider_payment_id
			FROM payments WHERE booking_id = $1
			UNION ALL
			SELECT created_at, 3, 'confirmed', 0, '' FROM notifications WHERE booking_id = $1 AND kind = 'promoted'
			UNION ALL
			SELECT updated_at, 4, 'ended', 0, '' FROM bookings WHERE id = $1 AND status IN ('released', 'expired', 'cancelled', 'chart_cancelled')
			UNION ALL
			SELECT r.requested_at, 5, 'refund_started', r.amount_paise, p.provider_payment_id
			FROM refunds r JOIN payments p ON p.id = r.payment_id WHERE p.booking_id = $1
			UNION ALL
			SELECT r.updated_at, 6, 'refunded', r.amount_paise, p.provider_payment_id
			FROM refunds r JOIN payments p ON p.id = r.payment_id WHERE p.booking_id = $1 AND r.status = 'processed'
		) steps ORDER BY at, nth`, id).Query(func(rows pgx.Rows) (err error) {
		t.History, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Step])
		return err
	})
	if err := s.db.SendBatch(ctx, reads).Close(); err != nil {
		return Ticket{}, fmt.Errorf("read ticket: %w", err)
	}
	return t, nil
}
