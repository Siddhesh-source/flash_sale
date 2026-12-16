//go:build proof

package proof

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/expiry"
	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	"github.com/Siddhesh-source/flash-sale/internal/reconciliation"
	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/Siddhesh-source/flash-sale/internal/reservation"
	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/Siddhesh-source/flash-sale/migrations"
	"github.com/anishathalye/porcupine"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

type harness struct {
	ctx   context.Context
	db    *pgxpool.Pool
	rdb   *redisclient.Client
	svc   *reservation.Service
	sale  uuid.UUID
	close func()
}

func newHarness(t *testing.T, stock int, ttl int) *harness {
	t.Helper()
	ctx := context.Background()
	databaseURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	cleanup := func() {}
	if databaseURL == "" || redisURL == "" {
		if os.Getenv("PROOF_TESTCONTAINERS") != "1" {
			t.Skip("set TEST_DATABASE_URL and TEST_REDIS_URL, or PROOF_TESTCONTAINERS=1")
		}
		databaseURL, redisURL, cleanup = startContainers(t)
	}
	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrations.Up(ctx, stdlib.OpenDBFromPool(db)); err != nil {
		db.Close()
		t.Fatal(err)
	}
	rdb, err := redisclient.NewClient(redisURL)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	sale, err := inventory.NewService(rdb, db).CreateSaleAndReturn(ctx, &inventory.SaleInput{
		Name: "proof", TotalStock: stock, StartTime: time.Now().Add(-time.Minute), EndTime: time.Now().Add(time.Hour),
	})
	if err != nil {
		rdb.Close()
		db.Close()
		t.Fatal(err)
	}
	if err := inventory.NewService(rdb, db).UpdateSaleStatus(ctx, sale.ID, "active"); err != nil {
		rdb.Close()
		db.Close()
		t.Fatal(err)
	}
	return &harness{ctx: ctx, db: db, rdb: rdb, svc: reservation.NewService(rdb, db, ttl), sale: sale.ID,
		close: func() { rdb.Close(); db.Close(); cleanup() }}
}

func startContainers(t *testing.T) (string, string, func()) {
	t.Helper()
	ctx := context.Background()
	redisContainer, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{Image: "redis:7-alpine", ExposedPorts: []string{"6379/tcp"}, WaitingFor: wait.ForLog("Ready to accept connections")},
		Started:          true,
	})
	if err != nil {
		t.Fatal(err)
	}
	postgresContainer, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{Image: "postgres:16-alpine", ExposedPorts: []string{"5432/tcp"}, Env: map[string]string{"POSTGRES_USER": "proof", "POSTGRES_PASSWORD": "proof", "POSTGRES_DB": "proof"}, WaitingFor: wait.ForLog("database system is ready to accept connections")},
		Started:          true,
	})
	if err != nil {
		_ = redisContainer.Terminate(ctx)
		t.Fatal(err)
	}
	redisHost, err := redisContainer.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	redisPort, err := redisContainer.MappedPort(ctx, "6379")
	if err != nil {
		t.Fatal(err)
	}
	postgresHost, err := postgresContainer.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	postgresPort, err := postgresContainer.MappedPort(ctx, "5432")
	if err != nil {
		t.Fatal(err)
	}
	cleanup := func() {
		_ = redisContainer.Terminate(ctx)
		_ = postgresContainer.Terminate(ctx)
	}
	return fmt.Sprintf("postgres://proof:proof@%s:%s/proof?sslmode=disable", postgresHost, postgresPort.Port()), fmt.Sprintf("redis://%s:%s", redisHost, redisPort.Port()), cleanup
}

