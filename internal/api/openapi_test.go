package api

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/auth"
	"github.com/Siddhesh-source/flash-sale/internal/loadshedding"
	"github.com/go-chi/chi/v5"
)

func TestOpenAPIContractContainsEveryRoute(t *testing.T) {
	data, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatalf("read OpenAPI contract: %v", err)
	}
	spec := string(data)
	expected := []string{
		"/auth/demo-token",
		"/healthz",
		"/metrics",
		"/admin/stream",
		"/api/sales",
		"/api/sales/{id}",
		"/api/sales/{id}/status",
		"/api/sales/{id}/reservations",
		"/api/sales/{id}/waitlist",
		"/api/sales/{id}/queue",
		"/api/sales/{id}/waitlist/position",
		"/api/reservations/{id}/confirm",
		"/api/reservations/{id}",
		"/ws/sales/{id}",
	}
	for _, route := range expected {
		if !strings.Contains(spec, "  "+route+":") {
			t.Errorf("OpenAPI contract is missing route %s", route)
		}
	}

	router := NewRouter(nil, nil, nil, nil, nil, auth.New("test-secret"), loadshedding.New(100, time.Second))
	actual := map[string]bool{}
	if err := chi.Walk(router, func(_ string, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		actual[route] = true
		return nil
	}); err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	for _, route := range expected {
		if !actual[route] {
			t.Errorf("router is missing route %s", route)
		}
	}
}
