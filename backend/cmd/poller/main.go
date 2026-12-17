// Command poller ingests live aircraft positions (docs/specs/live-ingestion.md,
// docs/specs/live-sources.md). One instance runs at a time, guarded by a
// PostgreSQL advisory lock.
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
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/config"
	"github.com/yoav-es/contrail/backend/internal/db"
	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/live/adsblol"
	"github.com/yoav-es/contrail/backend/internal/live/opensky"
	"github.com/yoav-es/contrail/backend/internal/live/privacy"
	"github.com/yoav-es/contrail/backend/internal/live/recording"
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
		return err // every bad variable, by name; never a secret's value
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

	m := poller.NewMetrics(cfg.Source)
	src, err := newSource(cfg, pool, m, log)
	if err != nil {
		return err
	}
	filter, lists, err := newFilter(cfg, m, log)
	if err != nil {
		return err
	}
	var rec live.Recorder
	if cfg.Record {
		if rec, err = recording.NewRecorder(cfg.RecordDir, src.Name()); err != nil {
			return err
		}
		log.Info("recording", "dir", cfg.RecordDir)
	}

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

	// With the lock held this is the only poller, so today's poll_runs
	// are the requests this source already made.
	if a, ok := src.(*adsblol.Source); ok {
		now := time.Now().UTC()
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		n, err := store.New(pool).CountSourcePollRunsSince(ctx, store.CountSourcePollRunsSinceParams{
			Source: live.SourceADSBLol, Since: pgtype.Timestamptz{Time: day, Valid: true},
		})
		if err != nil {
			return fmt.Errorf("count today's adsblol requests: %w", err)
		}
		a.Seed(int(n))
		log.Info("adsblol request budget", "used_today", n, "daily", cfg.ADSBLolDailyRequests)
	}

	// The privacy lists load before the first poll (30 s at most), then
	// refresh in a goroutine. A failed first load doesn't stop polling.
	var wg sync.WaitGroup
	defer wg.Wait() // runs after the deferred cancel below: LIFO order
	if lists != nil {
		lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_ = lists.Refresh(lctx) // logs its own failure
		cancel()
		lctx, cancel = context.WithCancel(ctx)
		defer cancel()
		wg.Add(1)
		go func() { defer wg.Done(); lists.Run(lctx) }()
	}

	p := poller.New(pool, poller.Config{
		Source:   src,
		BBox:     cfg.BBox,
		Filter:   filter,
		Recorder: rec,
		Pacing: poller.Pacing{
			Interval: cfg.PollInterval, MaxBackoff: cfg.MaxBackoff, CreditsPerPoll: cfg.CreditsPerPoll,
		},
		FetchTimeout: cfg.FetchTimeout,
		Retention:    cfg.Retention,
		Metrics:      m,
		Log:          log,
		Lock:         lock,
	})
	log.Info("polling", "source", src.Name(), "bbox", cfg.BBox.String(), "interval", cfg.PollInterval.String(),
		"credits_per_poll", p.CreditsPerPoll())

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

// newSource builds the source LIVE_SOURCE names. Its HTTP clients count
// every request in contrail_poller_upstream_requests_total; they use Go's
// default User-Agent, which identifies nobody.
func newSource(cfg config.Poller, pool *pgxpool.Pool, m *poller.Metrics, log *slog.Logger) (live.PositionSource, error) {
	switch cfg.Source {
	case live.SourceOpenSky:
		log.Warn("OpenSky's terms require a written agreement for automated use of its REST API; " +
			"run this source only if you have one (see docs/specs/live-sources.md §11)")
		s, err := opensky.New(opensky.Config{
			BaseURL: cfg.OpenSkyURL, TokenURL: cfg.OpenSkyTokenURL,
			ClientID: cfg.OpenSkyClientID, ClientSecret: cfg.OpenSkyClientSecret.Reveal(),
			HTTPClient: &http.Client{Transport: m.Transport(live.SourceOpenSky, nil)},
		})
		if err != nil {
			return nil, err
		}
		if s.Anonymous() {
			log.Warn("opensky: anonymous access (no OPENSKY_CLIENT_ID/SECRET): 400 credits a day")
		}
		return s, nil
	case live.SourceADSBLol:
		if _, _, r, capped := adsblol.Circle(cfg.BBox); capped {
			log.Warn("adsblol: LIVE_BBOX is larger than adsb.lol serves; coverage is 250 nm around its centre, use a smaller box",
				"radius_nm", r, "bbox", cfg.BBox.String())
		}
		return adsblol.New(adsblol.Config{
			BaseURL: cfg.ADSBLolURL, APIKey: cfg.ADSBLolAPIKey.Reveal(), DailyRequests: cfg.ADSBLolDailyRequests,
			HTTPClient: &http.Client{Transport: m.Transport(live.SourceADSBLol, nil)},
		}), nil
	case live.SourceRecorded:
		r, err := recording.Open(cfg.Recording, clock.Real{}, log)
		if err != nil {
			return nil, err
		}
		log.Info("playing recordings", "path", cfg.Recording, "records", r.Records(), "period", r.Period().String())
		return r, nil
	default: // replay; config refused anything else
		return live.NewReplay(live.SimConfig{Seed: cfg.SimSeed, Aircraft: cfg.SimAircraft},
			live.LoadRoutes(store.New(pool))), nil
	}
}

// newFilter builds the privacy filter (live-sources.md §5): none for the
// simulator's fake aircraft; the opt-out file for every other source; the
// PIA/LADD lists only for sources without their own flags (opensky).
// lists is nil when they are not used.
func newFilter(cfg config.Poller, m *poller.Metrics, log *slog.Logger) (live.Filter, *privacy.Lists, error) {
	if cfg.Source == live.SourceReplay {
		return nil, nil, nil
	}
	f := &privacy.Filter{}
	if cfg.OptOutFile != "" {
		var err error
		if f.OptOut, err = privacy.LoadOptOut(cfg.OptOutFile); err != nil {
			return nil, nil, err
		}
		log.Info("opt-out file loaded", "path", cfg.OptOutFile, "addresses", len(f.OptOut))
	}
	if cfg.Source == live.SourceOpenSky && cfg.PrivacyLists {
		lc := adsblol.ListClient{
			BaseURL: cfg.ADSBLolURL, APIKey: cfg.ADSBLolAPIKey.Reveal(),
			HTTPClient: &http.Client{Transport: m.Transport("adsblol_lists", nil)},
		}
		f.Lists = privacy.NewLists(privacy.ListsConfig{
			Load: lc.Fetch, Refresh: cfg.PrivacyRefresh, Log: log, OnUpdate: m.PrivacyListsUpdated,
		})
	}
	return f, f.Lists, nil
}
