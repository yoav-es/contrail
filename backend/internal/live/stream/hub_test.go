package stream

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/metrics"
	"github.com/yoav-es/contrail/backend/internal/model"
)

var t0 = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

// fakeReader returns a picture whose poll id is the number of reads so
// far. With gate set, each read waits for a value on it.
type fakeReader struct {
	reads atomic.Int64
	gate  chan struct{}
	fail  atomic.Bool
}

func (f *fakeReader) Read(ctx context.Context) (*Picture, error) {
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	n := f.reads.Add(1)
	if f.fail.Load() {
		return nil, errors.New("database down")
	}
	src := "replay"
	return NewPicture(model.LiveSnapshot{PollID: &n, AsOf: t0, Source: &src, Simulated: true, Items: []model.LiveAircraft{}},
		model.LiveStatus{State: "live", Source: &src, Simulated: true})
}

// fakeListener hands out fakeConns; failing makes Listen fail.
type fakeListener struct {
	mu      sync.Mutex
	conns   []*fakeConn
	failing bool
	listens int
}

func (l *fakeListener) Listen(context.Context) (Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.listens++
	if l.failing {
		return nil, errors.New("connection refused")
	}
	c := &fakeConn{events: make(chan error, 16)}
	l.conns = append(l.conns, c)
	return c, nil
}

// current is the newest connection.
func (l *fakeListener) current() *fakeConn {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.conns) == 0 {
		return nil
	}
	return l.conns[len(l.conns)-1]
}

func (l *fakeListener) setFailing(v bool) { l.mu.Lock(); l.failing = v; l.mu.Unlock() }

func (l *fakeListener) count() (conns, listens int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.conns), l.listens
}

// fakeConn delivers a notification for each nil sent on events, and fails
// on an error.
type fakeConn struct {
	events chan error
	closed atomic.Bool
}

func (c *fakeConn) Wait(ctx context.Context) (string, error) {
	select {
	case err := <-c.events:
		if err != nil {
			return "", err
		}
		return "1", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *fakeConn) Close(context.Context) error { c.closed.Store(true); return nil }

func (c *fakeConn) notify() { c.events <- nil }

// eventually polls cond for up to 2 s.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// metric reads one counter or gauge value from the registry.
func metric(t *testing.T, m *metrics.Metrics, name string, labels ...string) float64 {
	t.Helper()
	families, err := m.Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
	next:
		for _, mm := range f.GetMetric() {
			for i := 0; i+1 < len(labels); i += 2 {
				found := false
				for _, lp := range mm.GetLabel() {
					if lp.GetName() == labels[i] && lp.GetValue() == labels[i+1] {
						found = true
					}
				}
				if !found {
					continue next
				}
			}
			if c := mm.GetCounter(); c != nil {
				return c.GetValue()
			}
			return mm.GetGauge().GetValue()
		}
	}
	t.Fatalf("metric %s%v not found", name, labels)
	return 0
}

type rig struct {
	hub      *Hub
	reader   *fakeReader
	listener *fakeListener
	clock    *clock.Fake
	m        *metrics.Metrics
}

func newRig(t *testing.T, cfg Config, reader *fakeReader, listener *fakeListener) rig {
	t.Helper()
	if reader == nil {
		reader = &fakeReader{}
	}
	if listener == nil {
		listener = &fakeListener{}
	}
	r := rig{reader: reader, listener: listener, clock: clock.NewFake(t0), m: metrics.New()}
	cfg.Clock, cfg.Metrics = r.clock, r.m
	r.hub = New(cfg, reader, listener)
	r.hub.Start(context.Background())
	t.Cleanup(r.hub.Close)
	return r
}