func TestInvariantStress5000(t *testing.T) {
	h := newHarness(t, 500, 1)
	defer h.close()
	sweeper := expiry.New(h.rdb, h.db)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	go sweeper.Run(ctx, 10*time.Millisecond)

	errs := make(chan error, 5000)
	var wg sync.WaitGroup
	for i := 0; i < 5000; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			user, key := fmt.Sprintf("proof-user-%d", i), fmt.Sprintf("proof-key-%d", i)
			r, err := h.svc.Reserve(h.ctx, user, h.sale, key)
			if err != nil {
				if !errors.Is(err, store.ErrSoldOut) {
					errs <- err
				}
				return
			}
			replay, err := h.svc.Reserve(h.ctx, user, h.sale, key)
			if err != nil || replay.ID != r.ID {
				errs <- fmt.Errorf("idempotency for %s: %v", key, err)
				return
			}
			switch i % 3 {
			case 0:
				_, err = h.svc.Confirm(h.ctx, r.ID)
			case 1:
				err = h.svc.Release(h.ctx, r.ID)
			}
			if err != nil && !errors.Is(err, store.ErrWrongState) {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	time.Sleep(1200 * time.Millisecond)
	if err := sweeper.Sweep(h.ctx); err != nil {
		t.Fatal(err)
	}
	if err := reconciliation.New(h.rdb, h.db).RunOnce(h.ctx); err != nil {
		t.Fatal(err)
	}
	assertInvariant(t, h)
	if len(errs) != 0 {
		t.Fatal(<-errs)
	}
}

func assertInvariant(t *testing.T, h *harness) {
	t.Helper()
	stock, err := store.New(h.db).SaleStock(h.ctx, h.sale)
	if err != nil {
		t.Fatal(err)
	}
	available, err := h.rdb.GetClient().Get(h.ctx, fmt.Sprintf("{sale:%s}:available", h.sale)).Int()
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := h.rdb.GetClient().Get(h.ctx, fmt.Sprintf("{sale:%s}:reserved", h.sale)).Int()
	if err != nil {
		t.Fatal(err)
	}
	if stock.Held+stock.Sold > stock.Total || available != stock.Total-stock.Held-stock.Sold || reserved != stock.Held {
		t.Fatalf("invariant mismatch: stock=%+v redis available=%d reserved=%d", stock, available, reserved)
	}
	var orders, distinct int
	if err := h.db.QueryRow(h.ctx, `SELECT count(*), count(DISTINCT reservation_id) FROM orders o JOIN reservations r ON r.id=o.reservation_id WHERE r.sale_id=$1`, h.sale).Scan(&orders, &distinct); err != nil {
		t.Fatal(err)
	}
	if orders != distinct {
		t.Fatalf("orders map to duplicate reservations: %d != %d", orders, distinct)
	}
}

func TestExpiryTwoConcurrentSweepersProcessEachHoldOnce(t *testing.T) {
	h := newHarness(t, 2, 1)
	defer h.close()
	r, err := h.svc.Reserve(h.ctx, "expiry-user", h.sale, "expiry-key")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	a, b := expiry.New(h.rdb, h.db), expiry.New(h.rdb, h.db)
	var wg sync.WaitGroup
	for _, s := range []*expiry.Sweeper{a, b} {
		wg.Add(1)
		go func(s *expiry.Sweeper) { defer wg.Done(); _ = s.Sweep(h.ctx) }(s)
	}
	wg.Wait()
	var status string
	if err := h.db.QueryRow(h.ctx, `SELECT status FROM reservations WHERE id=$1`, r.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != store.StatusExpired {
		t.Fatalf("status=%s", status)
	}
	if err := reconciliation.New(h.rdb, h.db).RunOnce(h.ctx); err != nil {
		t.Fatal(err)
	}
	assertInvariant(t, h)
}

func TestReconcilerConcurrentReservesDoesNotOverwrite(t *testing.T) {
	h := newHarness(t, 100, 30)
	defer h.close()
	stop := make(chan struct{})
	defer close(stop)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = h.svc.Reserve(h.ctx, fmt.Sprintf("reconcile-%d", i), h.sale, fmt.Sprintf("key-%d", i))
		}(i)
	}
	for i := 0; i < 10; i++ {
		_ = reconciliation.New(h.rdb, h.db).RunOnce(h.ctx)
	}
	wg.Wait()
	assertInvariant(t, h)
}

func TestDuplicateRequestHasOneEffect(t *testing.T) {
	h := newHarness(t, 1, 30)
	defer h.close()
	var wg sync.WaitGroup
	ids := make(chan uuid.UUID, 50)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r, err := h.svc.Reserve(h.ctx, "same-user", h.sale, "same-key"); err == nil {
				ids <- r.ID
			}
		}()
	}
	wg.Wait()
	close(ids)
	var first uuid.UUID
	for id := range ids {
		if first == uuid.Nil {
			first = id
		}
		if id != first {
			t.Fatalf("different reservation IDs: %s and %s", first, id)
		}
	}
	assertInvariant(t, h)
}

func TestRedisDownReserveFailsFast(t *testing.T) {
	h := newHarness(t, 1, 30)
	defer h.close()
	_ = h.rdb.Close()
	if _, err := h.svc.Reserve(context.Background(), "redis-down", h.sale, "redis-down"); err == nil {
		t.Fatal("reserve succeeded with Redis down")
	}
}

