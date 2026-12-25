// Command fakeid runs the pretend sign-in provider on this machine, for trying
// sign-in without Google. Set GOOGLE_ISSUER of the API to its address.
package main

import (
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakeid"
)

func main() {
	const addr = "127.0.0.1:8092"
	provider, err := fakeid.New("http://"+addr, os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET"))
	if err != nil {
		slog.Error("fakeid stopped", "error", err)
		os.Exit(1)
	}
	srv := &http.Server{Addr: addr, Handler: provider, ReadHeaderTimeout: 5 * time.Second}
	slog.Info("fakeid is listening", "addr", addr)
	slog.Error("fakeid stopped", "error", srv.ListenAndServe())
	os.Exit(1)
}
