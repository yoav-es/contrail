// Package app wires the API together: database queries, services, the data
// cache and the HTTP handler. cmd/api and the integration tests both use
// it, so the tests exercise exactly the wiring that production runs.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/airlines"
	"github.com/yoav-es/contrail/backend/internal/airports"
	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/connections"
	"github.com/yoav-es/contrail/backend/internal/countries"
	"github.com/yoav-es/contrail/backend/internal/datacache"
	"github.com/yoav-es/contrail/backend/internal/httpapi"
	"github.com/yoav-es/contrail/backend/internal/httpcache"
	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/live/stream"
	"github.com/yoav-es/contrail/backend/internal/metrics"
	"github.com/yoav-es/contrail/backend/internal/stats"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// Option configures New (functional options, as in httpapi).
type Option func(*options)

type options struct {
	cacheEnabled bool
	engine       string
	buildID      string
	metrics      *metrics.Metrics
	clock        clock.Clock
	maxClients   int
	refresh      time.Duration
}

// WithCache turns the stats cache on or off (CACHE_ENABLED). Default on.
func WithCache(enabled bool) Option { return func(o *options) { o.cacheEnabled = enabled } }

// WithEngine picks the connections engine, "memory" (default) or "sql".
func WithEngine(name string) Option { return func(o *options) { o.engine = name } }

// WithBuildID sets the build id used in ETags. Default "dev".
func WithBuildID(id string) Option { return func(o *options) { o.buildID = id } }

// WithMetrics records Prometheus metrics into m.
func WithMetrics(m *metrics.Metrics) Option { return func(o *options) { o.metrics = m } }

// WithClock sets the clock the live endpoints use for "now". Default real.
func WithClock(c clock.Clock) Option { return func(o *options) { o.clock = c } }

// WithLiveStream sets the stream hub's client limit and safety refresh
// (LIVE_STREAM_MAX_CLIENTS, LIVE_STREAM_REFRESH). Zero keeps a default.
func WithLiveStream(maxClients int, refresh time.Duration) Option {
	return func(o *options) { o.maxClients, o.refresh = maxClients, refresh }
}

// App is the assembled API.
type App struct {
	handler http.Handler
	cache   *datacache.Cache
	hub     *stream.Hub
}

