package config

import (
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	for _, k := range []string{"REDIS_URL", "DATABASE_URL", "JWT_SECRET", "SERVER_PORT", "RESERVATION_TTL_SECONDS",
		"RATE_LIMIT_CAPACITY", "RATE_LIMIT_RATE_PER_SEC", "RECONCILIATION_INTERVAL_SECONDS"} {
		t.Setenv(k, "")
	}
	t.Setenv("JWT_SECRET", "test-secret")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() with no env: %v", err)
	}
	if cfg.ServerPort != "8080" || cfg.ReservationTTLSeconds != 600 || cfg.RateLimitCapacity != 10 {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	tests := []struct {
		name, key, value, wantErr string
	}{
		{"not an integer", "RESERVATION_TTL_SECONDS", "ten", "not an integer"},
		{"not a number", "RATE_LIMIT_RATE_PER_SEC", "fast", "not a number"},
		{"zero ttl", "RESERVATION_TTL_SECONDS", "0", "must be positive"},
		{"negative interval", "RECONCILIATION_INTERVAL_SECONDS", "-5", "must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.key, tt.value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Load() error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}
