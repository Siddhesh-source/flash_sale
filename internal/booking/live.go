package booking

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Revision is one transaction on a run, as the public may see it.
type Revision struct {
	Revision int64        `json:"revision"`
	At       time.Time    `json:"at"`
	Changes  []LiveChange `json:"changes"`
}

// LiveChange is a Change without the booking ID: berth, legs and state only.
type LiveChange struct {
	Kind           Status   `json:"kind"`
	From           int      `json:"from"`
	To             int      `json:"to"`
	Berths         []string `json:"berths,omitempty"`
	WaitlistNumber int      `json:"wl_number,omitempty"`
}

// History returns up to limit revisions after the given one, in commit order.
func (s *Store) History(ctx context.Context, runID uuid.UUID, after int64, limit int) ([]Revision, error) {
	rows, err := s.db.Query(ctx, `SELECT revision, occurred_at, changes FROM run_events
		WHERE run_id = $1 AND revision > $2 ORDER BY revision LIMIT $3`, runID, after, limit)
	if err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}
	revisions, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Revision])
	if err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}
	return revisions, nil
}

// Head returns a run's latest revision and whether it is a rush run.
func (s *Store) Head(ctx context.Context, runID uuid.UUID) (revision int64, rush bool, err error) {
	err = s.db.QueryRow(ctx, `SELECT revision, kind = 'rush' FROM runs WHERE id = $1`, runID).Scan(&revision, &rush)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, ErrNotFound
	}
	if err != nil {
		return 0, false, fmt.Errorf("read revision: %w", err)
	}
	return revision, rush, nil
}