// New assembles the API. The data cache starts empty: call Start, or
// Cache().Refresh, before expecting /readyz to answer 200.
func New(pool *pgxpool.Pool, log *slog.Logger, opts ...Option) (*App, error) {
	o := options{cacheEnabled: true, engine: "memory", buildID: "dev"}
	for _, opt := range opts {
		opt(&o)
	}

	q := store.New(pool) // *store.Queries satisfies every service's Store interface
	src := &source{pool: pool, stats: o.cacheEnabled, graph: o.engine == "memory"}
	cache := datacache.New(src, log, o.metrics.CacheRebuild)

	var engine connections.Engine
	switch o.engine {
	case "memory":
		engine = connections.NewMemoryEngine(func() *connections.Graph {
			if s := cache.Load(); s != nil {
				return s.Graph
			}
			return nil
		})
	case "sql":
		engine = connections.NewSQLEngine(q)
	default:
		return nil, fmt.Errorf("unknown connections engine %q", o.engine)
	}

	var statsSnapshot func() *stats.Snapshot // nil: SQL per request
	if o.cacheEnabled {
		statsSnapshot = func() *stats.Snapshot {
			if s := cache.Load(); s != nil {
				return s.Stats
			}
			return nil
		}
	}

	o.metrics.RegisterPool(pool)
	o.metrics.RegisterCache(
		func() float64 {
			if s := cache.Load(); s != nil {
				return float64(s.Version)
			}
			return 0
		},
		func() float64 {
			if s := cache.Load(); s != nil {
				return time.Since(s.BuiltAt).Seconds()
			}
			return 0
		},
	)

	// The stream hub. Its LISTEN connection is its own, outside the pool:
	// a copy of the pool's connection settings opens it. WithClock only
	// moves the data's "now"; the hub's timers always use the real clock,
	// so a test with a fake clock still gets refreshes and reconnects.
	hub := stream.New(stream.Config{
		MaxClients: o.maxClients,
		Refresh:    o.refresh,
		Metrics:    o.metrics,
		Log:        log,
	}, stream.PGReader{DB: pool, Clock: o.clock}, stream.PGListener{
		Connect: func(ctx context.Context) (*pgx.Conn, error) {
			return pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
		},
	})

	handler := httpapi.NewHandler(pool, httpapi.Services{
		Countries:   countries.NewService(q),
		Airports:    airports.NewService(q),
		Airlines:    airlines.NewService(q),
		Connections: connections.NewService(q, engine, o.metrics.ConnectionsSearch),
		Stats:       stats.NewService(stats.NewQuerier(q), statsSnapshot),
		Live:        live.NewService(q, o.clock),
		Stream:      hub,
	}, log,
		httpapi.WithMetrics(o.metrics),
		httpapi.WithReadiness(func(ctx context.Context) error {
			select {
			case <-cache.Ready():
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}),
		httpapi.WithETag(func() (string, bool) {
			s := cache.Load()
			if s == nil {
				return "", false
			}
			return httpcache.ETag(s.Version, o.buildID), true
		}),
	)
	return &App{handler: handler, cache: cache, hub: hub}, nil
}

// Handler is the API's http.Handler.
func (a *App) Handler() http.Handler { return a.handler }

// Cache is the data snapshot cache.
func (a *App) Cache() *datacache.Cache { return a.cache }

// Hub is the live stream hub.
func (a *App) Hub() *stream.Hub { return a.hub }

// Start starts the live stream hub (it builds its first picture before
// returning, then runs until ctx ends or Close), then builds the first data
// snapshot (a failure is logged and retried on the next tick) and
// refreshes it every interval in a background goroutine until ctx is
// cancelled. The hub goes first: /readyz turns 200 with the data snapshot,
// and by then the stream already has its picture.
func (a *App) Start(ctx context.Context, log *slog.Logger, interval time.Duration) {
	a.hub.Start(ctx)
	if err := a.cache.Refresh(ctx); err != nil {
		log.ErrorContext(ctx, "first data snapshot failed; retrying", "err", err)
	}
	go a.cache.Run(ctx, interval)
}

// Close stops the live stream hub, which ends every open /live/stream
// response. Register it with http.Server.RegisterOnShutdown: Shutdown
// waits for running requests, and a stream would otherwise never end.
func (a *App) Close() { a.hub.Close() }

// NewHandler returns the API handler with the first data snapshot already
// built and no background refresh. The live stream hub is not started:
// /live/stream and /live/snapshot answer 503 (use New and Start for them).
// It is meant for tests.
func NewHandler(pool *pgxpool.Pool, log *slog.Logger, opts ...Option) http.Handler {
	a, err := New(pool, log, opts...)
	if err != nil {
		panic(err) // only reachable with a bad option in a test
	}
	if err := a.cache.Refresh(context.Background()); err != nil {
		log.Error("first data snapshot failed", "err", err)
	}
	return a.handler
}

// source builds snapshots from the database.
type source struct {
	pool  *pgxpool.Pool
	stats bool // build the stats results
	graph bool // build the connections graph
}

func (s *source) Version(ctx context.Context) (int64, error) {
	return store.New(s.pool).GetDataVersion(ctx)
}

// Build reads everything inside one REPEATABLE READ, read-only
// transaction: all its queries see the same moment of the database, so the
// version and the data in a snapshot always belong together, even if an
// import commits halfway through the build.
func (s *source) Build(ctx context.Context) (*datacache.Snapshot, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	// Rollback after a read-only transaction just ends it; nothing to undo.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	q := store.New(tx)
	snap := &datacache.Snapshot{}
	if snap.Version, err = q.GetDataVersion(ctx); err != nil {
		return nil, fmt.Errorf("data version: %w", err)
	}
	if s.stats {
		if snap.Stats, err = stats.Build(ctx, stats.NewQuerier(q)); err != nil {
			return nil, err
		}
	}
	if s.graph {
		if snap.Graph, err = connections.BuildGraph(ctx, q); err != nil {
			return nil, err
		}
	}
	snap.BuiltAt = time.Now()
	return snap, nil
}
