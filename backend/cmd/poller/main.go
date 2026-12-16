// Command poller ingests live aircraft positions (docs/specs/live-ingestion.md).
// One instance runs at a time, guarded by a PostgreSQL advisory lock.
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

	"github.com/jackc/pgx/v5"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/config"
	"github.com/yoav-es/contrail/backend/internal/db"
	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/poller"
	"github.com/yoav-es/contrail/backend/internal/store"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "poller:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.PollerFromEnv(os.LookupEnv)
	if err != nil {
		return err // includes LIVE_SOURCE=opensky|adsblol: "not implemented until M6"
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))

	// SIGTERM (docker compose stop) or Ctrl+C cancels ctx; everything below
	// stops when it is.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	var src live.PositionSource
	switch cfg.Source {
	case "replay":
		src = live.NewReplay(live.SimConfig{Seed: cfg.SimSeed, Aircraft: cfg.SimAircraft},
			live.LoadRoutes(store.New(pool)))
	default: // config already refused the others
		return fmt.Errorf("LIVE_SOURCE=%s: %w", cfg.Source, live.ErrNotImplemented)
	}
	m := poller.NewMetrics(src.Name())

	// Metrics first, so a poller waiting for the lock is visible
	// (contrail_poller_lock_held 0).
	var metricsSrv *http.Server
	metricsErr := make(chan error, 1)
	if cfg.MetricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", m.Handler())
		metricsSrv = &http.Server{Addr: cfg.MetricsAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		l, err := net.Listen("tcp", cfg.MetricsAddr)
		if err != nil {
			return fmt.Errorf("listen %s: %w", cfg.MetricsAddr, err)
		}
		go func() {
			log.Info("metrics listening", "addr", cfg.MetricsAddr)
			metricsErr <- metricsSrv.Serve(l)
		}()
		defer func() {
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = metricsSrv.Shutdown(sctx)
		}()
	}

	lock, err := poller.AcquireLock(ctx, func(ctx context.Context) (*pgx.Conn, error) {
		return pgx.Connect(ctx, cfg.DatabaseURL)
	}, clock.Real{}, log, m)
	if errors.Is(err, context.Canceled) {
		log.Info("stopped before acquiring the lock")
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Release() // closing the connection releases the lock

	p := poller.New(pool, poller.Config{
		Source: src,
		BBox:   cfg.BBox,
		Pacing: poller.Pacing{
			Interval: cfg.PollInterval, MaxBackoff: cfg.MaxBackoff, CreditsPerPoll: cfg.CreditsPerPoll,
		},
		FetchTimeout: cfg.FetchTimeout,
		Retention:    cfg.Retention,
		Metrics:      m,
		Log:          log,
		Lock:         lock,
	})
	log.Info("polling", "source", src.Name(), "bbox", cfg.BBox.String(), "interval", cfg.PollInterval.String())

	runErr := make(chan error, 1)
	go func() { runErr <- p.Run(ctx) }()
	select {
	case err := <-runErr:
		if err != nil {
			return err
		}
	case err := <-metricsErr:
		stop()
		if rerr := <-runErr; rerr != nil {
			log.Error("poller stopped with an error", "err", rerr)
		}
		return fmt.Errorf("metrics server: %w", err)
	}
	log.Info("shut down")
	return nil
}
