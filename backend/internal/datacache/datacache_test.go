package datacache

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// fakeSource lets a test set the data version and make builds fail.
type fakeSource struct {
	mu      sync.Mutex
	version int64
	fail    bool
	builds  int
}

func (f *fakeSource) Version(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.version, nil
}

func (f *fakeSource) Build(context.Context) (*Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.builds++
	if f.fail {
		return nil, errors.New("database down")
	}
	return &Snapshot{Version: f.version, BuiltAt: time.Now()}, nil
}

func (f *fakeSource) set(version int64, fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.version, f.fail = version, fail
}

func newTestCache(src Source, results *[]error) *Cache {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(src, log, func(err error, _ time.Duration) { *results = append(*results, err) })
}

func TestRefresh(t *testing.T) {
	src := &fakeSource{version: 1}
	var results []error
	c := newTestCache(src, &results)

	select {
	case <-c.Ready():
		t.Fatal("ready before the first snapshot")
	default:
	}
	if c.Load() != nil {
		t.Fatal("snapshot before the first refresh")
	}

	if err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := c.Load()
	if first == nil || first.Version != 1 {
		t.Fatalf("first snapshot = %+v", first)
	}
	select {
	case <-c.Ready():
	default:
		t.Fatal("not ready after the first snapshot")
	}

	// Same version: no rebuild.
	if err := c.Refresh(context.Background()); err != nil || src.builds != 1 {
		t.Fatalf("unchanged version rebuilt (builds=%d, err=%v)", src.builds, err)
	}

	// New version, failing build: the old snapshot stays.
	src.set(2, true)
	if err := c.Refresh(context.Background()); err == nil {
		t.Fatal("expected the failed build to be reported")
	}
	if c.Load() != first {
		t.Fatal("a failed build replaced the snapshot")
	}

	// It recovers on the next attempt.
	src.set(2, false)
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.Load().Version != 2 {
		t.Fatalf("version %d after rebuild, want 2", c.Load().Version)
	}
	if len(results) != 3 || results[0] != nil || results[1] == nil || results[2] != nil {
		t.Errorf("onRebuild results = %v, want [ok error ok]", results)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	src := &fakeSource{version: 1}
	var results []error
	c := newTestCache(src, &results)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		c.Run(ctx, 5*time.Millisecond)
		close(done)
	}()

	// Run builds the first snapshot on its first tick.
	select {
	case <-c.Ready():
	case <-time.After(2 * time.Second):
		t.Fatal("Run never built a snapshot")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}
