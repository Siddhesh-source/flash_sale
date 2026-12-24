package reservation

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/events"
	"github.com/Siddhesh-source/flash-sale/internal/expiry"
	"github.com/Siddhesh-source/flash-sale/internal/outbox"
	"github.com/Siddhesh-source/flash-sale/internal/payment"
	"github.com/Siddhesh-source/flash-sale/internal/reconciliation"
	"github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/Siddhesh-source/flash-sale/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	redislib "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

var testService *Service
var testDB *pgxpool.Pool

func TestMain(m *testing.M) {
	databaseURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if databaseURL == "" || redisURL == "" {
		fmt.Println("reservation: TEST_DATABASE_URL and TEST_REDIS_URL not set, skipping integration tests")
		os.Exit(0)
	}
	ctx := context.Background()
	databaseURL, drop, err := testdb.Create(ctx, databaseURL)
	if err != nil {
		panic(err)
	}
	testDB, err = pgxpool.New(ctx, databaseURL)
	if err != nil {
		panic(err)
	}
	client, err := redis.NewClient(redisURL)
	if err != nil {
		panic(err)
	}
	testService = NewService(client, testDB, 600)
	code := m.Run()
	client.Close()
	testDB.Close()
	if err := drop(); err != nil {
		panic(err)
	}
	os.Exit(code)
}

func testSale(t *testing.T, stock int) uuid.UUID {
	t.Helper()
	var saleID uuid.UUID
	err := testDB.QueryRow(context.Background(), `
		INSERT INTO sales (name, price_cents, total_stock, starts_at, ends_at, status)
		VALUES ('reservation test', 100, $1, now() - interval '1 minute', now() + interval '1 hour', 'active')
		RETURNING id`, stock).Scan(&saleID)
	require.NoError(t, err)
	rdb := testService.redis.GetClient()
	pipe := rdb.Pipeline()
	pipe.Set(context.Background(), fmt.Sprintf("{sale:%s}:available", saleID), stock, 0)
	pipe.Set(context.Background(), fmt.Sprintf("{sale:%s}:reserved", saleID), 0, 0)
	_, err = pipe.Exec(context.Background())
	require.NoError(t, err)
	return saleID
}

func redisCounts(t *testing.T, saleID uuid.UUID) (available, reserved int) {
	t.Helper()
	rdb := testService.redis.GetClient()
	available, _ = rdb.Get(context.Background(), fmt.Sprintf("{sale:%s}:available", saleID)).Int()
	reserved, _ = rdb.Get(context.Background(), fmt.Sprintf("{sale:%s}:reserved", saleID)).Int()
	return
}

func TestC1_ConfirmFailureDoesNotDoubleRelease(t *testing.T) {
	saleID := testSale(t, 1)
	reservation, err := testService.Reserve(context.Background(), "c1-user", saleID, "c1")
	require.NoError(t, err)
	_, err = testDB.Exec(context.Background(), `UPDATE reservations SET expires_at = now() - interval '1 second' WHERE id = $1`, reservation.ID)
	require.NoError(t, err)
	_, err = testService.Confirm(context.Background(), reservation.ID)
	require.ErrorIs(t, err, store.ErrWrongState)
	state, err := testService.redis.GetClient().HGet(context.Background(), fmt.Sprintf("{sale:%s}:res:%s", saleID, reservation.ID), "state").Result()
	require.NoError(t, err)
	require.Equal(t, "reserved", state)
	available, reserved := redisCounts(t, saleID)
	require.Equal(t, 0, available)
	require.Equal(t, 1, reserved)
}

func TestC2_ConcurrentConfirmCreatesOneOrder(t *testing.T) {
	saleID := testSale(t, 1)
	reservation, err := testService.Reserve(context.Background(), "c2-user", saleID, "c2")
	require.NoError(t, err)
	var wg sync.WaitGroup
	orders := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := testService.Confirm(context.Background(), reservation.ID)
			orders <- err
		}()
	}
	wg.Wait()
	close(orders)
	for err := range orders {
		require.NoError(t, err)
	}
	var count int
	require.NoError(t, testDB.QueryRow(context.Background(), `SELECT count(*) FROM orders WHERE reservation_id = $1`, reservation.ID).Scan(&count))
	require.Equal(t, 1, count)
}

func TestC4_ConcurrentReleaseReturnsStockOnce(t *testing.T) {
	saleID := testSale(t, 1)
	reservation, err := testService.Reserve(context.Background(), "c4-user", saleID, "c4")
	require.NoError(t, err)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); results <- testService.Release(context.Background(), reservation.ID) }()
	}
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	available, reserved := redisCounts(t, saleID)
	require.Equal(t, 1, available)
	require.Equal(t, 0, reserved)
}

