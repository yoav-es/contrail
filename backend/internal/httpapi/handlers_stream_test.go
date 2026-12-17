package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/yoav-es/contrail/backend/internal/live/stream"
	"github.com/yoav-es/contrail/backend/internal/metrics"
	"github.com/yoav-es/contrail/backend/internal/model"
)

// pictureReader serves whatever picture the test set last.
type pictureReader struct {
	mu  sync.Mutex
	pic *stream.Picture
}

func (r *pictureReader) set(t *testing.T, poll int64, items ...model.LiveAircraft) {
	t.Helper()
	src := "replay"
	if items == nil {
		items = []model.LiveAircraft{}
	}
	p, err := stream.NewPicture(model.LiveSnapshot{PollID: &poll, AsOf: time.Unix(1_800_000_000, 0).UTC(),
		Source: &src, Simulated: true, Items: items}, model.LiveStatus{State: "live", Source: &src, Simulated: true})
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.pic = p
	r.mu.Unlock()
}

func (r *pictureReader) Read(context.Context) (*stream.Picture, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pic, nil
}

// chanListener's one connection delivers a notification per value sent.
type chanListener struct{ c chan struct{} }

func (l chanListener) Listen(context.Context) (stream.Conn, error) { return l, nil }
func (l chanListener) Close(context.Context) error                 { return nil }
func (l chanListener) Wait(ctx context.Context) (string, error) {
	select {
	case <-l.c:
		return "1", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

type streamRig struct {
	srv    *httptest.Server
	hub    *stream.Hub
	reader *pictureReader
	notify chan struct{}
	m      *metrics.Metrics
}

func newStreamRig(t *testing.T, maxClients int) streamRig {
	t.Helper()
	r := streamRig{reader: &pictureReader{}, notify: make(chan struct{}), m: metrics.New()}
	r.reader.set(t, 1, ac("aaaaaa", 32, 34, 5), ac("bbbbbb", 51, 0, 700))
	r.hub = stream.New(stream.Config{MaxClients: maxClients, Metrics: r.m}, r.reader, chanListener{r.notify})
	r.hub.Start(context.Background())
	h := NewHandler(fakePinger{}, Services{Stream: r.hub}, discard(), WithMetrics(r.m),
		WithETag(func() (string, bool) { return `"d1-x"`, true }))
	r.srv = httptest.NewServer(h)
	r.srv.Config.RegisterOnShutdown(r.hub.Close)
	t.Cleanup(func() { r.hub.Close(); r.srv.Close() })
	return r
}

// poll makes the hub refresh with a new picture.
func (r streamRig) poll(t *testing.T, id int64, items ...model.LiveAircraft) {
	t.Helper()
	r.reader.set(t, id, items...)
	r.notify <- struct{}{}
}

func ac(icao string, lat, lon float64, age int64) model.LiveAircraft {
	return model.LiveAircraft{ICAO24: icao, Source: "replay", Location: model.Location{Lat: lat, Lon: lon}, AgeS: age}
}

type event struct {
	id, name, data, comment string
	retry                   string
}

// sseClient reads events from one stream response.
type sseClient struct {
	resp   *http.Response
	events chan event
}

func openStream(t *testing.T, r streamRig, query string) *sseClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, r.srv.URL+"/api/v1/live/stream"+query, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	c := &sseClient{resp: resp, events: make(chan event, 64)}
	go func() {
		defer close(c.events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(nil, 1<<20)
		var e event
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				c.events <- e
				e = event{}
			case strings.HasPrefix(line, ": "):
				e.comment = strings.TrimPrefix(line, ": ")
			case strings.HasPrefix(line, "retry: "):
				e.retry = strings.TrimPrefix(line, "retry: ")
			case strings.HasPrefix(line, "id: "):
				e.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				e.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				e.data = strings.TrimPrefix(line, "data: ")
			default:
				panic("unexpected SSE line " + line)
			}
		}
	}()
	return c
}

func (c *sseClient) next(t *testing.T) event {
	t.Helper()
	select {
	case e, ok := <-c.events:
		if !ok {
			t.Fatal("stream ended")
		}
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("no event within 3 s")
		return event{}
	}
}

// ended reports whether the stream finishes within 3 s.
func (c *sseClient) ended(t *testing.T) bool {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-c.events:
			if !ok {
				return true
			}
		case <-timeout:
			return false
		}
	}
}

func icaos(t *testing.T, data string) []string {
	t.Helper()
	var s model.LiveSnapshot
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, a := range s.Items {
		out = append(out, a.ICAO24)
	}
	return out
}

