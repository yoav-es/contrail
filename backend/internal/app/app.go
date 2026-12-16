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

// App is the assembled API.
type App struct {
	handler http.Handler
	cache   *datacache.Cache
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

	handler := httpapi.NewHandler(pool, httpapi.Services{
		Countries:   countries.NewService(q),
		Airports:    airports.NewService(q),
		Airlines:    airlines.NewService(q),
		Connections: connections.NewService(q, engine, o.metrics.ConnectionsSearch),
		Stats:       stats.NewService(stats.NewQuerier(q), statsSnapshot),
		Live:        live.NewService(q, o.clock),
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
	return &App{handler: handler, cache: cache}, nil
}

// Handler is the API's http.Handler.
func (a *App) Handler() http.Handler { return a.handler }

// Cache is the data snapshot cache.
func (a *App) Cache() *datacache.Cache { return a.cache }

// Start builds the first snapshot (a failure is logged and retried on the
// next tick), then refreshes it every interval in a background goroutine
// until ctx is cancelled. It returns after the first build attempt.
func (a *App) Start(ctx context.Context, log *slog.Logger, interval time.Duration) {
	if err := a.cache.Refresh(ctx); err != nil {
		log.ErrorContext(ctx, "first data snapshot failed; retrying", "err", err)
	}
	go a.cache.Run(ctx, interval)
}

// NewHandler returns the API handler with the first data snapshot already
// built and no background refresh. It is meant for tests.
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
