// Command gateway runs the Smart LLM Gateway HTTP server.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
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
		log.Warn("no server key: provider only used by callers who bring their own key", "provider", p)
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
		if o.TLSConfig == nil && strings.Contains(o.Addr, ".upstash.io") {
			// Upstash only accepts TLS. A plain redis:// URL fails with a
			// confusing "EOF", so upgrade it and say so.
			o.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
			log.Warn("REDIS_URL uses redis:// but Upstash requires TLS: using TLS anyway (prefer rediss://)")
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
	rdb := redis.NewClient(opts)
	// Fail loudly at startup instead of on the first signup. We still start,
	// because the gateway can serve chat (fail-open) without Redis.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Error("cannot reach redis: check REDIS_URL (Upstash needs rediss:// and the real password)", "err", err)
	} else {
		log.Info("redis connected")
	}
	return rdb, nil
}