func TestStreamSequence(t *testing.T) {
	r := newStreamRig(t, 0)
	c := openStream(t, r, "")
	h := c.resp.Header
	if h.Get("Content-Type") != "text/event-stream" || h.Get("Cache-Control") != "no-store" ||
		h.Get("X-Accel-Buffering") != "no" || h.Get("ETag") != "" {
		t.Fatalf("headers %v", h)
	}

	if e := c.next(t); e.retry != "5000" {
		t.Fatalf("first frame %+v", e)
	}
	if e := c.next(t); e.name != "status" || !strings.Contains(e.data, `"state":"live"`) || e.id != "" {
		t.Fatalf("second frame %+v", e)
	}
	e := c.next(t)
	if e.name != "snapshot" || e.id != "1" || !strings.Contains(e.data, `"poll_id":1`) {
		t.Fatalf("third frame %+v", e)
	}
	// Default max_age_s is 600: bbbbbb (700 s old) is left out.
	if got := icaos(t, e.data); len(got) != 1 || got[0] != "aaaaaa" {
		t.Fatalf("default filter: %v", got)
	}

	// A new poll: status then snapshot.
	r.poll(t, 2, ac("cccccc", 1, 1, 0))
	if e := c.next(t); e.name != "status" {
		t.Fatalf("after poll: %+v", e)
	}
	if e := c.next(t); e.name != "snapshot" || e.id != "2" || icaos(t, e.data)[0] != "cccccc" {
		t.Fatalf("after poll: %+v", e)
	}
	// A refresh with the same poll id (as a timer refresh): status only.
	r.poll(t, 2, ac("cccccc", 1, 1, 0))
	if e := c.next(t); e.name != "status" {
		t.Fatalf("same poll: %+v", e)
	}
	r.poll(t, 3)
	if e := c.next(t); e.name != "status" {
		t.Fatalf("same poll sent %+v, want status only", e)
	}
	if e := c.next(t); e.name != "snapshot" || e.id != "3" {
		t.Fatalf("poll 3: %+v", e)
	}
}

func TestStreamFilters(t *testing.T) {
	r := newStreamRig(t, 0)
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"?max_age_s=900", []string{"aaaaaa", "bbbbbb"}},
		{"?bbox=-25,40,65,72&max_age_s=900", []string{"bbbbbb"}},
		{"?bbox=30,30,40,40", []string{"aaaaaa"}},
		{"?bbox=100,0,110,10", []string{}},
		// The area: bbbbbb is ~3,483 km from aaaaaa and ~56 km from London; the default radius is 1,000 km.
		{"?lat=51.5&lon=-0.1&max_age_s=900", []string{"bbbbbb"}},
		{"?lat=32&lon=34&radius_km=3400&max_age_s=900", []string{"aaaaaa"}},
		{"?lat=32&lon=34&radius_km=3600&max_age_s=900", []string{"aaaaaa", "bbbbbb"}},
	} {
		c := openStream(t, r, tc.query)
		c.next(t)
		c.next(t)
		e := c.next(t)
		if got := icaos(t, e.data); strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: %v, want %v", tc.query, got, tc.want)
		}
		// /live/snapshot with the same filter is the same document.
		resp, err := http.Get(r.srv.URL + "/api/v1/live/snapshot" + tc.query)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || strings.TrimSpace(string(body)) != e.data ||
			resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("ETag") != "" {
			t.Errorf("snapshot%s: %d %s\nstream: %s", tc.query, resp.StatusCode, body, e.data)
		}
	}
}

func TestStreamErrors(t *testing.T) {
	r := newStreamRig(t, 1)
	for _, q := range []string{
		"?bbox=1,2,3", "?bbox=", "?max_age_s=9", "?max_age_s=901", "?bbox=1;2;3;4",
		// The area (spec §2a).
		"?lat=32", "?lon=34", "?radius_km=500", "?lat=91&lon=0", "?lat=0&lon=181", "?lat=x&lon=0",
		"?lat=0&lon=0&radius_km=49", "?lat=0&lon=0&radius_km=5001", "?lat=0&lon=0&radius_km=1.5",
		"?lat=NaN&lon=0", "?bbox=-25,10,65,72&lat=32&lon=34",
	} {
		for _, path := range []string{"/api/v1/live/stream", "/api/v1/live/snapshot"} {
			resp, err := http.Get(r.srv.URL + path + q)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Content-Type") != "application/problem+json" ||
				resp.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("%s%s: %d %s", path, q, resp.StatusCode, resp.Header.Get("Content-Type"))
			}
		}
	}

	// The limit is 1: a second client gets 503 with Retry-After.
	c := openStream(t, r, "")
	c.next(t)
	resp, err := http.Get(r.srv.URL + "/api/v1/live/stream")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "10" ||
		resp.Header.Get("Content-Type") != "application/problem+json" {
		t.Fatalf("over the limit: %d %v", resp.StatusCode, resp.Header)
	}
}

