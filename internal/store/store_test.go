package store_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/Siddhesh-source/flash-sale/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests need a real Postgres. Set TEST_DATABASE_URL to run them;
// CI does. Each test creates its own sale, so they don't interfere.
var db *pgxpool.Pool

func TestMain(m *testing.M) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		fmt.Println("store: TEST_DATABASE_URL not set, skipping Postgres tests")
		os.Exit(0)
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		panic(err)
	}
	cfg.MaxConns = 20
	if db, err = pgxpool.NewWithConfig(ctx, cfg); err != nil {
		panic(err)
	}
	sqlDB := stdlib.OpenDBFromPool(db)
	if err := migrations.Up(ctx, sqlDB); err != nil {
		panic(err)
	}
	_ = sqlDB.Close()
	code := m.Run()
	db.Close()
	os.Exit(code)
}

func newSale(t *testing.T, stock int) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := db.QueryRow(context.Background(), `
		INSERT INTO sales (name, price_cents, total_stock, starts_at, ends_at, status)
		VALUES ('test', 4999, $1, now() - interval '1 hour', now() + interval '1 hour', 'active')
		RETURNING id`, stock).Scan(&id)
	require.NoError(t, err)
	return id
}

func counts(t *testing.T, saleID uuid.UUID) (held, sold int) {
	t.Helper()
	require.NoError(t, db.QueryRow(context.Background(),
		`SELECT held, sold FROM sales WHERE id = $1`, saleID).Scan(&held, &sold))
	return held, sold
}

// The database refuses an oversell on its own, with no application code.
func TestConstraintRejectsOversell(t *testing.T) {
	ctx := context.Background()
	saleID := newSale(t, 1)

	for _, q := range []string{
		`UPDATE sales SET sold = 2 WHERE id = $1`,
		`UPDATE sales SET held = 1, sold = 1 WHERE id = $1`,
		`UPDATE sales SET held = -1 WHERE id = $1`,
	} {
		_, err := db.Exec(ctx, q, saleID)
		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr, q)
		assert.Equal(t, "23514", pgErr.Code, q) // check_violation
		assert.Equal(t, "stock_never_oversold", pgErr.ConstraintName, q)
	}
}

func TestHoldStockNeverOversellsUnderContention(t *testing.T) {
	s := store.New(db)
	saleID := newSale(t, 100)

	const callers = 1000
	var wg sync.WaitGroup
	results := make(chan error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.HoldStock(context.Background(), saleID, fmt.Sprintf("user-%d", i), "", time.Minute)
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	var ok, soldOut int
	for err := range results {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, store.ErrSoldOut):
			soldOut++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	held, sold := counts(t, saleID)
	assert.Equal(t, 100, ok)
	assert.Equal(t, callers-100, soldOut)
	assert.Equal(t, 100, held)
	assert.Equal(t, 0, sold)
}

func TestHoldStockTwiceWithSameKeyHoldsOnce(t *testing.T) {
	s := store.New(db)
	ctx := context.Background()
	saleID := newSale(t, 10)

	first, err := s.HoldStock(ctx, saleID, "alice", "key-1", time.Minute)
	require.NoError(t, err)
	again, err := s.HoldStock(ctx, saleID, "alice", "key-1", time.Minute)
	require.NoError(t, err)
	assert.Equal(t, first.ID, again.ID)

	_, err = s.HoldStock(ctx, saleID, "alice", "key-2", time.Minute)
	assert.ErrorIs(t, err, store.ErrAlreadyHolding)

	held, _ := counts(t, saleID)
	assert.Equal(t, 1, held)
}

func TestHoldStockRejectsInactiveAndMissingSales(t *testing.T) {
	s := store.New(db)
	ctx := context.Background()
	saleID := newSale(t, 10)
	_, err := db.Exec(ctx, `UPDATE sales SET status = 'paused' WHERE id = $1`, saleID)
	require.NoError(t, err)

	_, err = s.HoldStock(ctx, saleID, "alice", "", time.Minute)
	assert.ErrorIs(t, err, store.ErrSaleNotActive)
	_, err = s.HoldStock(ctx, uuid.New(), "alice", "", time.Minute)
	assert.ErrorIs(t, err, store.ErrNotFound)
}

func TestReleaseTwiceReturnsStockOnce(t *testing.T) {
	s := store.New(db)
	ctx := context.Background()
	saleID := newSale(t, 10)
	r, err := s.HoldStock(ctx, saleID, "alice", "", time.Minute)
	require.NoError(t, err)

	changed, err := s.ReleaseReservation(ctx, r.ID)
	require.NoError(t, err)
	assert.True(t, changed)
	changed, err = s.ReleaseReservation(ctx, r.ID)
	require.NoError(t, err)
	assert.False(t, changed)

	held, sold := counts(t, saleID)
	assert.Equal(t, 0, held)
	assert.Equal(t, 0, sold)

	// The user may hold again after releasing.
	_, err = s.HoldStock(ctx, saleID, "alice", "", time.Minute)
	assert.NoError(t, err)
}

func TestConfirmTwiceSellsOnce(t *testing.T) {
	s := store.New(db)
	ctx := context.Background()
	saleID := newSale(t, 10)
	r, err := s.HoldStock(ctx, saleID, "alice", "", time.Minute)
	require.NoError(t, err)

	first, err := s.ConfirmReservation(ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(4999), first.AmountCents)
	again, err := s.ConfirmReservation(ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, first.ID, again.ID)

	// A confirmed reservation can no longer be released or expired.
	changed, err := s.ReleaseReservation(ctx, r.ID)
	require.NoError(t, err)
	assert.False(t, changed)

	held, sold := counts(t, saleID)
	assert.Equal(t, 0, held)
	assert.Equal(t, 1, sold)
}

func TestExpiry(t *testing.T) {
	s := store.New(db)
	ctx := context.Background()
	saleID := newSale(t, 10)

	live, err := s.HoldStock(ctx, saleID, "alice", "", time.Minute)
	require.NoError(t, err)
	changed, err := s.ExpireReservation(ctx, live.ID)
	require.NoError(t, err)
	assert.False(t, changed, "a live hold must not expire early")

	short, err := s.HoldStock(ctx, saleID, "bob", "", time.Millisecond)
	require.NoError(t, err)
	time.Sleep(20 * time.Millisecond)

	_, err = s.ConfirmReservation(ctx, short.ID)
	assert.ErrorIs(t, err, store.ErrWrongState, "confirm after the deadline must fail")

	changed, err = s.ExpireReservation(ctx, short.ID)
	require.NoError(t, err)
	assert.True(t, changed)
	changed, err = s.ExpireReservation(ctx, short.ID)
	require.NoError(t, err)
	assert.False(t, changed)

	_, err = s.ConfirmReservation(ctx, short.ID)
	assert.ErrorIs(t, err, store.ErrWrongState, "confirm after expiry must fail")
	_, err = s.ConfirmReservation(ctx, uuid.New())
	assert.ErrorIs(t, err, store.ErrNotFound)

	held, _ := counts(t, saleID)
	assert.Equal(t, 1, held, "only alice's live hold remains")
}
