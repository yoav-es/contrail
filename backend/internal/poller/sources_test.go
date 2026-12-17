package poller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/live/privacy"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// Tests for the M6 additions (docs/specs/live-sources.md §4, §5, §6, §8).

// costly is a scripted source with a credit cost.
type costly struct {
	scripted
	cost int
}

func (c *costly) Name() string                 { return "opensky" }
func (c *costly) CreditsPerPoll(live.BBox) int { return c.cost }

func TestCreditsPerPollResolution(t *testing.T) {
	plain := &scripted{}
	for _, tc := range []struct {
		configured int
		src        live.PositionSource
		want       int
	}{
		{0, plain, 1},            // no Coster: 1
		{0, &costly{cost: 4}, 4}, // automatic: the source's cost
		{2, &costly{cost: 4}, 2}, // LIVE_CREDITS_PER_POLL wins
		{0, &costly{cost: 0}, 1}, // a nonsense cost never divides by 0
		{7, plain, 7},
	} {
		p := New(nil, Config{Source: tc.src, Pacing: Pacing{Interval: time.Minute, CreditsPerPoll: tc.configured}})
		if got := p.CreditsPerPoll(); got != tc.want {
			t.Errorf("configured %d, %T: %d, want %d", tc.configured, tc.src, got, tc.want)
		}
	}
}

// memRecorder keeps what it is given, or fails.
type memRecorder struct {
	snaps []live.Snapshot
	err   error
}

func (r *memRecorder) Record(_ context.Context, s live.Snapshot) error {
	r.snaps = append(r.snaps, s)
	return r.err
}

func TestPollPrivacyAndRecording(t *testing.T) {
	pool := testdb.Start(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	if _, err := RunRetention(ctx, pool, t0, 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	st := func(icao string, flags live.PrivacyFlags) live.State {
		return live.State{ICAO24: icao, Lat: 32, Lon: 34, ObservedAt: t0, Privacy: flags}
	}
	snap := live.Snapshot{ObservedAt: t0, States: []live.State{
		st("aaaaaa", 0), st("bbbbbb", live.PrivacyPIA), st("cccccc", live.PrivacyLADD),
		st("dddddd", 0), st("BAD", 0), st("eeeeee", live.PrivacyPIA|live.PrivacyLADD),
	}}
	src := &costly{scripted: scripted{answers: []func() (live.Snapshot, error){func() (live.Snapshot, error) { return snap, nil }}}, cost: 4}
	rec := &memRecorder{}
	m := NewMetrics("opensky")
	p := New(pool, Config{Source: src, BBox: live.World, Retention: 48 * time.Hour,
		Pacing: Pacing{Interval: 30 * time.Second, MaxBackoff: time.Minute}, FetchTimeout: time.Second,
		Filter: &privacy.Filter{OptOut: map[string]bool{"dddddd": true}}, Recorder: rec,
		Clock: clock.NewFake(t0), Metrics: m, Log: discard(), Jitter: func() float64 { return 0 }})

	r := p.Poll(ctx)
	if r.Status != StatusOK || r.Positions != 1 {
		t.Fatalf("%+v", r)
	}
	// Only aaaaaa is stored: no positions, aircraft or recorded rows for the rest.
	if n := count(t, pool, "SELECT count(*) FROM positions WHERE icao24 <> 'aaaaaa'"); n != 0 {
		t.Fatalf("%d filtered positions stored", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM aircraft"); n != 1 {
		t.Fatalf("%d aircraft rows", n)
	}
	if n := count(t, pool, "SELECT aircraft_count FROM poll_runs WHERE id = $1", r.PollRunID); n != 1 {
		t.Fatalf("aircraft_count %d, want 1 (after the filter)", n)
	}
	if len(rec.snaps) != 1 || len(rec.snaps[0].States) != 1 || rec.snaps[0].States[0].ICAO24 != "aaaaaa" {
		t.Fatalf("recorded %+v", rec.snaps)
	}
	for reason, want := range map[string]float64{"pia": 2, "ladd": 1, "optout": 1} {
		if v := testutil.ToFloat64(m.privacy.WithLabelValues("opensky", reason)); v != want {
			t.Errorf("privacy_dropped %s = %v, want %v", reason, v, want)
		}
	}
	if v := testutil.ToFloat64(m.dropped.WithLabelValues(DropInvalid)); v != 1 {
		t.Errorf("invalid %v", v)
	}
	if v := testutil.ToFloat64(m.recordings.WithLabelValues("ok")); v != 1 {
		t.Errorf("recorded ok %v", v)
	}
	// The source's slice is not changed under it.
	if len(snap.States) != 6 || snap.States[1].ICAO24 != "bbbbbb" {
		t.Fatal("snapshot modified in place")
	}

	// A recording failure is counted and logged; the poll still succeeds.
	rec.err = errors.New("disk full")
	if r := p.Poll(ctx); r.Status != StatusOK {
		t.Fatalf("%+v", r)
	}
	if v := testutil.ToFloat64(m.recordings.WithLabelValues("error")); v != 1 {
		t.Errorf("recorded error %v", v)
	}
}

func TestMetricsM6(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(map[string]int{"/ok": 200, "/limited": 429}[r.URL.Path])
	}))
	defer srv.Close()
	m := NewMetrics("adsblol")
	c := &http.Client{Transport: m.Transport("adsblol", nil)}
	for _, path := range []string{"/ok", "/ok", "/limited"} {
		resp, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if _, err := c.Get("http://127.0.0.1:1/unreachable"); err == nil {
		t.Fatal("want a transport error")
	}
	for code, want := range map[string]float64{"200": 2, "429": 1, "error": 1} {
		if v := testutil.ToFloat64(m.upstream.WithLabelValues("adsblol", code)); v != want {
			t.Errorf("upstream %s = %v, want %v", code, v, want)
		}
	}

	// The list timestamp is absent until the first successful refresh.
	if n := testutil.CollectAndCount(m.listUpdated); n != 0 {
		t.Fatalf("list_updated has %d series before any refresh", n)
	}
	at := time.Unix(1797508800, 0)
	m.PrivacyListsUpdated(12, 34, at)
	if testutil.ToFloat64(m.listUpdated.WithLabelValues()) != float64(at.Unix()) ||
		testutil.ToFloat64(m.listSize.WithLabelValues("pia")) != 12 || testutil.ToFloat64(m.listSize.WithLabelValues("ladd")) != 34 {
		t.Fatal("list metrics not set")
	}

	// A nil *Metrics records nothing and returns the base transport.
	var none *Metrics
	if none.Transport("x", http.DefaultTransport) != http.DefaultTransport {
		t.Fatal("nil Metrics wrapped the transport")
	}
	none.PrivacyListsUpdated(1, 1, at)
}
