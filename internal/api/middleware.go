package api

import (
	"log"
	"net/http"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/problem"
)

func LoggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		log.Printf("%s %s", r.Method, r.URL.Path)
		next.ServeHTTP(w, r)
		log.Printf("Completed in %v", time.Since(start))
	})
}

func RecoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				log.Printf("Panic recovered: %v", err)
				problem.Write(w, http.StatusInternalServerError, "Internal Server Error", "The server could not complete the request.")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
