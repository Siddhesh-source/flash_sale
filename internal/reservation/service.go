package reservation

import (
	"context"
	"fmt"
	"time"

	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	redis *redisclient.Client
	store *store.Store
	ttl   time.Duration
}

func NewService(redis *redisclient.Client, db *pgxpool.Pool, reservationTTL int) *Service {
	return &Service{redis: redis, store: store.New(db), ttl: time.Duration(reservationTTL) * time.Second}
}

func (s *Service) Get(ctx context.Context, reservationID uuid.UUID) (store.Reservation, error) {
	return s.store.Reservation(ctx, reservationID)
}

func (s *Service) Reserve(ctx context.Context, userID string, saleID uuid.UUID, idempotencyKey string) (store.Reservation, error) {
	reservationID := uuid.New()
	code, existingID, err := s.redis.Reserve(ctx, saleID.String(), reservationID.String(), userID, idempotencyKey, s.ttl)
	if err != nil {
		return store.Reservation{}, err
	}
	if code == -1 {
		return store.Reservation{}, store.ErrSoldOut
	}
	if code == -2 {
		return store.Reservation{}, store.ErrAlreadyHolding
	}
	if code == 2 {
		id, err := uuid.Parse(existingID)
		if err != nil {
			return store.Reservation{}, fmt.Errorf("parse idempotent reservation: %w", err)
		}
		return s.store.Reservation(ctx, id)
	}

	reservation, err := s.store.HoldStock(ctx, saleID, userID, idempotencyKey, s.ttl, reservationID)
	if err == nil {
		return reservation, nil
	}
	if _, compensateErr := s.redis.Compensate(ctx, saleID.String(), reservationID.String(), userID); compensateErr != nil {
		return store.Reservation{}, fmt.Errorf("hold stock: %w; compensate redis: %w", err, compensateErr)
	}
	return store.Reservation{}, err
}

func (s *Service) Confirm(ctx context.Context, reservationID uuid.UUID) (store.Order, error) {
	reservation, err := s.store.Reservation(ctx, reservationID)
	if err != nil {
		return store.Order{}, err
	}
	order, err := s.store.ConfirmReservation(ctx, reservationID)
	if err != nil {
		return store.Order{}, err
	}
	if _, err := s.redis.Confirm(ctx, reservation.SaleID.String(), reservationID.String(), reservation.UserID); err != nil {
		return store.Order{}, fmt.Errorf("confirm postgres succeeded but redis failed: %w", err)
	}
	return order, nil
}

func (s *Service) Release(ctx context.Context, reservationID uuid.UUID) error {
	reservation, err := s.store.Reservation(ctx, reservationID)
	if err != nil {
		return err
	}
	if _, err := s.store.ReleaseReservation(ctx, reservationID); err != nil {
		return err
	}
	if _, err := s.redis.Release(ctx, reservation.SaleID.String(), reservationID.String(), reservation.UserID); err != nil {
		return fmt.Errorf("release postgres succeeded but redis failed: %w", err)
	}
	return nil
}
