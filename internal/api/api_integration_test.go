package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/inventory"
	"github.com/Siddhesh-source/flash-sale/internal/loadshedding"
	"github.com/Siddhesh-source/flash-sale/internal/models"
	"github.com/Siddhesh-source/flash-sale/internal/ratelimit"
	redisclient "github.com/Siddhesh-source/flash-sale/internal/redis"
	"github.com/Siddhesh-source/flash-sale/internal/reservation"
	"github.com/Siddhesh-source/flash-sale/internal/waitlist"
	ws "github.com/Siddhesh-source/flash-sale/internal/websocket"
	"github.com/Siddhesh-source/flash-sale/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

var apiTestDB *pgxpool.Pool
var apiTestRedis *redisclient.Client

func TestMain(m *testing.M) {
	databaseURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if databaseURL == "" || redisURL == "" {
		fmt.Println("api: TEST_DATABASE_URL and TEST_REDIS_URL not set, skipping integration tests")
		os.Exit(m.Run())
	}
	ctx := context.Background()
	var err error
	apiTestDB, err = pgxpool.New(ctx, databaseURL)
	if err != nil {
		panic(err)
	}
	if err := migrations.Up(ctx, stdlib.OpenDBFromPool(apiTestDB)); err != nil {
		panic(err)
	}
	apiTestRedis, err = redisclient.NewClient(redisURL)
	if err != nil {
		panic(err)
	}
	code := m.Run()
	apiTestRedis.Close()
	apiTestDB.Close()
	os.Exit(code)
}

func apiRouter(t *testing.T, capacity, rate float64) (*chiRouter, *auth.Authenticator) {
	t.Helper()
	limiter, err := ratelimit.NewLimiter(apiTestRedis.GetClient(), capacity, rate)
	if err != nil {
		t.Fatal(err)
	}
	authenticator := auth.New("test-secret")
	inventoryService := inventory.NewService(apiTestRedis, apiTestDB)
	reservationService := reservation.NewService(apiTestRedis, apiTestDB, 600)
	waitlistService := waitlist.NewService(apiTestRedis)
	wsHandler := ws.NewHandler(ws.NewHub(), inventoryService, authenticator)
	return &chiRouter{handler: NewRouter(inventoryService, reservationService, waitlistService, wsHandler, limiter, authenticator, loadshedding.New(100, time.Second))}, authenticator
}

type chiRouter struct{ handler http.Handler }

func newAPIRequest(method, target, token, remote string) *http.Request {
	request := httptest.NewRequest(method, target, nil)
	request.RemoteAddr = remote
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	return request
}

func issueToken(t *testing.T, authenticator *auth.Authenticator, name string) string {
	t.Helper()
	token, err := authenticator.Issue(name)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func createActiveSale(t *testing.T, stock int) *models.Sale {
	t.Helper()
	service := inventory.NewService(apiTestRedis, apiTestDB)
	sale, err := service.CreateSaleAndReturn(context.Background(), &inventory.SaleInput{
		Name: "api test sale", TotalStock: stock, StartTime: time.Now().Add(-time.Minute), EndTime: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.UpdateSaleStatus(context.Background(), sale.ID, models.SaleStatusActive); err != nil {
		t.Fatal(err)
	}
	return sale
}

func TestAPIStatusCodes(t *testing.T) {
	if apiTestDB == nil || apiTestRedis == nil {
		t.Skip("TEST_DATABASE_URL and TEST_REDIS_URL are not set")
	}
	router, authenticator := apiRouter(t, 100, 100)

	unauthorized := httptest.NewRecorder()
	router.handler.ServeHTTP(unauthorized, newAPIRequest(http.MethodPost, "/api/sales/00000000-0000-0000-0000-000000000000/reservations", "", "198.51.100.1:1"))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d, want 401", unauthorized.Code)
	}

	notFound := httptest.NewRecorder()
	router.handler.ServeHTTP(notFound, newAPIRequest(http.MethodGet, "/api/sales/00000000-0000-0000-0000-000000000000", "", "198.51.100.2:1"))
	if notFound.Code != http.StatusNotFound {
		t.Fatalf("not found status = %d, want 404", notFound.Code)
	}

	conflictSale := createActiveSale(t, 0)
	conflict := httptest.NewRecorder()
	router.handler.ServeHTTP(conflict, newAPIRequest(http.MethodPost, "/api/sales/"+conflictSale.ID.String()+"/reservations", issueToken(t, authenticator, "conflict-user"), "198.51.100.3:1"))
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d, want 409", conflict.Code)
	}

	ownershipSale := createActiveSale(t, 1)
	reserve := httptest.NewRecorder()
	aliceToken := issueToken(t, authenticator, "alice")
	router.handler.ServeHTTP(reserve, newAPIRequest(http.MethodPost, "/api/sales/"+ownershipSale.ID.String()+"/reservations", aliceToken, "198.51.100.4:1"))
	if reserve.Code != http.StatusCreated {
		t.Fatalf("reserve status = %d, want 201: %s", reserve.Code, reserve.Body.String())
	}
	var reserved struct {
		ID uuid.UUID `json:"id"`
	}
	if err := json.Unmarshal(reserve.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}

	forbidden := httptest.NewRecorder()
	router.handler.ServeHTTP(forbidden, newAPIRequest(http.MethodPost, "/api/reservations/"+reserved.ID.String()+"/confirm", issueToken(t, authenticator, "bob"), "198.51.100.5:1"))
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("forbidden status = %d, want 403", forbidden.Code)
	}

	expiredSale := createActiveSale(t, 1)
	expiredReserve := httptest.NewRecorder()
	expiredToken := issueToken(t, authenticator, "expired-user")
	router.handler.ServeHTTP(expiredReserve, newAPIRequest(http.MethodPost, "/api/sales/"+expiredSale.ID.String()+"/reservations", expiredToken, "198.51.100.6:1"))
	if expiredReserve.Code != http.StatusCreated {
		t.Fatalf("expired reserve status = %d, want 201", expiredReserve.Code)
	}
	var expired struct {
		ID uuid.UUID `json:"id"`
	}
	if err := json.Unmarshal(expiredReserve.Body.Bytes(), &expired); err != nil {
		t.Fatal(err)
	}
	if _, err := apiTestDB.Exec(context.Background(), `UPDATE reservations SET expires_at = now() - interval '1 second' WHERE id = $1`, expired.ID); err != nil {
		t.Fatal(err)
	}
	expiredConfirm := httptest.NewRecorder()
	router.handler.ServeHTTP(expiredConfirm, newAPIRequest(http.MethodPost, "/api/reservations/"+expired.ID.String()+"/confirm", expiredToken, "198.51.100.7:1"))
	if expiredConfirm.Code != http.StatusGone {
		t.Fatalf("expired status = %d, want 410", expiredConfirm.Code)
	}

	limitedRouter, _ := apiRouter(t, 1, 0.0001)
	first := httptest.NewRecorder()
	second := httptest.NewRecorder()
	request := newAPIRequest(http.MethodGet, "/api/sales/00000000-0000-0000-0000-000000000000", "", "203.0.113.1:1")
	limitedRouter.handler.ServeHTTP(first, request)
	limitedRouter.handler.ServeHTTP(second, newAPIRequest(http.MethodGet, request.URL.String(), "", "203.0.113.1:1"))
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limit status = %d, want 429", second.Code)
	}
}
