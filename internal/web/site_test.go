package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPageServesFlagshipShell(t *testing.T) {
	recorder := httptest.NewRecorder()
	Page(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("page status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if !strings.Contains(recorder.Body.String(), "Night Signals") {
		t.Fatal("page does not contain flagship event name")
	}
}

func TestAssetsHandlerServesStylesheet(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/styles.css", nil)
	AssetsHandler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("asset status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if !strings.Contains(recorder.Body.String(), "--signal-600") {
		t.Fatal("stylesheet does not contain visual tokens")
	}
}
