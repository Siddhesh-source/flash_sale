package booking

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ErrTicketsOpen means that an account still has something on a train that has
// no chart yet.
var ErrTicketsOpen = errors.New("this account still has tickets or holds")

// MoveBookings gives everything a guest has to an account and closes the guest,
// or does nothing. It locks like a booking does: the runs first, then the
// users. A booking of the guest that is on its way at this moment is either
// moved, or finds the guest closed.
//
// An account may then have two bookings on one train. Both are kept, because
// they were promised.
//
// The guest must be saved first. Otherwise there is no row to lock, and a
// booking made at this moment would stay with a guest nobody can open.
func (s *Store) MoveBookings(ctx context.Context, guest, account uuid.UUID) error {
	for range 5 {
		done, err := s.moveBookings(ctx, guest, account)
		if done || err != nil {
			return err
		}
	}
	return errors.New("move bookings: the guest keeps booking")
}

func (s *Store) moveBookings(ctx context.Context, guest, account uuid.UUID) (done bool, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT run_id FROM bookings WHERE user_id = $1`, guest)
		if err != nil {
			return err
		}
		runs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM runs WHERE id = ANY ($1) ORDER BY id FOR UPDATE`, runs); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id IN ($1, $2) ORDER BY id FOR NO KEY UPDATE`, guest, account); err != nil {
			return err
		}
		var newRun, open, guestOpen bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bookings WHERE user_id = $1 AND run_id <> ALL ($3)),
			EXISTS (SELECT 1 FROM users WHERE id = $2 AND closed_at IS NULL),
			EXISTS (SELECT 1 FROM users WHERE id = $1 AND closed_at IS NULL AND verified_at IS NULL)`, guest, account, runs).Scan(&newRun, &open, &guestOpen); err != nil {
			return err
		}
		if !open {
			return ErrNoAccount
		}
		if !guestOpen { // moved already, or an account of its own by now
			done = true
			return nil
		}
		if newRun {
			return nil // booked while we waited for the locks; start again with that run
		}
		done = true
		writes := &pgx.Batch{}
		writes.Queue(`UPDATE bookings b SET user_id = $2, moved = true, idempotency_key = CASE WHEN EXISTS (
				SELECT 1 FROM bookings o WHERE o.run_id = b.run_id AND o.user_id = $2 AND o.idempotency_key = b.idempotency_key)
			THEN b.idempotency_key || ' ' || b.id ELSE b.idempotency_key END WHERE user_id = $1`, guest, account)
		writes.Queue(`UPDATE notifications SET user_id = $2 WHERE user_id = $1`, guest, account)
		writes.Queue(closeUser, guest)
		writes.Queue(`UPDATE sessions SET ended_at = now() WHERE user_id = $1 AND ended_at IS NULL`, guest)
		return tx.SendBatch(ctx, writes).Close()
	})
	if err != nil {
		return false, fmt.Errorf("move bookings: %w", err)
	}
	return done, nil
}

// closeUser also replaces the recovery code with one that nobody has.
const closeUser = `UPDATE users SET closed_at = now(), display_name = 'Closed', email = NULL, passengers = '[]', recovery_hash = sha256(gen_random_uuid()::text::bytea) WHERE id = $1`

// DeleteAccount removes who a user is and keeps what was sold: bookings, amounts
// and berths stay, without names. It is refused while a train could still leave
// with them.
func (s *Store) DeleteAccount(ctx context.Context, user uuid.UUID) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// A booking locks its user too, so none can slip in after the check.
		var open bool
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, user); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bookings k JOIN runs r ON r.id = k.run_id
			WHERE k.user_id = $1 AND k.status IN ('held', 'wl_offered', 'waitlisted', 'booked') AND r.charted_at IS NULL)`, user).Scan(&open); err != nil {
			return err
		}
		if open {
			return ErrTicketsOpen
		}
		writes := &pgx.Batch{}
		writes.Queue(`UPDATE passengers SET name = 'Erased', needs_lower = false, wish = '', reason = ''
			WHERE booking_id IN (SELECT id FROM bookings WHERE user_id = $1)`, user)
		writes.Queue(`DELETE FROM email_codes WHERE email IN (SELECT subject FROM identities WHERE user_id = $1 AND provider = 'email')`, user)
		writes.Queue(`DELETE FROM identities WHERE user_id = $1`, user)
		writes.Queue(`UPDATE sessions SET ended_at = coalesce(ended_at, now()), device = '' WHERE user_id = $1`, user)
		writes.Queue(closeUser, user)
		return tx.SendBatch(ctx, writes).Close()
	})
	if err != nil {
		return fmt.Errorf("delete account: %w", err)
	}
	return nil
}

const maxSaved = 8

// SavedPassengers are the people an account books for often.
func (s *Store) SavedPassengers(ctx context.Context, user uuid.UUID) ([]Passenger, error) {
	list := []Passenger{}
	err := s.db.QueryRow(ctx, `SELECT passengers FROM users WHERE id = $1`, user).Scan(&list)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) { // a guest who never booked has no row
		return nil, fmt.Errorf("read saved passengers: %w", err)
	}
	return list, nil
}

// SavePassengers replaces the whole list. Guests have none, because anyone who
// uses their browser could read it.
func (s *Store) SavePassengers(ctx context.Context, user uuid.UUID, list []Passenger) error {
	if len(list) > maxSaved {
		return fmt.Errorf("%w: an account keeps up to %d passengers", ErrInvalid, maxSaved)
	}
	if err := checkPassengers(list); err != nil {
		return err
	}
	if list == nil {
		list = []Passenger{}
	}
	done, err := s.db.Exec(ctx, `UPDATE users SET passengers = $2 WHERE id = $1 AND verified_at IS NOT NULL AND closed_at IS NULL`, user, list)
	if err != nil {
		return fmt.Errorf("save passengers: %w", err)
	}
	if done.RowsAffected() == 0 {
		return ErrGuest
	}
	return nil
}
