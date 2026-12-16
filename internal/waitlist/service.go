package waitlist

import (
	"context"
	"errors"
	"fmt"
	"time"

	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/google/uuid"
)

var (
	ErrStockAvailable = errors.New("stock available")
	ErrAlreadyQueued  = errors.New("already in waitlist")
	ErrNotFound       = errors.New("user not in waitlist")
)

type Service struct {
	redis *redisclient.Client
}

func NewService(redis *redisclient.Client) *Service {
	return &Service{
		redis: redis,
	}
}

type JoinResponse struct {
	Position int       `json:"position"`
	JoinedAt time.Time `json:"joined_at"`
}

type PositionResponse struct {
	Position     int `json:"position"`
	TotalWaiting int `json:"total_waiting"`
}

func (s *Service) Join(ctx context.Context, saleID uuid.UUID, userID string) (*JoinResponse, error) {
	timestamp := time.Now().Unix()

	rank, err := s.redis.WaitlistJoin(ctx, saleID.String(), userID, timestamp)
	if err != nil {
		return nil, fmt.Errorf("failed to join waitlist: %w", err)
	}

	if rank == -1 {
		return nil, ErrStockAvailable
	}

	if rank == -2 {
		return nil, ErrAlreadyQueued
	}

	return &JoinResponse{
		Position: int(rank) + 1,
		JoinedAt: time.Unix(timestamp, 0),
	}, nil
}

func (s *Service) GetPosition(ctx context.Context, saleID uuid.UUID, userID string) (*PositionResponse, error) {
	rdb := s.redis.GetClient()
	waitlistKey := fmt.Sprintf("sale:%s:waitlist", saleID)

	rank, err := rdb.ZRank(ctx, waitlistKey, userID).Result()
	if err != nil {
		return nil, ErrNotFound
	}

	total, err := rdb.ZCard(ctx, waitlistKey).Result()
	if err != nil {
		return nil, fmt.Errorf("failed to get waitlist size: %w", err)
	}

	return &PositionResponse{
		Position:     int(rank) + 1,
		TotalWaiting: int(total),
	}, nil
}

func (s *Service) Leave(ctx context.Context, saleID uuid.UUID, userID string) error {
	rdb := s.redis.GetClient()
	waitlistKey := fmt.Sprintf("sale:%s:waitlist", saleID)

	removed, err := rdb.ZRem(ctx, waitlistKey, userID).Result()
	if err != nil {
		return fmt.Errorf("failed to leave waitlist: %w", err)
	}

	if removed == 0 {
		return ErrNotFound
	}

	return nil
}
