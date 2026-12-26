package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/pickIQ/oredis/internal/config"
	"github.com/pickIQ/oredis/internal/httpapi"
	"github.com/pickIQ/oredis/internal/middleware"
	"github.com/pickIQ/oredis/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st := store.NewInMemoryStore(store.WithMaxMemory(cfg.MaxMemory))
	go st.RunJanitor(ctx, time.Minute)

	srv := &http.Server{
		Addr: fmt.Sprintf(":%d", cfg.Port),
		Handler: middleware.Logging(middleware.Recovery(
			middleware.MaxBodySize(cfg.MaxBodySize)(httpapi.NewRouter(st)),
		)),
	}

	go func() {
		slog.Info("server starting on", "port", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown failed", "err", err)
	}
}
