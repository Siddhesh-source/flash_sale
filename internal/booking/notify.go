package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Notification is news about a booking its owner may have missed.
type Notification struct {
	BookingID uuid.UUID `json:"booking_id"`
	RunID     uuid.UUID `json:"run_id"`
	Kind      string    `json:"kind"` // promoted, not_confirmed, payment_refunded or refund_problem
	At        time.Time `json:"at"`
}

// notify queues news in the transaction that causes it, so the two cannot
// disagree. The same news about a booking is kept once.
func notify(writes *pgx.Batch, kind string, bookingIDs ...uuid.UUID) {
	writes.Queue(`INSERT INTO notifications (user_id, booking_id, kind)
		SELECT user_id, id, $2 FROM bookings WHERE id = ANY ($1) ON CONFLICT DO NOTHING`, bookingIDs, kind)
}

// Notifications returns a user's latest news, newest first.
func (s *Store) Notifications(ctx context.Context, userID uuid.UUID) ([]Notification, error) {
	rows, err := s.db.Query(ctx, `SELECT n.booking_id, k.run_id, n.kind, n.created_at
		FROM notifications n JOIN bookings k ON k.id = n.booking_id
		WHERE n.user_id = $1 ORDER BY n.id DESC LIMIT 20`, userID)
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Notification])
}
