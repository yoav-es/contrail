// Package datacache keeps one immutable snapshot of derived data (stats
// results, the connections graph) per data version, and replaces it when
// an import changes the data (docs/specs/stats-cache.md).
package datacache

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yoav-es/contrail/backend/internal/connections"
	"github.com/yoav-es/contrail/backend/internal/stats"
)

// Snapshot is everything derived from one data version. It is never
// modified after it is published; a change means building a new one.
type Snapshot struct {
	Version int64
	BuiltAt time.Time
	Stats   *stats.Snapshot    // nil when the stats cache is off
	Graph   *connections.Graph // nil when the sql engine is used
}

// Source reads the data version and builds snapshots.
type Source interface {
	// Version returns the current data version (cheap; runs every tick).
	Version(ctx context.Context) (int64, error)
	// Build builds a complete snapshot of the current data.
	Build(ctx context.Context) (*Snapshot, error)
}

// Cache publishes the current snapshot.
//
// The snapshot sits behind an atomic.Pointer. Load is a single atomic read:
// no lock, so the many request goroutines never wait for each other or for
// a rebuild. A rebuild prepares a whole new Snapshot off to the side and
// then publishes it with one atomic Store. A reader therefore sees either
// the old snapshot or the new one, never a half-built mix.
type Cache struct {
	src       Source
	log       *slog.Logger
	onRebuild func(err error, d time.Duration) // metric hook; may be nil

	current   atomic.Pointer[Snapshot]
	ready     chan struct{} // closed when the first snapshot is published
	readyOnce sync.Once
}

// New returns an empty cache. Call Refresh (or Run) to fill it.
// onRebuild, if not nil, is called after every build attempt.
func New(src Source, log *slog.Logger, onRebuild func(err error, d time.Duration)) *Cache {
	return &Cache{src: src, log: log, onRebuild: onRebuild, ready: make(chan struct{})}
}

// Load returns the current snapshot, or nil before the first one.
func (c *Cache) Load() *Snapshot { return c.current.Load() }

// Ready returns a channel that is closed once the first snapshot exists.
// A closed channel never blocks a receive, so `<-c.Ready()` in a select is
// the idiomatic "wait until ready, or give up when ctx is done".
func (c *Cache) Ready() <-chan struct{} { return c.ready }

// Refresh builds and publishes a new snapshot if there is none yet or the
// data version changed. On failure the old snapshot stays in place.
func (c *Cache) Refresh(ctx context.Context) error {
	old := c.Load()
	if old != nil {
		v, err := c.src.Version(ctx)
		if err != nil {
			return fmt.Errorf("data version: %w", err)
		}
		if v == old.Version {
			return nil // nothing changed
		}
	}

	start := time.Now()
	snap, err := c.src.Build(ctx)
	if c.onRebuild != nil {
		c.onRebuild(err, time.Since(start))
	}
	if err != nil {
		return fmt.Errorf("build snapshot: %w", err)
	}
	c.current.Store(snap)
	c.readyOnce.Do(func() { close(c.ready) })
	c.log.InfoContext(ctx, "data snapshot published",
		"version", snap.Version, "took_ms", time.Since(start).Milliseconds())
	return nil
}

// Run refreshes every interval until ctx is cancelled. It is meant to run
// in its own goroutine: `go cache.Run(ctx, 30*time.Second)`.
//
// Stopping works through the context: when main cancels ctx (on SIGTERM),
// ctx.Done() is closed, the select below picks that case, and Run returns.
// Without that case the goroutine would leak, ticking forever.
func (c *Cache) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.Refresh(ctx); err != nil && ctx.Err() == nil {
				// Keep serving the old snapshot; try again next tick.
				c.log.ErrorContext(ctx, "data snapshot refresh failed", "err", err)
			}
		}
	}
}
