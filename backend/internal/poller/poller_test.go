package poller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// scripted is a PositionSource that returns prepared answers in turn.
type scripted struct {
	answers []func() (live.Snapshot, error)
	calls   int
}

func (s *scripted) Name() string { return "replay" }

func (s *scripted) Fetch(ctx context.Context, _ live.BBox) (live.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return live.Snapshot{}, err
	}
	a := s.answers[min(s.calls, len(s.answers)-1)]
	s.calls++
	return a()
}

func f(v float64) *float64 { return &v }

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func TestPollWrites(t *testing.T) {
	pool := testdb.Start(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFake(t0)
	if _, err := RunRetention(ctx, pool, t0, 48*time.Hour); err != nil {
		t.Fatal(err)
	}

	st := func(icao string, at time.Time, lat float64) live.State {
		return live.State{ICAO24: icao, Callsign: "ELY1", OriginCountry: "Israel", Lat: lat, Lon: 34,
			BaroAltitudeM: f(10000), VelocityMS: f(230), HeadingDeg: f(359.99999999), VerticalRateMS: f(0), ObservedAt: at}
	}
	t1 := t0.Add(30 * time.Second)
	src := &scripted{answers: []func() (live.Snapshot, error){
		func() (live.Snapshot, error) {
			return live.Snapshot{ObservedAt: t0, States: []live.State{
				st("aaaaaa", t0, 32), st("aaaaaa", t0, 32), // duplicate report
				st("bbbbbb", t0, 33),
				{ICAO24: "BAD123", Lat: 1, Lon: 1, ObservedAt: t0},  // invalid address
				{ICAO24: "cccccc", Lat: 95, Lon: 1, ObservedAt: t0}, // invalid latitude
				st("dddddd", t0.AddDate(0, 0, -5), 30),              // no partition for its day
				{ICAO24: "eeeeee", Lat: 1, Lon: 1},                  // no time: the snapshot's
			}}, nil
		},
		func() (live.Snapshot, error) {
			return live.Snapshot{ObservedAt: t1, States: []live.State{
				st("aaaaaa", t1, 32.5),
				st("bbbbbb", t0.Add(-time.Minute), 10), // older than what's stored: ignored
			}}, nil
		},
		func() (live.Snapshot, error) { return live.Snapshot{}, errors.New("upstream exploded") },
		func() (live.Snapshot, error) {
			return live.Snapshot{}, fmt.Errorf("x: %w", &live.RateLimitError{RetryAfter: 2 * time.Minute})
		},
		func() (live.Snapshot, error) { return live.Snapshot{ObservedAt: t1, States: nil}, nil },
	}}
	m := NewMetrics("replay")
	p := New(pool, Config{Source: src, BBox: live.World, Retention: 48 * time.Hour,
		Pacing:       Pacing{Interval: 30 * time.Second, MaxBackoff: 10 * time.Minute, CreditsPerPoll: 4},
		FetchTimeout: 5 * time.Second, Clock: clk, Metrics: m, Log: discard(), Jitter: func() float64 { return 0 }})

	// LISTEN on a separate connection: the notification arrives on commit.
	lc, err := pgx.Connect(ctx, pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lc.Close(ctx) }()
	if _, err := lc.Exec(ctx, "LISTEN positions"); err != nil {
		t.Fatal(err)
	}

	// Poll 1.
	r := p.Poll(ctx)
	if r.Status != StatusOK || r.Positions != 3 || r.Aircraft != 3 || r.Delay != 30*time.Second {
		t.Fatalf("poll 1: %+v", r)
	}
	nctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	n, err := lc.WaitForNotification(nctx)
	cancel()
	if err != nil || n.Channel != "positions" || n.Payload != fmt.Sprint(r.PollRunID) {
		t.Fatalf("notification %+v %v, want payload %d", n, err, r.PollRunID)
	}
	if got := count(t, pool, "SELECT aircraft_count FROM poll_runs WHERE id = $1", r.PollRunID); got != 3 {
		t.Fatalf("aircraft_count %d, want 3 (rows written)", got)
	}
	if got := count(t, pool, "SELECT count(*) FROM positions WHERE poll_run_id = $1", r.PollRunID); got != 3 {
		t.Fatalf("positions %d", got)
	}
	if got := count(t, pool, "SELECT count(*) FROM positions WHERE icao24 = 'eeeeee' AND observed_at = $1", t0); got != 1 {
		t.Fatal("state without time not stored at the snapshot time")
	}
	if got := count(t, pool, "SELECT count(*) FROM aircraft WHERE heading_deg = 0 AND icao24 = 'aaaaaa'"); got != 1 {
		t.Fatal("heading 359.99999999 not normalised to 0")
	}
	if v := testutil.ToFloat64(m.dropped.WithLabelValues(DropInvalid)); v != 2 {
		t.Fatalf("dropped invalid %v", v)
	}
	if v := testutil.ToFloat64(m.dropped.WithLabelValues(DropNoPartition)); v != 1 {
		t.Fatalf("dropped no_partition %v", v)
	}

	// Poll 2: aaaaaa moves forward, bbbbbb's older report is stored in
	// positions (history) but doesn't move the current state back.
	clk.Set(t1)
	r = p.Poll(ctx)
	if r.Status != StatusOK || r.Positions != 2 || r.Aircraft != 1 {
		t.Fatalf("poll 2: %+v", r)
	}
	var lat float64
	var first, last time.Time
	if err := pool.QueryRow(ctx, `SELECT ST_Y(location::geometry), first_seen, last_seen FROM aircraft WHERE icao24 = 'aaaaaa'`).
		Scan(&lat, &first, &last); err != nil {
		t.Fatal(err)
	}
	if lat != 32.5 || !first.Equal(t0) || !last.Equal(t1) {
		t.Fatalf("aaaaaa: lat %v first %v last %v", lat, first, last)
	}
	if err := pool.QueryRow(ctx, `SELECT ST_Y(location::geometry), last_seen FROM aircraft WHERE icao24 = 'bbbbbb'`).
		Scan(&lat, &last); err != nil {
		t.Fatal(err)
	}
	if lat != 33 || !last.Equal(t0) {
		t.Fatalf("bbbbbb moved back in time: lat %v last %v", lat, last)
	}

	// Poll 3: error; poll 4: rate limited with Retry-After.
	r = p.Poll(ctx)
	if r.Status != StatusError || r.Delay != 30*time.Second {
		t.Fatalf("poll 3: %+v", r)
	}
	r = p.Poll(ctx)
	if r.Status != StatusRateLimited || r.Delay != 2*time.Minute {
		t.Fatalf("poll 4: %+v", r)
	}
	var status, msg string
	var ac int
	if err := pool.QueryRow(ctx, `SELECT status, aircraft_count, error FROM poll_runs ORDER BY id DESC OFFSET 1 LIMIT 1`).
		Scan(&status, &ac, &msg); err != nil || status != "error" || ac != 0 || !strings.Contains(msg, "upstream exploded") {
		t.Fatalf("error row: %s %d %q %v", status, ac, msg, err)
	}
	if got := count(t, pool, "SELECT count(*) FROM poll_runs WHERE status = 'rate_limited' AND error IS NOT NULL"); got != 1 {
		t.Fatal("rate_limited row missing")
	}

	// Poll 5: success resets the backoff.
	r = p.Poll(ctx)
	if r.Status != StatusOK || r.Positions != 0 || r.Delay != 30*time.Second {
		t.Fatalf("poll 5: %+v", r)
	}
	if v := testutil.ToFloat64(m.polls.WithLabelValues("replay", "ok")); v != 3 {
		t.Fatalf("polls ok %v", v)
	}
	if v := testutil.ToFloat64(m.rows.WithLabelValues("positions")); v != 5 {
		t.Fatalf("rows positions %v", v)
	}
	// Replay reports no credits: the series must not exist.
	if n := testutil.CollectAndCount(m.credits); n != 0 {
		t.Fatalf("credits_remaining has %d series for a source without credits", n)
	}
}

// A failure while writing rolls the whole poll back: no positions, no
// aircraft, and the poll is recorded as an error.
func TestPollWriteFailureRollsBack(t *testing.T) {
	pool := testdb.Start(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	if _, err := RunRetention(ctx, pool, t0, 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	// Make the aircraft upsert fail after the positions insert.
	if _, err := pool.Exec(ctx, `ALTER TABLE aircraft ADD CONSTRAINT no_ely CHECK (callsign <> 'ELY1')`); err != nil {
		t.Fatal(err)
	}
	src := &scripted{answers: []func() (live.Snapshot, error){func() (live.Snapshot, error) {
		return live.Snapshot{ObservedAt: t0, States: []live.State{{ICAO24: "aaaaaa", Callsign: "ELY1", Lat: 1, Lon: 1, ObservedAt: t0}}}, nil
	}}}
	p := New(pool, Config{Source: src, BBox: live.World, Retention: 48 * time.Hour,
		Pacing: Pacing{Interval: 30 * time.Second, MaxBackoff: time.Minute}, FetchTimeout: time.Second,
		Clock: clock.NewFake(t0), Log: discard(), Jitter: func() float64 { return 0 }})
	r := p.Poll(ctx)
	if r.Status != StatusError || !strings.Contains(r.Err.Error(), "upsert aircraft") {
		t.Fatalf("%+v", r)
	}
	if count(t, pool, "SELECT count(*) FROM positions") != 0 || count(t, pool, "SELECT count(*) FROM aircraft") != 0 ||
		count(t, pool, "SELECT count(*) FROM poll_runs WHERE status = 'ok'") != 0 ||
		count(t, pool, "SELECT count(*) FROM poll_runs WHERE status = 'error'") != 1 {
		t.Fatal("partial write survived")
	}
}

func TestAdvisoryLock(t *testing.T) {
	pool := testdb.Start(t)
	ctx := context.Background()
	connect := func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, pool.Config().ConnString()) }

	m1, m2 := NewMetrics("replay"), NewMetrics("replay")
	l1, err := AcquireLock(ctx, connect, clock.Real{}, discard(), m1)
	if err != nil {
		t.Fatal(err)
	}
	if testutil.ToFloat64(m1.lockHeld) != 1 {
		t.Fatal("lock_held not 1")
	}
	if err := l1.Alive(ctx); err != nil {
		t.Fatal(err)
	}

	// A second poller waits, retrying every 10 s of its clock.
	logs := &syncLog{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	clk := clock.NewFake(time.Now())
	got := make(chan error, 1)
	var l2 *Lock
	go func() {
		var err error
		l2, err = AcquireLock(ctx, connect, clk, log, m2)
		got <- err
	}()
	waitFor(t, func() bool {
		return clk.Timers() == 1 && strings.Contains(logs.String(), "another poller holds the lock")
	})
	if testutil.ToFloat64(m2.lockHeld) != 0 {
		t.Fatal("waiting poller reports lock_held 1")
	}
	clk.Advance(LockRetry) // retry: still held
	waitFor(t, func() bool {
		return clk.Timers() == 1 && strings.Count(logs.String(), "another poller holds the lock") == 2
	})

	l1.Release()
	clk.Advance(LockRetry)
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("second poller never got the lock")
	}
	if testutil.ToFloat64(m2.lockHeld) != 1 || testutil.ToFloat64(m1.lockHeld) != 0 {
		t.Fatal("lock_held gauges")
	}
	l2.Release()

	// Cancelling while waiting returns the context error.
	l3, err := AcquireLock(ctx, connect, clock.Real{}, discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l3.Release()
	cctx, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	if _, err := AcquireLock(cctx, connect, clock.Real{}, discard(), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait: %v", err)
	}
}

// syncLog is a log buffer safe to write from one goroutine and read from
// another.
type syncLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncLog) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncLog) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in 10 s")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
