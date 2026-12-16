//go:build benchmark

package benchmarks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/Siddhesh-source/flash-sale/internal/reservation"
	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/Siddhesh-source/flash-sale/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

type reserveInventory interface {
	Reserve(context.Context, string) (bool, error)
}

type pgForUpdate struct {
	db   *pgxpool.Pool
	sale uuid.UUID
}

func (i pgForUpdate) Reserve(ctx context.Context, _ string) (bool, error) {
	tx, err := i.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var held, sold, total int
	if err := tx.QueryRow(ctx, `SELECT held, sold, total_stock FROM sales WHERE id=$1 FOR UPDATE`, i.sale).Scan(&held, &sold, &total); err != nil {
		return false, err
	}
	if held+sold >= total {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE sales SET held=held+1 WHERE id=$1`, i.sale); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

type pgConditional struct {
	db   *pgxpool.Pool
	sale uuid.UUID
}

func (i pgConditional) Reserve(ctx context.Context, _ string) (bool, error) {
	result, err := i.db.Exec(ctx, `UPDATE sales SET held=held+1 WHERE id=$1 AND held+sold<total_stock`, i.sale)
	return result.RowsAffected() == 1, err
}

type redisPostgres struct {
	service *reservation.Service
	sale    uuid.UUID
	seq     atomic.Uint64
}

type redisPostgresMulti struct {
	service *reservation.Service
	sales   []uuid.UUID
	seq     atomic.Uint64
}

func (i *redisPostgresMulti) Reserve(ctx context.Context, _ string) (bool, error) {
	sequence := i.seq.Add(1)
	sale := i.sales[(sequence-1)%uint64(len(i.sales))]
	_, err := i.service.Reserve(ctx, fmt.Sprintf("benchmark-multi-user-%d", sequence), sale, fmt.Sprintf("benchmark-multi-key-%d", sequence))
	if errors.Is(err, store.ErrSoldOut) {
		return false, nil
	}
	return err == nil, err
}

func (i *redisPostgres) Reserve(ctx context.Context, _ string) (bool, error) {
	sequence := i.seq.Add(1)
	_, err := i.service.Reserve(ctx, fmt.Sprintf("benchmark-user-%d", sequence), i.sale, fmt.Sprintf("benchmark-key-%d", sequence))
	if errors.Is(err, store.ErrSoldOut) {
		return false, nil
	}
	return err == nil, err
}

type benchmarkEnvironment struct {
	db    *pgxpool.Pool
	redis *redisclient.Client
	sale  uuid.UUID
}

func newEnvironment(b *testing.B, stock int) *benchmarkEnvironment {
	b.Helper()
	databaseURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if databaseURL == "" || redisURL == "" {
		b.Skip("set TEST_DATABASE_URL and TEST_REDIS_URL for benchmarks")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		b.Fatal(err)
	}
	if err := migrations.Up(ctx, stdlib.OpenDBFromPool(db)); err != nil {
		db.Close()
		b.Fatal(err)
	}
	redis, err := redisclient.NewClient(redisURL)
	if err != nil {
		db.Close()
		b.Fatal(err)
	}
	sale, err := inventory.NewService(redis, db).CreateSaleAndReturn(ctx, &inventory.SaleInput{
		Name: "benchmark", TotalStock: stock, StartTime: time.Now().Add(-time.Minute), EndTime: time.Now().Add(time.Hour),
	})
	if err != nil {
		redis.Close()
		db.Close()
		b.Fatal(err)
	}
	if err := db.QueryRow(ctx, `UPDATE sales SET status='active' WHERE id=$1 RETURNING id`, sale.ID).Scan(&sale.ID); err != nil {
		redis.Close()
		db.Close()
		b.Fatal(err)
	}
	b.Cleanup(func() { redis.Close(); db.Close() })
	return &benchmarkEnvironment{db: db, redis: redis, sale: sale.ID}
}

func runParallelBenchmark(b *testing.B, implementation reserveInventory) {
	b.Helper()
	var sequence atomic.Uint64
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := implementation.Reserve(context.Background(), fmt.Sprintf("worker-%d", sequence.Add(1))); err != nil {
				b.Error(err)
			}
		}
	})
}

func BenchmarkReservePGForUpdate(b *testing.B) {
	environment := newEnvironment(b, b.N+1)
	runParallelBenchmark(b, pgForUpdate{db: environment.db, sale: environment.sale})
}

func BenchmarkReservePGConditional(b *testing.B) {
	environment := newEnvironment(b, b.N+1)
	runParallelBenchmark(b, pgConditional{db: environment.db, sale: environment.sale})
}

func BenchmarkReserveRedisPostgres(b *testing.B) {
	environment := newEnvironment(b, b.N+1)
	runParallelBenchmark(b, &redisPostgres{service: reservation.NewService(environment.redis, environment.db, 3600), sale: environment.sale})
}

func BenchmarkReserveRedisPostgres16Keys(b *testing.B) {
	environment := newEnvironment(b, b.N+1)
	sales := make([]uuid.UUID, 0, 16)
	sales = append(sales, environment.sale)
	service := inventory.NewService(environment.redis, environment.db)
	for len(sales) < 16 {
		sale, err := service.CreateSaleAndReturn(context.Background(), &inventory.SaleInput{
			Name: "benchmark-hot-key", TotalStock: b.N + 1, StartTime: time.Now().Add(-time.Minute), EndTime: time.Now().Add(time.Hour),
		})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := environment.db.Exec(context.Background(), `UPDATE sales SET status='active' WHERE id=$1`, sale.ID); err != nil {
			b.Fatal(err)
		}
		sales = append(sales, sale.ID)
	}
	runParallelBenchmark(b, &redisPostgresMulti{service: reservation.NewService(environment.redis, environment.db, 3600), sales: sales})
}