func TestC6_IdempotencyIsAtomic(t *testing.T) {
	saleID := testSale(t, 1)
	first, err := testService.Reserve(context.Background(), "c6-user", saleID, "same-key")
	require.NoError(t, err)
	second, err := testService.Reserve(context.Background(), "c6-user", saleID, "same-key")
	require.NoError(t, err)
	require.Equal(t, first.ID, second.ID)
	var count int
	require.NoError(t, testDB.QueryRow(context.Background(), `SELECT count(*) FROM reservations WHERE sale_id = $1`, saleID).Scan(&count))
	require.Equal(t, 1, count)
}

func TestC7_PerUserLimitIsAtomic(t *testing.T) {
	saleID := testSale(t, 2)
	_, err := testService.Reserve(context.Background(), "c7-user", saleID, "first")
	require.NoError(t, err)
	_, err = testService.Reserve(context.Background(), "c7-user", saleID, "second")
	require.ErrorIs(t, err, store.ErrAlreadyHolding)
	available, reserved := redisCounts(t, saleID)
	require.Equal(t, 1, available)
	require.Equal(t, 1, reserved)
}

func TestC3_ConfirmRacingExpiryDoesNotDoubleReturn(t *testing.T) {
	saleID := testSale(t, 1)
	reservation, err := testService.Reserve(context.Background(), "c3-user", saleID, "c3")
	require.NoError(t, err)
	_, err = testDB.Exec(context.Background(), `UPDATE reservations SET expires_at = now() - interval '1 second' WHERE id = $1`, reservation.ID)
	require.NoError(t, err)
	testService.redis.GetClient().ZAdd(context.Background(), fmt.Sprintf("{sale:%s}:expiry", saleID), redislib.Z{Score: float64(time.Now().Unix() - 1), Member: reservation.ID.String()})

	sweeper := expiry.New(testService.redis, testDB)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = testService.Confirm(context.Background(), reservation.ID) }()
	go func() { defer wg.Done(); _ = sweeper.Sweep(context.Background()) }()
	wg.Wait()

	var status string
	var held, sold int
	require.NoError(t, testDB.QueryRow(context.Background(), `SELECT status FROM reservations WHERE id = $1`, reservation.ID).Scan(&status))
	require.NoError(t, testDB.QueryRow(context.Background(), `SELECT held, sold FROM sales WHERE id = $1`, saleID).Scan(&held, &sold))
	require.Contains(t, []string{store.StatusExpired, store.StatusConfirmed}, status)
	require.Equal(t, 0, held)
	require.LessOrEqual(t, sold, 1)
}

func TestC5_ReconcilerDoesNotOverwriteConcurrentReserve(t *testing.T) {
	saleID := testSale(t, 2)
	reconciler := reconciliation.New(testService.redis, testDB)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = reconciler.RunOnce(context.Background()) }()
	go func() { defer wg.Done(); _, _ = testService.Reserve(context.Background(), "c5-user", saleID, "c5") }()
	wg.Wait()

	reservation, err := testService.Reserve(context.Background(), "c5-user-2", saleID, "c5-2")
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, reservation.ID)
	stock, err := store.New(testDB).SaleStock(context.Background(), saleID)
	require.NoError(t, err)
	available, reserved := redisCounts(t, saleID)
	require.Equal(t, stock.Total-stock.Held-stock.Sold, available)
	require.Equal(t, stock.Held, reserved)
}

func TestC3_TwoConcurrentSweepersExpireEachHoldOnce(t *testing.T) {
	saleID := testSale(t, 2)
	first, err := testService.Reserve(context.Background(), "sweep-user-1", saleID, "sweep-1")
	require.NoError(t, err)
	second, err := testService.Reserve(context.Background(), "sweep-user-2", saleID, "sweep-2")
	require.NoError(t, err)
	_, err = testDB.Exec(context.Background(), `UPDATE reservations SET expires_at = now() - interval '1 second' WHERE id IN ($1, $2)`, first.ID, second.ID)
	require.NoError(t, err)
	for _, reservation := range []store.Reservation{first, second} {
		testService.redis.GetClient().ZAdd(context.Background(), fmt.Sprintf("{sale:%s}:expiry", saleID), redislib.Z{Score: float64(time.Now().Unix() - 1), Member: reservation.ID.String()})
	}

	sweeper := expiry.New(testService.redis, testDB)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); require.NoError(t, sweeper.Sweep(context.Background())) }()
	}
	wg.Wait()

	var expired int
	require.NoError(t, testDB.QueryRow(context.Background(), `SELECT count(*) FROM reservations WHERE sale_id = $1 AND status = 'expired'`, saleID).Scan(&expired))
	require.Equal(t, 2, expired)
	available, reserved := redisCounts(t, saleID)
	require.Equal(t, 2, available)
	require.Equal(t, 0, reserved)
}