func subscribe(t *testing.T, h *Hub) (*Subscription, *Picture) {
	t.Helper()
	s, p, err := h.Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

func recv(t *testing.T, s *Subscription) *Picture {
	t.Helper()
	select {
	case p, ok := <-s.C():
		if !ok {
			t.Fatal("subscription closed")
		}
		return p
	case <-time.After(5 * time.Second):
		t.Fatal("no picture within 5 s")
		return nil
	}
}

func TestStartupAndBroadcast(t *testing.T) {
	r := newRig(t, Config{}, nil, nil)
	if p := r.hub.Picture(); p == nil || *p.PollID() != 1 {
		t.Fatalf("startup picture %+v", p)
	}
	a, pa := subscribe(t, r.hub)
	b, _ := subscribe(t, r.hub)
	if *pa.PollID() != 1 {
		t.Fatalf("first picture poll %d", *pa.PollID())
	}
	if got := metric(t, r.m, "contrail_live_stream_clients"); got != 2 {
		t.Fatalf("clients gauge %v", got)
	}

	r.listener.current().notify()
	if *recv(t, a).PollID() != 2 || *recv(t, b).PollID() != 2 || *r.hub.Picture().PollID() != 2 {
		t.Fatal("broadcast did not deliver poll 2")
	}
	if metric(t, r.m, "contrail_live_stream_refresh_total", "trigger", "startup") != 1 ||
		metric(t, r.m, "contrail_live_stream_refresh_total", "trigger", "notify") != 1 {
		t.Fatal("refresh counters")
	}

	a.Close()
	a.Close() // twice is fine
	eventually(t, "gauge 1", func() bool { return metric(t, r.m, "contrail_live_stream_clients") == 1 })
}

func TestSlowSubscriberIsDropped(t *testing.T) {
	r := newRig(t, Config{}, nil, nil)
	slow, _ := subscribe(t, r.hub)
	fast, _ := subscribe(t, r.hub)
	conn := r.listener.current()
	for i := range subscriberBuffer + 1 {
		conn.notify()
		if got := *recv(t, fast).PollID(); got != int64(i+2) {
			t.Fatalf("fast got poll %d", got)
		}
	}
	// slow never read: 4 pictures are buffered, then its channel closes.
	for range subscriberBuffer {
		recv(t, slow)
	}
	if _, ok := <-slow.C(); ok {
		t.Fatal("slow subscriber not dropped")
	}
	slow.Close() // after a drop: no panic, no effect
	if metric(t, r.m, "contrail_live_stream_dropped_total") != 1 {
		t.Fatal("dropped counter")
	}
	eventually(t, "gauge 1", func() bool { return metric(t, r.m, "contrail_live_stream_clients") == 1 })
	// A fresh subscription works.
	again, p := subscribe(t, r.hub)
	if *p.PollID() != 6 {
		t.Fatalf("fresh subscribe poll %d", *p.PollID())
	}
	conn.notify()
	recv(t, again)
}

func TestRefreshesCoalesce(t *testing.T) {
	reader := &fakeReader{gate: make(chan struct{})}
	go func() { reader.gate <- struct{}{} }() // let the startup read through
	r := newRig(t, Config{}, reader, nil)
	s, _ := subscribe(t, r.hub)
	conn := r.listener.current()

	conn.notify() // starts a refresh, which waits at the gate
	eventually(t, "refresh started", func() bool {
		return metric(t, r.m, "contrail_live_stream_refresh_total", "trigger", "notify") == 1
	})
	for range 5 { // a burst during the refresh
		conn.notify()
	}
	reader.gate <- struct{}{} // first refresh finishes
	if *recv(t, s).PollID() != 2 {
		t.Fatal("first refresh")
	}
	reader.gate <- struct{}{} // the one extra refresh
	if *recv(t, s).PollID() != 3 {
		t.Fatal("coalesced refresh")
	}
	// No third: at most one notification can still be waiting in the
	// channel (the burst may straddle the hub's read of it), so allow it.
	select {
	case reader.gate <- struct{}{}:
		recv(t, s)
	case <-time.After(50 * time.Millisecond):
	}
	select {
	case reader.gate <- struct{}{}:
		t.Fatal("more than one extra refresh after a burst")
	case <-time.After(100 * time.Millisecond):
	}
	if n := reader.reads.Load(); n > 4 {
		t.Fatalf("%d reads for one burst", n)
	}
}

func TestMaxClients(t *testing.T) {
	r := newRig(t, Config{MaxClients: 2}, nil, nil)
	a, _ := subscribe(t, r.hub)
	subscribe(t, r.hub)
	if _, _, err := r.hub.Subscribe(context.Background()); !errors.Is(err, ErrFull) {
		t.Fatalf("third: %v", err)
	}
	a.Close()
	eventually(t, "a slot", func() bool {
		s, _, err := r.hub.Subscribe(context.Background())
		if err == nil {
			s.Close()
		}
		return err == nil
	})
}

func TestClose(t *testing.T) {
	r := newRig(t, Config{}, nil, nil)
	s, _ := subscribe(t, r.hub)
	done := make(chan struct{})
	go func() { r.hub.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close hung")
	}
	if _, ok := <-s.C(); ok {
		t.Fatal("subscription still open after Close")
	}
	s.Close() // after the hub ended: returns at once
	r.hub.Close()
	if _, _, err := r.hub.Subscribe(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("subscribe after Close: %v", err)
	}
	if !r.listener.current().closed.Load() {
		t.Fatal("LISTEN connection not closed")
	}
	if got := metric(t, r.m, "contrail_live_stream_clients"); got != 0 {
		t.Fatalf("clients gauge %v", got)
	}

	// A hub that never started: Subscribe fails, Close is a no-op.
	h := New(Config{}, &fakeReader{}, &fakeListener{})
	if _, _, err := h.Subscribe(context.Background()); !errors.Is(err, ErrClosed) || h.Picture() != nil {
		t.Fatalf("unstarted: %v", err)
	}
	h.Close()
}

func TestTimerRefresh(t *testing.T) {
	r := newRig(t, Config{Refresh: 5 * time.Second}, nil, nil)
	s, _ := subscribe(t, r.hub)
	eventually(t, "timer armed", func() bool { return r.clock.Timers() == 1 })
	r.clock.Advance(5 * time.Second)
	if *recv(t, s).PollID() != 2 {
		t.Fatal("timer refresh")
	}
	if metric(t, r.m, "contrail_live_stream_refresh_total", "trigger", "timer") != 1 {
		t.Fatal("timer counter")
	}
	// A notification resets the timer: 4 s later, no timer refresh.
	eventually(t, "timer re-armed", func() bool { return r.clock.Timers() == 1 })
	r.listener.current().notify()
	recv(t, s)
	r.clock.Advance(4 * time.Second)
	select {
	case p := <-s.C():
		t.Fatalf("unexpected refresh, poll %d", *p.PollID())
	case <-time.After(50 * time.Millisecond):
	}
}

func TestReconnect(t *testing.T) {
	r := newRig(t, Config{}, nil, nil)
	s, _ := subscribe(t, r.hub)
	first := r.listener.current()
	r.listener.setFailing(true)
	first.events <- errors.New("terminating connection due to administrator command")
	eventually(t, "old conn closed", first.closed.Load)

	// Backoff 1 s, 2 s, 4 s: three failed attempts, then success.
	for _, d := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		eventually(t, "backoff timer", func() bool { return r.clock.Timers() == 2 }) // refresh + backoff
		_, before := r.listener.count()
		if d == 4*time.Second {
			r.listener.setFailing(false)
		}
		r.clock.Advance(d - time.Millisecond)
		time.Sleep(20 * time.Millisecond)
		if _, n := r.listener.count(); n != before {
			t.Fatalf("retried before %s", d)
		}
		r.clock.Advance(time.Millisecond)
		eventually(t, "retry", func() bool { _, n := r.listener.count(); return n == before+1 })
	}

	// Reconnected: a refresh follows, and notifications flow again.
	if *recv(t, s).PollID() != 2 {
		t.Fatal("refresh after reconnect")
	}
	if metric(t, r.m, "contrail_live_stream_listen_reconnects_total") != 1 ||
		metric(t, r.m, "contrail_live_stream_refresh_total", "trigger", "reconnect") != 1 {
		t.Fatal("reconnect counters")
	}
	r.listener.current().notify()
	if *recv(t, s).PollID() != 3 {
		t.Fatal("notification after reconnect")
	}
}

