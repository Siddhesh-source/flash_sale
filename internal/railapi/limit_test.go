package railapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	seki "github.com/Siddhesh-source/seki/sdk/go"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const policyFile = "../../deploy/seki/tatkal.json"

// policies says to Seki what rules says to one server.
func policies() map[string]any {
	var all []any
	for _, r := range rules {
		limit, window := r.perSecond, 1 // Seki counts whole requests in a window
		for limit != math.Trunc(limit) {
			window *= 10
			limit = math.Round(r.perSecond*float64(window)*1e6) / 1e6
		}
		all = append(all, map[string]any{
			"id": r.name, "match": map[string]any{"limit": r.name, "caller": "*"},
			"algorithm": map[string]any{"type": "token_bucket", "limit": limit, "window": fmt.Sprintf("%ds", window), "burst": r.burst},
			"profile":   "standard", "accounting": "atomic",
			"on_failure": map[string]any{"mode": "closed"}, // each server then counts by itself
		})
	}
	return map[string]any{"namespace": "tatkal", "policies": all}
}

func TestSekiHasTheSameLimits(t *testing.T) {
	want, err := json.Marshal(policies())
	require.NoError(t, err)
	if os.Getenv("UPDATE") != "" {
		lines := []string{}
		for _, p := range policies()["policies"].([]any) {
			line, err := json.Marshal(p)
			require.NoError(t, err)
			lines = append(lines, "    "+string(line))
		}
		text := "{\n  \"namespace\": \"tatkal\",\n  \"policies\": [\n" + strings.Join(lines, ",\n") + "\n  ]\n}\n"
		require.NoError(t, os.WriteFile(policyFile, []byte(text), 0o600))
	}
	got, err := os.ReadFile(policyFile)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got), "run this test with UPDATE=1")
}

// startSeki runs the version of Seki that go.mod names, over the test Redis.
func startSeki(t *testing.T) (address string, stop func()) {
	t.Helper()
	if os.Getenv("TEST_REDIS_URL") == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_REDIS_URL must be set in CI")
		}
		t.Skip("TEST_REDIS_URL not set")
	}
	version, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Version}}", "github.com/Siddhesh-source/seki").Output()
	require.NoError(t, err)
	folder := t.TempDir()
	install := exec.CommandContext(t.Context(), "go", "install", "github.com/Siddhesh-source/seki/cmd/seki@"+strings.TrimSpace(string(version)))
	install.Env = append(os.Environ(), "GOBIN="+folder)
	out, err := install.CombinedOutput()
	require.NoError(t, err, string(out))

	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address = l.Addr().String()
	require.NoError(t, l.Close())
	for _, name := range []string{"key", "clients.json", "tatkal.json"} {
		text, err := os.ReadFile(filepath.Join(filepath.Dir(policyFile), name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(folder, name), text, 0o600))
	}
	config := fmt.Sprintf(`{"listen":{"rest":"127.0.0.1:0","grpc":%q,"admin":"127.0.0.1:0"},"plaintext":true,"redis":{"addresses":[%q],"pool":16},
		"key_secret_file":"key","policies":["tatkal.json"],"clients":"clients.json","drain":"0s"}`, address, newRedis(t).Addr)
	require.NoError(t, os.WriteFile(filepath.Join(folder, "seki.json"), []byte(config), 0o600))
	ctx, cancel := context.WithCancel(t.Context())
	node := exec.CommandContext(ctx, filepath.Join(folder, "seki"), "-config", filepath.Join(folder, "seki.json"))
	node.Stderr = t.Output()
	require.NoError(t, node.Start())
	stop = func() { cancel(); _ = node.Wait() }
	t.Cleanup(stop)
	require.Eventually(t, func() bool {
		c, err := net.Dial("tcp", address)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	}, 10*time.Second, 20*time.Millisecond)
	return address, stop
}

// server is one API server with nothing but a limit.
func server(t *testing.T, address string, rl rule) (ask func(from string) *httptest.ResponseRecorder) {
	t.Helper()
	c, err := seki.New(seki.Options{Address: address, Token: "seki_local", Plaintext: true, Fallback: seki.Closed(), Timeout: time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	h := (&API{shared: &sharedLimits{seki: c}}).limit(rl)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	return func(from string) *httptest.ResponseRecorder {
		w, r := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = from
		h.ServeHTTP(w, r)
		return w
	}
}

func TestServersShareOneLimit(t *testing.T) {
	address, stop := startSeki(t)
	servers := []func(string) *httptest.ResponseRecorder{}
	for range 3 {
		servers = append(servers, server(t, address, secretRule))
	}
	count := func(from func(i int) string) (allowed int, last *httptest.ResponseRecorder) {
		for i := range 12 {
			if last = servers[i%3](from(i)); last.Code == http.StatusOK {
				allowed++
			}
		}
		return allowed, last
	}
	// Two addresses of one IPv6 customer, new in every run.
	id := uuid.New()
	home := fmt.Sprintf("2001:db8:%x:%x::", id[:2], id[2:4])
	allowed, last := count(func(i int) string { return fmt.Sprintf("[%s%d]:1", home, i%2+1) })
	assert.Equal(t, int(secretRule.burst), allowed, "three servers, one caller")
	assert.Equal(t, http.StatusTooManyRequests, last.Code)
	assert.NotEmpty(t, last.Header().Get("Retry-After"))

	// Without Seki each server counts by itself, and lets fewer guesses through.
	stop()
	other := fmt.Sprintf("[2001:db8:%x:%x::1]:1", id[4:6], id[6:8])
	start := time.Now()
	allowed, last = count(func(int) string { return other })
	assert.Equal(t, 3*2, allowed, "three servers, each alone")
	assert.NotEmpty(t, last.Header().Get("Retry-After"))
	assert.Less(t, time.Since(start), time.Second, "requests do not wait for a dead Seki")
}

// A Seki that takes a question and never answers costs one request its
// timeout, not every request.
func TestHangingSekiSlowsOneRequest(t *testing.T) {
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	ask := server(t, l.Addr().String(), readRule)
	start := time.Now()
	for range 20 {
		assert.Equal(t, http.StatusOK, ask("192.0.2.1:1").Code)
	}
	assert.Less(t, time.Since(start), 1900*time.Millisecond)
}