func TestPostgresDownReserveCompensatesRedis(t *testing.T) {
	h := newHarness(t, 1, 30)
	defer h.close()
	before, _ := h.rdb.GetClient().Get(h.ctx, fmt.Sprintf("{sale:%s}:available", h.sale)).Int()
	h.db.Close()
	if _, err := h.svc.Reserve(context.Background(), "postgres-down", h.sale, "postgres-down"); err == nil {
		t.Fatal("reserve succeeded with Postgres down")
	}
	after, _ := h.rdb.GetClient().Get(context.Background(), fmt.Sprintf("{sale:%s}:available", h.sale)).Int()
	if before != after {
		t.Fatalf("compensation changed available stock: %d -> %d", before, after)
	}
}

func TestCrashMidConfirmConvergesAfterRestart(t *testing.T) {
	h := newHarness(t, 1, 30)
	defer h.close()
	r, err := h.svc.Reserve(h.ctx, "crash-confirm", h.sale, "crash-confirm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(h.db).ConfirmReservation(h.ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := reconciliation.New(h.rdb, h.db).RunOnce(h.ctx); err != nil {
		t.Fatal(err)
	}
	assertInvariant(t, h)
}

func TestSlowNetworkTimeoutLeavesInvariant(t *testing.T) {
	h := newHarness(t, 1, 30)
	defer h.close()
	ctx, cancel := context.WithTimeout(h.ctx, time.Nanosecond)
	defer cancel()
	_, _ = h.svc.Reserve(ctx, "slow-network", h.sale, "slow-network")
	assertInvariant(t, h)
}

func TestOverloadNeverOversells(t *testing.T) {
	h := newHarness(t, 10, 30)
	defer h.close()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = h.svc.Reserve(h.ctx, fmt.Sprintf("overload-%d", i), h.sale, fmt.Sprintf("overload-%d", i))
		}(i)
	}
	wg.Wait()
	assertInvariant(t, h)
}

func TestLinearizabilityReserve(t *testing.T) {
	h := newHarness(t, 20, 30)
	defer h.close()
	type input struct{}
	model := porcupine.Model{Init: func() interface{} { return 20 }, Step: func(state, _, output interface{}) (bool, interface{}) {
		available := state.(int)
		succeeded := output.(bool)
		if succeeded {
			if available == 0 {
				return false, state
			}
			return true, available - 1
		}
		return true, state
	}, DescribeOperation: func(_, output interface{}) string { return fmt.Sprintf("reserve -> %v", output) }, DescribeState: func(state interface{}) string { return fmt.Sprint(state) }}
	ops := make([]porcupine.Operation, 20)
	var wg sync.WaitGroup
	for i := range ops {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			call := time.Now().UnixNano()
			_, err := h.svc.Reserve(h.ctx, fmt.Sprintf("linear-%d", i), h.sale, fmt.Sprintf("linear-%d", i))
			ret := time.Now().UnixNano()
			ops[i] = porcupine.Operation{ClientId: i, Input: input{}, Output: err == nil, Call: call, Return: ret}
		}(i)
	}
	wg.Wait()
	result, info := porcupine.CheckOperationsVerbose(model, ops, 5*time.Second)
	if result != porcupine.Ok {
		path := filepath.Join(t.TempDir(), "linearizability.html")
		file, err := os.Create(path)
		if err == nil {
			_ = porcupine.Visualize(model, info, file)
			_ = file.Close()
		}
		t.Fatalf("history is not linearizable; visualization=%s", path)
	}
}

func TestLuaMutationStateGuard(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "internal", "redis", "scripts", "release.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(body), "state') ~= 'reserved'") {
		t.Fatal("release script has no state guard")
	}
	// This is the mutation sentinel: removing the guard is expected to make the
	// invalid confirmed->released transition change stock, so the test fails.
	h := newHarness(t, 1, 30)
	defer h.close()
	r, err := h.svc.Reserve(h.ctx, "mutation", h.sale, "mutation")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Confirm(h.ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	changed, err := h.rdb.Release(h.ctx, h.sale.String(), r.ID.String(), r.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 0 {
		t.Fatalf("release script changed a confirmed reservation: %d", changed)
	}
}

func contains(value, part string) bool {
	return len(value) >= len(part) && strings.Contains(value, part)
}
