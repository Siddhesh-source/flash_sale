//go:build integration

package waitlist

import (
	"context"
	"testing"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/config"
	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	"github.com/Siddhesh-source/flash-sale/internal/models"
	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTestServices(t *testing.T) (*inventory.Service, *Service, *redisclient.Client, *pgxpool.Pool) {
	cfg, err := config.Load()
	require.NoError(t, err)

	redisClient, err := redisclient.NewClient(cfg.RedisURL)
	require.NoError(t, err)

	db, err := pgxpool.New(context.Background(), cfg.DatabaseURL)
	require.NoError(t, err)

	inventoryService := inventory.NewService(redisClient, db)
	waitlistService := NewService(redisClient)

	return inventoryService, waitlistService, redisClient, db
}

func TestJoinWaitlistWhenStockAvailable(t *testing.T) {
	inventoryService, waitlistService, redisClient, db := setupTestServices(t)
	defer redisClient.Close()
	defer db.Close()

	ctx := context.Background()

	sale := &models.Sale{
		Name:       "Test Stock Available",
		TotalStock: 5,
		StartTime:  time.Now(),
		EndTime:    time.Now().Add(1 * time.Hour),
	}

	err := inventoryService.CreateSale(ctx, sale)
	require.NoError(t, err)

	userID := uuid.New()
	_, err = waitlistService.Join(ctx, sale.ID, userID.String())
	assert.Error(t, err)
	assert.Equal(t, "stock available", err.Error())
}

func TestJoinWaitlistTwice(t *testing.T) {
	inventoryService, waitlistService, redisClient, db := setupTestServices(t)
	defer redisClient.Close()
	defer db.Close()

	ctx := context.Background()

	sale := &models.Sale{
		Name:       "Test Duplicate Join",
		TotalStock: 0,
		StartTime:  time.Now(),
		EndTime:    time.Now().Add(1 * time.Hour),
	}

	err := inventoryService.CreateSale(ctx, sale)
	require.NoError(t, err)

	userID := uuid.New()

	join1, err := waitlistService.Join(ctx, sale.ID, userID.String())
	require.NoError(t, err)
	assert.Equal(t, 1, join1.Position)

	_, err = waitlistService.Join(ctx, sale.ID, userID.String())
	assert.Error(t, err)
	assert.Equal(t, "already in waitlist", err.Error())
}

func TestAdmissionOrderEqualsArrivalOrderWithinBatch(t *testing.T) {
	inventoryService, waitlistService, redisClient, db := setupTestServices(t)
	defer redisClient.Close()
	defer db.Close()

	sale := &models.Sale{Name: "Test Admission Order", TotalStock: 0, StartTime: time.Now().Add(-time.Second), EndTime: time.Now().Add(time.Hour)}
	require.NoError(t, inventoryService.CreateSale(context.Background(), sale))
	users := make([]string, 12)
	for i := range users {
		users[i] = uuid.NewString()
		_, err := waitlistService.Join(context.Background(), sale.ID, users[i])
		require.NoError(t, err)
	}

	waitlistService.admit(context.Background())
	for i, userID := range users {
		_, err := redisClient.LoadAdmission(context.Background(), sale.ID.String(), userID)
		if i < 10 && err != nil {
			t.Fatalf("arrival %d was not admitted: %v", i, err)
		}
		if i >= 10 && err == nil {
			t.Fatalf("arrival %d was admitted outside the batch", i)
		}
	}
}

func TestAdmissionTokenCannotBeReused(t *testing.T) {
	inventoryService, waitlistService, redisClient, db := setupTestServices(t)
	defer redisClient.Close()
	defer db.Close()

	sale := &models.Sale{Name: "Test Admission Reuse", TotalStock: 0, StartTime: time.Now().Add(-time.Second), EndTime: time.Now().Add(time.Hour)}
	require.NoError(t, inventoryService.CreateSale(context.Background(), sale))
	userID := uuid.NewString()
	_, err := waitlistService.Join(context.Background(), sale.ID, userID)
	require.NoError(t, err)
	waitlistService.admit(context.Background())
	token, err := redisClient.LoadAdmission(context.Background(), sale.ID.String(), userID)
	require.NoError(t, err)
	require.NoError(t, waitlistService.Consume(context.Background(), sale.ID, userID, token))
	assert.Error(t, waitlistService.Consume(context.Background(), sale.ID, userID, token))
}