func TestPaymentWebhookChaosPreservesStockInvariant(t *testing.T) {
	saleID := testSale(t, 1)
	reservation, err := testService.Reserve(context.Background(), "payment-chaos", saleID, "payment-chaos")
	require.NoError(t, err)
	_, err = testService.Confirm(context.Background(), reservation.ID)
	require.NoError(t, err)
	simulator := payment.New(testDB, 5*time.Millisecond, time.Millisecond, 0, 1, 1)
	simulator.HandleConfirmed(saleID.String(), reservation.ID.String(), "payment-chaos")

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		current, lookupErr := store.New(testDB).Reservation(context.Background(), reservation.ID)
		if lookupErr == nil && current.Status == store.StatusFailed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, err := store.New(testDB).Reservation(context.Background(), reservation.ID)
	require.NoError(t, err)
	require.Contains(t, []string{store.StatusPaid, store.StatusFailed}, current.Status)
	stock, err := store.New(testDB).SaleStock(context.Background(), saleID)
	require.NoError(t, err)
	require.Equal(t, 0, stock.Held)
	require.LessOrEqual(t, stock.Sold, 1)
	require.Equal(t, 1, stock.Total)
}

func TestPaymentTimeoutReturnsStockOnce(t *testing.T) {
	saleID := testSale(t, 1)
	reservation, err := testService.Reserve(context.Background(), "payment-timeout", saleID, "payment-timeout")
	require.NoError(t, err)
	_, err = testService.Confirm(context.Background(), reservation.ID)
	require.NoError(t, err)
	simulator := payment.New(testDB, 5*time.Millisecond, time.Millisecond, 0, 1, 0)
	simulator.HandleConfirmed(saleID.String(), reservation.ID.String(), "payment-timeout")

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		current, lookupErr := store.New(testDB).Reservation(context.Background(), reservation.ID)
		if lookupErr == nil && current.Status == store.StatusFailed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, err := store.New(testDB).Reservation(context.Background(), reservation.ID)
	require.NoError(t, err)
	require.Equal(t, store.StatusFailed, current.Status)
	stock, err := store.New(testDB).SaleStock(context.Background(), saleID)
	require.NoError(t, err)
	require.Equal(t, 0, stock.Held)
	require.Equal(t, 0, stock.Sold)
}

func TestC3_PostgresBackstopExpiresRedisMiss(t *testing.T) {
	saleID := testSale(t, 1)
	reservation, err := testService.Reserve(context.Background(), "backstop-user", saleID, "backstop")
	require.NoError(t, err)
	_, err = testDB.Exec(context.Background(), `UPDATE reservations SET expires_at = now() - interval '1 second' WHERE id = $1`, reservation.ID)
	require.NoError(t, err)
	_, err = testService.redis.GetClient().ZRem(context.Background(), fmt.Sprintf("{sale:%s}:expiry", saleID), reservation.ID.String()).Result()
	require.NoError(t, err)

	require.NoError(t, expiry.New(testService.redis, testDB).Sweep(context.Background()))
	current, err := store.New(testDB).Reservation(context.Background(), reservation.ID)
	require.NoError(t, err)
	require.Equal(t, store.StatusExpired, current.Status)
}

func TestOutboxRelayRestartPublishesUnpublishedEvents(t *testing.T) {
	saleID := testSale(t, 1)
	reservation, err := testService.Reserve(context.Background(), "outbox-user", saleID, "outbox")
	require.NoError(t, err)
	_, err = testService.Confirm(context.Background(), reservation.ID)
	require.NoError(t, err)
	first := outbox.New(testDB, events.NewPublisher(testService.redis.GetClient()), nil)
	require.NoError(t, first.Publish(context.Background()))
	second := outbox.New(testDB, events.NewPublisher(testService.redis.GetClient()), nil)
	require.NoError(t, second.Publish(context.Background()))
	var unpublished int
	require.NoError(t, testDB.QueryRow(context.Background(), `SELECT count(*) FROM outbox WHERE sale_id = $1 AND published_at IS NULL`, saleID).Scan(&unpublished))
	require.Equal(t, 0, unpublished)
}
