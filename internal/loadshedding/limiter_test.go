package loadshedding

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLimiterShedsImmediatelyPastLimit(t *testing.T) {
	limiter := New(1, time.Second)
	started := make(chan struct{})
	finish := make(chan struct{})
	handler := limiter.Handler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-finish
	}))
	firstDone := make(chan struct{})
	go func() {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/reserve", nil))
		close(firstDone)
	}()
	<-started
	second := httptest.NewRecorder()
	handler.ServeHTTP(second, httptest.NewRequest(http.MethodPost, "/reserve", nil))
	if second.Code != http.StatusServiceUnavailable || second.Header().Get("Retry-After") != "1" {
		t.Fatalf("shed response = %d, Retry-After %q", second.Code, second.Header().Get("Retry-After"))
	}
	close(finish)
	<-firstDone
}

func TestLimiterMultiplicativelyDecreasesOnSlowRequest(t *testing.T) {
	limiter := New(8, time.Millisecond)
	limiter.inFlight = 1
	limiter.done(10 * time.Millisecond)
	limiter.mu.Lock()
	decreased := limiter.limit
	limiter.mu.Unlock()
	if decreased != 4 {
		t.Fatalf("limit after slow request = %d, want 4", decreased)
	}
}

func TestLimiterAdditivelyIncreasesOnFastRequest(t *testing.T) {
	limiter := New(8, time.Second)
	limiter.inFlight = 1
	limiter.done(time.Millisecond)
	limiter.mu.Lock()
	increased := limiter.limit
	limiter.mu.Unlock()
	if increased != 9 {
		t.Fatalf("limit after fast request = %d, want 9", increased)
	}
}
