package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/route"
)

func hardenedHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if config.IsProdEnv() {
			w.Header().Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		}
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[CallTag Backend] Panic recovered on %s %s: %v", r.Method, helper.MaskPhoneInPath(r.URL.Path), rec)
				helper.WriteError(w, http.StatusInternalServerError, "Terjadi kesalahan internal server")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func newHTTPServer(port string, handler http.Handler) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("/", hardenedHandler(handler))
	return &http.Server{
		Addr:              ":" + port,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}

func main() {
	config.InitDatabase()
	config.StartMaintenanceScheduler(config.MongoDB, 6*time.Hour)

	port := config.GetPort()
	srv := newHTTPServer(port, http.HandlerFunc(route.URL))

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-sigCtx.Done()
		log.Println("[CallTag Backend gocroot] Menerima sinyal berhenti, memulai graceful shutdown...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("[CallTag Backend gocroot] Graceful shutdown error: %v", err)
		}
		config.StopMaintenanceScheduler()
		config.StopReportReviewBackfill()
		if config.MongoClient != nil {
			_ = config.MongoClient.Disconnect(shutdownCtx)
		}
	}()

	log.Printf("[CallTag Backend gocroot] Server berjalan pada http://localhost:%s\n", port)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("[CallTag Backend gocroot] Server berhenti: %v\n", err)
	}
}
