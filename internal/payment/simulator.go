package payment

import (
	"context"
	"math/rand"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Simulator struct {
	store          *store.Store
	latency        time.Duration
	timeout        time.Duration
	failureRate    float64
	duplicateRate  float64
	outOfOrderRate float64
}

func New(db *pgxpool.Pool, latency, timeout time.Duration, failureRate, duplicateRate, outOfOrderRate float64) *Simulator {
	return &Simulator{store: store.New(db), latency: latency, timeout: timeout, failureRate: failureRate, duplicateRate: duplicateRate, outOfOrderRate: outOfOrderRate}
}

func (s *Simulator) HandleConfirmed(saleID, reservationID, userID string) {
	reservation, err := uuid.Parse(reservationID)
	if err != nil {
		return
	}
	go s.settle(reservation)
}

func (s *Simulator) settle(reservationID uuid.UUID) {
	if s.latency > 0 {
		time.Sleep(s.latency)
	}
	fail := (s.timeout > 0 && s.latency > s.timeout) || rand.Float64() < s.failureRate
	if rand.Float64() < s.outOfOrderRate {
		if fail {
			_ = s.store.MarkPaid(context.Background(), reservationID)
		} else {
			_ = s.store.MarkPaymentFailed(context.Background(), reservationID)
		}
	}
	s.apply(reservationID, fail)
	if rand.Float64() < s.duplicateRate {
		s.apply(reservationID, fail)
	}
}

func (s *Simulator) apply(reservationID uuid.UUID, fail bool) {
	if fail {
		_ = s.store.MarkPaymentFailed(context.Background(), reservationID)
	} else {
		_ = s.store.MarkPaid(context.Background(), reservationID)
	}
}
