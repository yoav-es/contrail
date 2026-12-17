// Command api serves the Contrail HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/yoav-es/contrail/backend/internal/app"
	"github.com/yoav-es/contrail/backend/internal/config"
	"github.com/yoav-es/contrail/backend/internal/db"
	"github.com/yoav-es/contrail/backend/internal/metrics"
)

// buildID ends up in every ETag. It is set at build time with
//
//	go build -ldflags "-X main.buildID=$(git rev-parse --short HEAD)"
//
// (-X overwrites a package-level string variable in the binary); a plain
// `go run` keeps "dev".
var buildID = "dev"

// main only calls run and handles its error. Keeping logic in run() means
// it returns errors like any other function (and deferred cleanups run),
// instead of calling os.Exit from deep inside.
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "api:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnv(os.LookupEnv)
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))

	// ctx is cancelled when the process gets Ctrl+C or SIGTERM
	// (what `docker compose stop` sends). Everything long-running (the
	// servers, the cache refresher) stops when it is.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	m := metrics.New()
	api, err := app.New(pool, log,
		app.WithCache(cfg.CacheEnabled),
		app.WithEngine(cfg.ConnectionsEngine),
		app.WithBuildID(buildID),
		app.WithMetrics(m),
		app.WithLiveStream(cfg.LiveStreamMaxClients, cfg.LiveStreamRefresh),
	)
	if err != nil {
		return err
	}

	// No WriteTimeout: /live/stream responses last as long as the client
	// stays; each stream write has its own deadline instead.
	apiServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	// Shutdown waits for running requests to finish, and an SSE stream
	// never does by itself. RegisterOnShutdown runs api.Close when
	// Shutdown starts: the hub closes every stream, the handlers return.
	apiServer.RegisterOnShutdown(api.Close)
	servers := []*http.Server{apiServer}
	if cfg.MetricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", m.Handler())
		servers = append(servers, &http.Server{
			Addr:              cfg.MetricsAddr,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
		})
	}

	// Bind the ports first, so "address in use" is a startup error, then
	// serve each in its own goroutine; errCh carries their results back.
	errCh := make(chan error, len(servers))
	for _, srv := range servers {
		l, err := net.Listen("tcp", srv.Addr)
		if err != nil {
			return fmt.Errorf("listen %s: %w", srv.Addr, err)
		}
		go func() {
			log.Info("listening", "addr", srv.Addr)
			errCh <- srv.Serve(l)
		}()
	}

	// /healthz answers already; /readyz waits for the first snapshot,
	// which Start builds after the stream hub's first picture.
	api.Start(ctx, log, cfg.CacheRefreshInterval)

	// Wait for whichever comes first: a shutdown signal or a server failure.
	select {
	case err := <-errCh:
		return fmt.Errorf("server: %w", err)
	case <-ctx.Done():
		log.Info("shutting down")
	}

	// Graceful shutdown: stop accepting new requests, let running ones finish.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	for _, srv := range servers {
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
	}
	for range servers {
		if err := <-errCh; !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("server: %w", err)
		}
	}
	return nil
}