func TestStreamNotRunning(t *testing.T) {
	hub := stream.New(stream.Config{}, &pictureReader{}, chanListener{})
	h := NewHandler(fakePinger{}, Services{Stream: hub}, discard())
	for _, p := range []string{"/api/v1/live/stream", "/api/v1/live/snapshot"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
}

// TestStreamDropCutsWrite: when the hub drops a client that has stopped
// reading, the handler stops at once, even in the middle of a write that
// would otherwise wait out writeTimeout (set to a minute here).
func TestStreamDropCutsWrite(t *testing.T) {
	old := writeTimeout
	writeTimeout = time.Minute
	t.Cleanup(func() { writeTimeout = old })

	m := metrics.New()
	reader := &pictureReader{}
	big := make([]model.LiveAircraft, 10000) // ~2.5 MB a snapshot: writes soon block
	for i := range big {
		big[i] = ac(fmt.Sprintf("%06x", i), float64(i%80), float64(i%170), 5)
	}
	reader.set(t, 1, big...)
	notify := make(chan struct{})
	hub := stream.New(stream.Config{MaxClients: 10, Metrics: m}, reader, chanListener{notify})
	hub.Start(context.Background())

	// The server reports each connection's state changes: StateClosed
	// means the handler returned and the server closed the connection.
	closed := make(chan struct{}, 4)
	srv := httptest.NewUnstartedServer(NewHandler(fakePinger{}, Services{Stream: hub}, discard(), WithMetrics(m)))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateClosed {
			closed <- struct{}{}
		}
	}
	srv.Config.RegisterOnShutdown(hub.Close)
	srv.Start()
	t.Cleanup(func() { hub.Close(); srv.Close() })

	// A raw client that sends the request and never reads.
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := fmt.Fprintf(conn, "GET /api/v1/live/stream HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}

	// New polls until the hub drops it; then the connection must close
	// well before the one-minute write deadline.
	deadline := time.After(30 * time.Second)
	for id := int64(2); ; id++ {
		reader.set(t, id, big...)
		select {
		case notify <- struct{}{}:
		case <-closed:
			return
		case <-deadline:
			t.Fatal("the dropped client's connection is still open after 30 s: the write wasn't cut")
		}
		select {
		case <-closed:
			return
		case <-time.After(100 * time.Millisecond):
		case <-deadline:
			t.Fatal("the dropped client's connection is still open after 30 s: the write wasn't cut")
		}
	}
}

func TestStreamPingDisconnectShutdown(t *testing.T) {
	old := pingInterval
	pingInterval = 50 * time.Millisecond
	t.Cleanup(func() { pingInterval = old })

	r := newStreamRig(t, 0)
	c := openStream(t, r, "")
	for range 3 {
		c.next(t)
	}
	if e := c.next(t); e.comment != "ping" {
		t.Fatalf("want a ping, got %+v", e)
	}

	// Disconnect: the gauge goes back down.
	gauge := func() float64 {
		families, _ := r.m.Registry().Gather()
		for _, f := range families {
			if f.GetName() == "contrail_live_stream_clients" {
				return f.GetMetric()[0].GetGauge().GetValue()
			}
		}
		return -1
	}
	if gauge() != 1 {
		t.Fatalf("gauge %v", gauge())
	}
	_ = c.resp.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for gauge() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("gauge stuck at %v after disconnect", gauge())
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Shutdown ends open streams quickly.
	c2 := openStream(t, r, "")
	c2.next(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	if err := r.srv.Config.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("shutdown: %v after %s", err, time.Since(start))
	}
	if !c2.ended(t) || time.Since(start) > 2*time.Second {
		t.Fatalf("stream still open after shutdown (%s)", time.Since(start))
	}
}

func TestStreamMetrics(t *testing.T) {
	r := newStreamRig(t, 0)
	c := openStream(t, r, "")
	for range 3 {
		c.next(t)
	}
	_ = c.resp.Body.Close()
	resp, err := http.Get(r.srv.URL + "/api/v1/live/snapshot")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	deadline := time.Now().Add(3 * time.Second)
	for {
		rec := httptest.NewRecorder()
		r.m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		body := rec.Body.String()
		ok := strings.Contains(body, `contrail_http_requests_total{code="200",method="GET",route="/api/v1/live/stream"} 1`) &&
			strings.Contains(body, `contrail_live_stream_events_total{event="snapshot"} 1`) &&
			strings.Contains(body, `contrail_live_stream_events_total{event="status"} 1`) &&
			strings.Contains(body, `contrail_live_stream_refresh_total{trigger="startup"} 1`) &&
			strings.Contains(body, `route="/api/v1/live/snapshot"`)
		if ok {
			if strings.Contains(body, `contrail_http_request_duration_seconds_count{method="GET",route="/api/v1/live/stream"}`) {
				t.Fatal("the stream is in the duration histogram")
			}
			if n := testutil.CollectAndCount(r.m.Registry(), "contrail_http_requests_in_flight"); n != 1 {
				t.Fatalf("in flight series %d", n)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("metrics missing:\n%s", body)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
