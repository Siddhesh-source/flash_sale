package expiry

import (
	"context"
	"log"
	"time"

	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Sweeper struct {
	redis *redisclient.Client
	store *store.Store
}

func New(redis *redisclient.Client, db *pgxpool.Pool) *Sweeper {
	return &Sweeper{redis: redis, store: store.New(db)}
}

func (s *Sweeper) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			log.Printf("expiry sweep: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Sweeper) Sweep(ctx context.Context) error {
	ids, err := s.store.SaleIDs(ctx)
	if err != nil {
		return err
	}
	for _, saleID := range ids {
		claimed, err := s.redis.Expire(ctx, saleID.String(), time.Now(), 100)
		if err != nil {
			return err
		}
		for _, id := range claimed {
			reservationID, err := uuid.Parse(id)
			if err != nil {
				continue
			}
			if _, err := s.store.ExpireReservation(ctx, reservationID); err != nil {
				log.Printf("expire reservation %s: %v", reservationID, err)
			}
		}
	}
	return s.backstop(ctx)
}

func (s *Sweeper) backstop(ctx context.Context) error {
	_, err := s.store.ExpireDue(ctx, 100)
	return err
}
