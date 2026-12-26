package booking

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each booking locks only its own run, so bookings on different trains do not
// see each other. The limits must hold anyway.
func TestLimitsHoldAcrossTrains(t *testing.T) {
	s := newStore(t)
	runs := make([]uuid.UUID, 50)
	for i := range runs {
		runs[i] = newRun(t, s)
		keepBerths(t, runs[i], 8)
	}
	// everywhere asks every train at once, twice, and counts who got berths.
	everywhere := func(ask func(run uuid.UUID) HoldRequest, refusal error) int {
		var held atomic.Int64
		var wg sync.WaitGroup
		for i := range 2 * len(runs) {
			wg.Go(func() {
				_, err := s.Hold(context.Background(), ask(runs[i%len(runs)]))
				switch {
				case err == nil:
					held.Add(1)
				case !errors.Is(err, refusal) && !errors.Is(err, ErrAlreadyBooked):
					t.Errorf("hold: %v", err)
				}
			})
		}
		wg.Wait()
		return int(held.Load())
	}

	account := newUser("person")
	assert.Equal(t, s.rules.MaxLivePerAccount, everywhere(func(run uuid.UUID) HoldRequest {
		r := request(run, 0, 1, 1)
		r.UserID = account
		return r
	}, ErrAccountLimit), "one account")

	assert.Equal(t, s.rules.MaxLiveEverywhere, everywhere(func(run uuid.UUID) HoldRequest {
		r := request(run, 0, 1, 1)
		r.Client = account[:]
		return r
	}, ErrTooManyHolds), "one address with many accounts")

	// A place comes free when a booking ends, and when its train is charted.
	mine, err := s.List(t.Context(), account)
	require.NoError(t, err)
	_, err = s.Release(t.Context(), mine[0].ID, account)
	require.NoError(t, err)
	_, err = db.Exec(t.Context(), `UPDATE runs SET charted_at = now() WHERE id = $1`, mine[1].RunID)
	require.NoError(t, err)
	assert.Equal(t, 2, everywhere(func(run uuid.UUID) HoldRequest {
		r := request(run, 1, 2, 1)
		r.UserID = account
		if run == mine[1].RunID {
			r.RunID = mine[0].RunID
		}
		return r
	}, ErrAccountLimit), "one account, with room again")
	for _, run := range runs {
		if run != mine[1].RunID {
			assertSound(t, s, run)
		}
	}
}
