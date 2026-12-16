package handlers

import (
	"encoding/json"
	"testing"
)

func FuzzDemoTokenRequestDecoder(f *testing.F) {
	for _, seed := range []string{`{"name":"demo"}`, `{}`, `null`, `{"name":123}`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		var request DemoTokenRequest
		_ = json.Unmarshal([]byte(body), &request)
	})
}

func FuzzCreateSaleRequestDecoder(f *testing.F) {
	for _, seed := range []string{`{"name":"demo","total_stock":1}`, `{}`, `null`, `{"total_stock":"one"}`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		var request CreateSaleRequest
		_ = json.Unmarshal([]byte(body), &request)
	})
}
