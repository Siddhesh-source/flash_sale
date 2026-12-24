package booking

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// OpenPool connects to a migrated database and returns once every connection
// is warm. A cold connection plans its queries during its first hold, while
// everyone else on that run waits for the lock. Connections opened later are
// warmed before their first use too.
func OpenPool(ctx context.Context, url string, conns int) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	cfg.MaxConns = int32(conns)
	cfg.MinConns = cfg.MaxConns
	cfg.AfterConnect = warm
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	// Holding every connection at once forces the pool to open them all.
	held := make([]*pgxpool.Conn, 0, conns)
	defer func() {
		for _, c := range held {
			c.Release()
		}
	}()
	for range conns {
		c, err := db.Acquire(ctx)
		if err != nil {
			for _, h := range held {
				h.Release()
			}
			held = nil
			db.Close()
			return nil, fmt.Errorf("warm postgres connection: %w", err)
		}
		held = append(held, c)
	}
	return db, nil
}

var errRollback = errors.New("roll back")

// warm makes and ends holds on a run that only this transaction can see, then
// rolls everything back.
func warm(ctx context.Context, conn *pgx.Conn) error {
	s := &Store{rules: DefaultRules()}
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		runID, err := s.createRun(ctx, tx, NewRun{
			OriginDate: time.Now(), Class: ThreeAC, Provider: "fakepay", Coaches: 1,
			OpensAt: time.Now().Add(-time.Hour), ChartAt: time.Now().Add(time.Hour),
		})
		if err != nil {
			return err
		}
		// Postgres settles on a reusable plan after five executions.
		for range 6 {
			req := HoldRequest{
				RunID: runID, UserID: uuid.New(), From: 0, To: 1, IdempotencyKey: "warm",
				Passengers: []Passenger{{Name: "Warm", Age: 30, Gender: "X"}},
			}
			if _, err := tx.Exec(ctx, `INSERT INTO users (id, display_name, recovery_hash)
				VALUES ($1, 'Warm', $2)`, req.UserID, req.UserID[:]); err != nil {
				return err
			}
			b, err := s.hold(ctx, tx, req, []byte{0})
			if err != nil {
				return err
			}
			if err := s.release(ctx, tx, runID, b.ID); err != nil {
				return err
			}
			if _, err := promote(ctx, tx, lockedRun{id: runID}, &pgx.Batch{}); err != nil {
				return err
			}
		}
		// Run the commit-time checks as well.
		if _, err := tx.Exec(ctx, `SET CONSTRAINTS ALL IMMEDIATE`); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		return fmt.Errorf("warm connection: %w", err)
	}
	return nil
}
