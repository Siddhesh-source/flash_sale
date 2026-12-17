package waitlist

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/admission"
	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/google/uuid"
)

var (
	ErrStockAvailable = errors.New("stock available")
	ErrAlreadyQueued  = errors.New("already in waitlist")
	ErrNotFound       = errors.New("user not in waitlist")
)

type Service struct {
	redis         *redisclient.Client
	secret        string
	batchSize     int64
	maxDifficulty int
}

func NewService(redis *redisclient.Client, secret ...string) *Service {
	key := "development-admission-secret"
	if len(secret) > 0 && secret[0] != "" {
		key = secret[0]
	}
	return &Service{
		redis: redis, secret: key, batchSize: 10, maxDifficulty: 8,
	}
}

type JoinResponse struct {
	Position int       `json:"position"`
	JoinedAt time.Time `json:"joined_at"`
}

type PositionResponse struct {
	Position           int    `json:"position"`
	TotalWaiting       int    `json:"total_waiting"`
	AdmissionToken     string `json:"admission_token,omitempty"`
	AdmissionChallenge string `json:"admission_challenge,omitempty"`
	ProofDifficulty    int    `json:"proof_difficulty,omitempty"`
}

func (s *Service) Join(ctx context.Context, saleID uuid.UUID, userID string) (*JoinResponse, error) {
	timestamp := time.Now().UnixMilli()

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
	if err := s.redis.MarkQueued(ctx, saleID.String(), userID, time.Hour); err != nil {
		return nil, fmt.Errorf("mark queued user: %w", err)
	}

	return &JoinResponse{
		Position: int(rank) + 1,
		JoinedAt: time.UnixMilli(timestamp),
	}, nil
}

func (s *Service) GetPosition(ctx context.Context, saleID uuid.UUID, userID string) (*PositionResponse, error) {
	if token, err := s.redis.LoadAdmission(ctx, saleID.String(), userID); err == nil {
		claims, err := admission.Parse(s.secret, token)
		if err == nil {
			return &PositionResponse{AdmissionToken: token, AdmissionChallenge: claims.Challenge, ProofDifficulty: claims.Difficulty}, nil
		}
	}
	s.admit(ctx)
	if token, err := s.redis.LoadAdmission(ctx, saleID.String(), userID); err == nil {
		claims, err := admission.Parse(s.secret, token)
		if err == nil {
			return &PositionResponse{AdmissionToken: token, AdmissionChallenge: claims.Challenge, ProofDifficulty: claims.Difficulty}, nil
		}
	}
	rank, total, err := s.redis.WaitlistRank(ctx, saleID.String(), userID)
	if err != nil {
		return nil, ErrNotFound
	}

	return &PositionResponse{
		Position:     int(rank) + 1,
		TotalWaiting: int(total),
	}, nil
}

func (s *Service) Leave(ctx context.Context, saleID uuid.UUID, userID string) error {
	removed, err := s.redis.GetClient().ZRem(ctx, fmt.Sprintf("{sale:%s}:waitlist", saleID), userID).Result()
	if err != nil {
		return fmt.Errorf("failed to leave waitlist: %w", err)
	}

	if removed == 0 {
		return ErrNotFound
	}

	return nil
}

func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.admit(ctx)
		}
	}
}

func (s *Service) admit(ctx context.Context) {
	sales, err := s.redis.SaleIDs(ctx)
	if err != nil {
		return
	}
	for _, saleID := range sales {
		start, err := s.redis.SaleStart(ctx, saleID)
		if err != nil || time.Now().Unix() < start {
			continue
		}
		users, err := s.redis.WaitlistPop(ctx, saleID, s.batchSize)
		if err != nil {
			continue
		}
		for _, userID := range users {
			challenge := uuid.NewString()
			total, _ := s.redis.GetClient().ZCard(ctx, fmt.Sprintf("{sale:%s}:waitlist", saleID)).Result()
			difficulty := int(total / 100)
			if difficulty > s.maxDifficulty {
				difficulty = s.maxDifficulty
			}
			token, err := admission.Issue(s.secret, admission.Claims{SaleID: saleID, UserID: userID, Challenge: challenge, Difficulty: difficulty, Expires: time.Now().Add(5 * time.Minute).Unix()})
			if err == nil {
				_ = s.redis.StoreAdmission(ctx, saleID, userID, token, 5*time.Minute)
			}
		}
	}
}

func (s *Service) Validate(ctx context.Context, saleID uuid.UUID, userID, token, proof string) error {
	start, err := s.redis.SaleStart(ctx, saleID.String())
	if err != nil || time.Now().Unix() < start {
		return nil
	}
	if token == "" {
		if s.redis.IsQueued(ctx, saleID.String(), userID) {
			return errors.New("admission token required")
		}
		if _, err := s.redis.LoadAdmission(ctx, saleID.String(), userID); err == nil {
			return errors.New("admission token required")
		}
		return nil
	}
	if token == "" {
		return errors.New("admission token required")
	}
	claims, err := admission.Parse(s.secret, token)
	if err != nil || claims.SaleID != saleID.String() || claims.UserID != userID || !admission.ValidProof(claims.Challenge, proof, claims.Difficulty) {
		return errors.New("invalid admission token or proof")
	}
	stored, err := s.redis.LoadAdmission(ctx, saleID.String(), userID)
	if err != nil || stored != token {
		return errors.New("admission token is not active")
	}
	return nil
}

func (s *Service) Consume(ctx context.Context, saleID uuid.UUID, userID, token string) error {
	consumed, err := s.redis.ConsumeAdmission(ctx, saleID.String(), userID, token)
	if err != nil {
		return fmt.Errorf("consume admission token: %w", err)
	}
	if !consumed {
		return errors.New("admission token already used")
	}
	_ = s.redis.ClearQueued(ctx, saleID.String(), userID)
	return nil
}