func TestStartupFailures(t *testing.T) {
	reader := &fakeReader{}
	reader.fail.Store(true)
	listener := &fakeListener{failing: true}
	r := newRig(t, Config{}, reader, listener)
	p := r.hub.Picture()
	if p.PollID() != nil || p.Status().State != "no_data" || len(p.Snapshot(Filter{BBox: live.World, MaxAgeS: 900}).Items) != 0 {
		t.Fatalf("empty picture %+v", p)
	}
	s, _ := subscribe(t, r.hub)

	// The database comes back: the first successful LISTEN counts as a
	// reconnect and refreshes.
	reader.fail.Store(false)
	listener.setFailing(false)
	eventually(t, "backoff timer", func() bool { return r.clock.Timers() == 2 })
	r.clock.Advance(time.Second)
	if p := recv(t, s); p.PollID() == nil {
		t.Fatal("no picture after recovery")
	}
}

func TestPictureFilter(t *testing.T) {
	ac := func(icao string, lat, lon float64, age int64) model.LiveAircraft {
		return model.LiveAircraft{ICAO24: icao, Location: model.Location{Lat: lat, Lon: lon}, AgeS: age}
	}
	id := int64(7)
	p, err := NewPicture(model.LiveSnapshot{PollID: &id, AsOf: t0, Truncated: true, Items: []model.LiveAircraft{
		ac("aaaaaa", 32, 34, 10), ac("bbbbbb", 51, 0, 700), ac("cccccc", -33, 151, 0),
		ac("dddddd", -17, 179.5, 0), ac("eeeeee", -17, -179.5, 0), // either side of the antimeridian
	}}, model.LiveStatus{State: "live"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		f    Filter
		want []string
	}{
		{Filter{BBox: live.World, MaxAgeS: 900}, []string{"aaaaaa", "bbbbbb", "cccccc", "dddddd", "eeeeee"}},
		{Filter{BBox: live.World, MaxAgeS: 600}, []string{"aaaaaa", "cccccc", "dddddd", "eeeeee"}},
		{Filter{BBox: live.World, MaxAgeS: 10}, []string{"aaaaaa", "cccccc", "dddddd", "eeeeee"}},
		// Areas: (32,34) to (51,0) is ~3,483 km.
		{Filter{BBox: live.World, Area: Area{Lat: 32, Lon: 34, RadiusM: 100e3}, MaxAgeS: 900}, []string{"aaaaaa"}},
		{Filter{BBox: live.World, Area: Area{Lat: 32, Lon: 34, RadiusM: 3400e3}, MaxAgeS: 900}, []string{"aaaaaa"}},
		{Filter{BBox: live.World, Area: Area{Lat: 32, Lon: 34, RadiusM: 3600e3}, MaxAgeS: 900}, []string{"aaaaaa", "bbbbbb"}},
		{Filter{BBox: live.World, Area: Area{Lat: 32, Lon: 34, RadiusM: 3600e3}, MaxAgeS: 600}, []string{"aaaaaa"}},
		// A circle across the antimeridian holds both sides (~106 km apart).
		{Filter{BBox: live.World, Area: Area{Lat: -17, Lon: 180, RadiusM: 100e3}, MaxAgeS: 900}, []string{"dddddd", "eeeeee"}},
		{Filter{BBox: live.BBox{MinLon: -25, MinLat: 10, MaxLon: 65, MaxLat: 72}, MaxAgeS: 900}, []string{"aaaaaa", "bbbbbb"}},
		{Filter{BBox: live.BBox{MinLon: 34, MinLat: 32, MaxLon: 34, MaxLat: 32}, MaxAgeS: 10}, []string{"aaaaaa"}}, // edges included
	} {
		got := p.Snapshot(tc.f)
		var ids []string
		for _, a := range got.Items {
			ids = append(ids, a.ICAO24)
		}
		if len(ids) != len(tc.want) || !got.Truncated || *got.PollID != 7 {
			t.Errorf("%+v: %v", tc.f, ids)
			continue
		}
		for i := range ids {
			if ids[i] != tc.want[i] {
				t.Errorf("%+v: %v, want %v", tc.f, ids, tc.want)
			}
		}
	}
	a, _ := p.SnapshotJSON(Filter{BBox: live.World, MaxAgeS: 600})
	b, _ := p.SnapshotJSON(Filter{BBox: live.World, MaxAgeS: 600})
	if &a[0] != &b[0] {
		t.Error("same filter encoded twice")
	}
	if string(p.StatusJSON()) == "" {
		t.Error("status JSON")
	}
}
