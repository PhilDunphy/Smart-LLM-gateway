// Command gateway runs the Smart LLM Gateway HTTP server.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/config"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/server"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	for _, p := range cfg.Skipped {
		log.Warn("provider disabled: API key not set", "provider", p)
	}
	rdb, err := connectRedis(cfg, log)
	if err != nil {
		log.Error("redis", "err", err)
		os.Exit(1)
	}
	srv := server.New(cfg, rdb, log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go srv.WatchBreakers(ctx)

	hs := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		log.Info("gateway listening", "addr", cfg.ListenAddr, "providers", len(cfg.Providers), "tenants", len(cfg.Tenants))
		if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("listen", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	// Graceful shutdown: Kubernetes sends SIGTERM, we stop taking new
	// requests and let in-flight LLM calls finish (up to 25s).
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	_ = hs.Shutdown(shutdownCtx)
	_ = rdb.Close()
}

// connectRedis picks where shared state lives:
//
//	REDIS_URL  (e.g. rediss://...upstash.io)  hosted Redis, survives restarts
//	REDIS_ADDR (host:port)                    docker-compose / Kubernetes
//	neither                                   embedded in-process Redis, so the
//	                                          single binary runs with zero setup
//
// Embedded mode is for one instance only: state is lost on restart and not
// shared between replicas.
func connectRedis(cfg *config.Config, log *slog.Logger) (*redis.Client, error) {
	var opts *redis.Options
	switch {
	case cfg.RedisURL != "":
		o, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			return nil, err
		}
		opts = o
		log.Info("using hosted redis", "addr", o.Addr, "tls", o.TLSConfig != nil)
	case cfg.RedisAddr != "":
		opts = &redis.Options{Addr: cfg.RedisAddr}
		log.Info("using redis", "addr", cfg.RedisAddr)
	default:
		mr := miniredis.NewMiniRedis()
		if err := mr.Start(); err != nil {
			return nil, err
		}
		opts = &redis.Options{Addr: mr.Addr()}
		log.Warn("no REDIS_URL/REDIS_ADDR: using embedded in-memory redis (single instance, state lost on restart)")
	}
	opts.DialTimeout = 2 * time.Second
	opts.ReadTimeout = 500 * time.Millisecond
	return redis.NewClient(opts), nil
}
