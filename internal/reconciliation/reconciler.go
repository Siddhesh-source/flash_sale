package reconciliation

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/metrics"
	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type Reconciler struct {
	redis *redisclient.Client
	store *store.Store
}

func New(redis *redisclient.Client, db *pgxpool.Pool) *Reconciler {
	return &Reconciler{redis: redis, store: store.New(db)}
}

func (r *Reconciler) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
			log.Printf("reconciliation: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Reconciler) RunOnce(ctx context.Context) error {
	ids, err := r.store.SaleIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := r.reconcileSale(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reconciler) reconcileSale(ctx context.Context, saleID uuid.UUID) error {
	for attempt := 0; attempt < 3; attempt++ {
		stock, err := r.store.SaleStock(ctx, saleID)
		if err != nil {
			return err
		}
		expectedAvailable := stock.Total - stock.Held - stock.Sold
		expectedReserved := stock.Held
		available, err := redisInt(ctx, r.redis, saleID.String(), "available")
		if err != nil {
			return err
		}
		reserved, err := redisInt(ctx, r.redis, saleID.String(), "reserved")
		if err != nil {
			return err
		}
		if available != expectedAvailable || reserved != expectedReserved {
			metrics.ReconciliationDrift.Inc()
		}
		changed, err := r.redis.Reconcile(ctx, saleID.String(), available, reserved, expectedAvailable, expectedReserved)
		if err != nil {
			return err
		}
		if changed {
			if available != expectedAvailable || reserved != expectedReserved {
				metrics.ReconciliationCorrections.Inc()
			}
			latest, err := r.store.SaleStock(ctx, saleID)
			if err != nil {
				return err
			}
			if latest.Total-latest.Held-latest.Sold == expectedAvailable && latest.Held == expectedReserved {
				return nil
			}
		}
	}
	return nil
}

func redisInt(ctx context.Context, client *redisclient.Client, saleID, suffix string) (int, error) {
	value, err := client.GetClient().Get(ctx, "{sale:"+saleID+"}:"+suffix).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return 0, nil
		}
		return 0, err
	}
	return strconv.Atoi(value)
}
