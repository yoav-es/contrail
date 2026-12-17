package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// The stream's operational behaviour (spec §1-2, §6, §8): the safety timer,
// back-pressure, shutdown, load, and the real poller end to end.

// TestLiveStreamTimer runs the hub with LIVE_STREAM_REFRESH=5s (the
// minimum). A timer refresh sends status only while poll_id is unchanged,
// and picks up a poll whose NOTIFY was missed.
func TestLiveStreamTimer(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ensurePartitions(t, pool)
	metricsAddr := freeAddr(t)
	a := newAPI(startAPIEnv(t, dsn, "METRICS_ADDR="+metricsAddr, "LIVE_STREAM_REFRESH=5s"))
	waitReady(t, a)

	s := openStream(t, a.base, "")
	s.connectSequence(t)
	id := stagePoll(t, pool, "replay", []stagedAC{{icao: "ba0001", lat: 1, lon: 1, alt: f64(1000), vel: f64(100), hdg: f64(1), age: 0}})
	s.waitSnapshot(t, 10*time.Second, id)

	t.Run("status_only_when_unchanged", func(t *testing.T) {
		t0 := metricSum(scrape(t, metricsAddr), "contrail_live_stream_refresh_total", map[string]string{"trigger": "timer"})
		// Two timer refreshes (5 s apart) with no new poll: status events,
		// no snapshot.
		for i := 0; i < 2; i++ {
			f, skipped, err := s.waitFor(12*time.Second, func(f sseFrame) bool { return f.event == "status" })
			if err != nil {
				t.Fatalf("timer refresh %d: no status within 12 s with LIVE_STREAM_REFRESH=5s: %v", i+1, err)
			}
			decodeStatus(t, f)
			for _, sk := range skipped {
				if sk.event == "snapshot" {
					t.Errorf("timer refresh with the same poll_id sent a snapshot (spec §1: status only): %s", sk)
				}
			}
		}
		waitMetric(t, metricsAddr, 5*time.Second, "contrail_live_stream_refresh_total", map[string]string{"trigger": "timer"},
			`refresh_total{trigger="timer"} to rise`, func(v float64) bool { return v >= t0+2 })
	})

	t.Run("covers_a_missed_notify", func(t *testing.T) {
		n0 := metricSum(scrape(t, metricsAddr), "contrail_live_stream_refresh_total", map[string]string{"trigger": "notify"})
		missed := stagePollOpts(t, pool, "replay", []stagedAC{{icao: "ba0002", lat: 2, lon: 2, alt: f64(2000), vel: f64(100), hdg: f64(2), age: 0}}, false)
		want := strconv.FormatInt(missed, 10)
		f, skipped, err := s.waitFor(15*time.Second, func(f sseFrame) bool { return f.event == "snapshot" && f.id == want })
		if err != nil {
			t.Fatalf("poll %d without NOTIFY not pushed within 15 s with LIVE_STREAM_REFRESH=5s (spec §1: the timer covers a missed NOTIFY): %v", missed, err)
		}
		// The refresh that sees the new poll sends status, then snapshot.
		var prev sseFrame
		for _, sk := range skipped {
			if !sk.comment {
				prev = sk
			}
		}
		if prev.event != "status" {
			t.Errorf("the snapshot of poll %d follows %s, want a status event (spec §2)", missed, prev)
		} else if st := decodeStatus(t, prev); st.Aircraft != 1 {
			t.Errorf("status before the snapshot: aircraft %d, want 1 (the new poll's count)", st.Aircraft)
		}
		snap := decodeSnapshot(t, f)
		if len(snapshotKeys(snap, "ba")) != 2 {
			t.Errorf("timer refresh snapshot: %v, want ba0001 and ba0002", snapshotKeys(snap, "ba"))
		}
		if n := metricSum(scrape(t, metricsAddr), "contrail_live_stream_refresh_total", map[string]string{"trigger": "notify"}); n != n0 {
			t.Errorf(`refresh_total{trigger="notify"} rose from %v to %v without a NOTIFY`, n0, n)
		}
	})
}

// TestLiveStreamSlowReader: a client that stops reading while large
// snapshots are pushed is dropped (spec §2 back-pressure); a reading client
// is not, and a fresh connect works. It also checks the 10,000 aircraft cap
// (spec §1).
func TestLiveStreamSlowReader(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ensurePartitions(t, pool)
	metricsAddr := freeAddr(t)
	a := newAPI(startAPIEnv(t, dsn, "METRICS_ADDR="+metricsAddr))
	waitReady(t, a)

	// 10,050 aircraft, ages 1 s .. ~503 s: the 50 oldest are beyond the cap.
	const n, capN = 10050, 10000
	fleet := testFleet(n, "c", func(i int) time.Duration { return time.Second + time.Duration(i)*50*time.Millisecond })
	id := stagePoll(t, pool, "replay", fleet)

	t.Run("cap_10000", func(t *testing.T) {
		var snap liveSnapshot
		pollUntil(t, 20*time.Second, "/live/snapshot at the big poll", func() bool {
			a.ok(t, "/live/snapshot", "/live/snapshot", &snap)
			return snap.PollID != nil && *snap.PollID == id
		}, func() string { return "poll_id " + pollIDString(snap.PollID) })
		if len(snap.Items) != capN || !snap.Truncated {
			t.Fatalf("%d aircraft: %d items, truncated %v; spec §1: at most 10,000, truncated set", n, len(snap.Items), snap.Truncated)
		}
		oldest := map[string]bool{}
		for _, f := range fleet[capN:] {
			oldest[f.icao] = true
		}
		for _, it := range snap.Items {
			if oldest[it.ICAO24] {
				t.Errorf("%s (one of the 50 oldest) kept; spec §1: nearest last_seen first", it.ICAO24)
				break
			}
		}
	})

	healthy := openStream(t, a.base, "")
	healthySnaps := healthy.drain()

	// The slow client: a raw connection that sends the request and never
	// reads. Its receive buffer is left at the default: a tiny one (it was
	// 4 KB) also shrinks the TCP window for the drain below, and on Linux
	// the megabytes the kernel already accepted then trickle out for over
	// a minute after the handler has returned, so the check would time
	// the kernel, not the handler.
	addr := strings.TrimPrefix(a.base, "http://")
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := fmt.Fprintf(conn, "GET /api/v1/live/stream HTTP/1.1\r\nHost: %s\r\nAccept: text/event-stream\r\n\r\n", addr); err != nil {
		t.Fatal(err)
	}
	waitMetric(t, metricsAddr, 10*time.Second, "contrail_live_stream_clients", nil, "2 clients (healthy + slow)", func(v float64) bool { return v == 2 })
	d0 := metricSum(scrape(t, metricsAddr), "contrail_live_stream_dropped_total", nil)

	// Push new polls (same 10,000 aircraft, a new poll_id each: a ~MB
	// snapshot per poll) until the slow client is dropped.
	deadline := time.Now().Add(90 * time.Second)
	polls := 0
	for metricSum(scrape(t, metricsAddr), "contrail_live_stream_dropped_total", nil) <= d0 {
		if time.Now().After(deadline) {
			t.Fatalf("slow client not dropped after %d polls in 90 s; spec §2: a send that would block drops the subscriber", polls)
		}
		stagePoll(t, pool, "replay", nil)
		polls++
		time.Sleep(300 * time.Millisecond)
	}
	t.Logf("slow client dropped after %d polls", polls)

	waitMetric(t, metricsAddr, 10*time.Second, "contrail_live_stream_clients", nil, "the dropped client leaves the gauge", func(v float64) bool { return v == 1 })
	if healthy.closed() {
		t.Errorf("the reading client was closed too: %v", healthy.endErr())
	}
	if healthySnaps.Load() < 2 {
		t.Errorf("the reading client got %d snapshots during %d polls", healthySnaps.Load(), polls)
	}

	t.Run("dropped_response_ends", func(t *testing.T) {
		// The handler returned: the connection closes, or the chunked body
		// ends with its terminating chunk.
		_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		buf := make([]byte, 1<<20)
		var tail []byte
		for {
			k, err := conn.Read(buf)
			tail = append(tail, buf[:k]...)
			if len(tail) > 16 {
				tail = tail[len(tail)-16:]
			}
			if strings.HasSuffix(string(tail), "\r\n0\r\n\r\n") {
				return
			}
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					t.Fatalf("the dropped client's response did not end within 20 s (spec §2: the handler returns)")
				}
				return // EOF or reset: the server closed it
			}
		}
	})

	t.Run("fresh_connect", func(t *testing.T) {
		s := openStream(t, a.base, "")
		_, snap := s.connectSequence(t)
		if len(snap.Items) != capN {
			t.Errorf("fresh connect: %d items, want %d", len(snap.Items), capN)
		}
	})
}

// apiProc is an api process the test controls (for the shutdown test).
type apiProc struct {
	base   string
	cmd    *exec.Cmd
	exited chan error
	out    *syncBuffer
}

// startAPIProc is startAPIEnv, returning the process.
func startAPIProc(t *testing.T, dsn string, env ...string) *apiProc {
	t.Helper()
	bin := requireBinary(t, "api")
	addr := freeAddr(t)
	p := &apiProc{base: "http://" + addr, exited: make(chan error, 1), out: &syncBuffer{}}
	p.cmd = exec.Command(bin)
	p.cmd.Env = append(os.Environ(), "DATABASE_URL="+dsn, "HTTP_ADDR="+addr, "LOG_LEVEL=warn", "METRICS_ADDR=")
	p.cmd.Env = append(p.cmd.Env, env...)
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.out
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("start api: %v", err)
	}
	go func() { p.exited <- p.cmd.Wait() }()
	t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		select {
		case err := <-p.exited:
			_ = err // killed on purpose (or already exited)
		case <-time.After(10 * time.Second):
		}
		if t.Failed() {
			t.Logf("api output:\n%s", p.out.String())
		}
	})
	a := newAPI(p.base)
	pollUntil(t, 30*time.Second, "api healthy", func() bool {
		select {
		case err := <-p.exited:
			p.exited <- err
			t.Fatalf("api exited: %v\n%s", err, p.out.String())
		default:
		}
		resp, err := a.client.Get(p.base + "/api/v1/healthz")
		if err != nil {
			return false
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode == 200
	}, func() string { return p.out.String() })
	return p
}

// TestLiveStreamShutdown: SIGTERM with streams open ends them and the
// process exits quickly (spec §2 shutdown). Windows has no SIGTERM, so it
// runs in CI (Linux) only.
func TestLiveStreamShutdown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs SIGTERM; Windows can only kill the process")
	}
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ensurePartitions(t, pool)
	stagePoll(t, pool, "replay", testFleet(20, "d", func(int) time.Duration { return time.Second }))
	p := startAPIProc(t, dsn)

	streams := make([]*sseStream, 3)
	for i := range streams {
		streams[i] = openStream(t, p.base, "")
		streams[i].connectSequence(t)
	}
	start := time.Now()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-p.exited:
		p.exited <- err
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("api exited %v after SIGTERM with 3 streams open; want within 5 s", took)
		}
		var ee *exec.ExitError
		if err != nil && errors.As(err, &ee) {
			t.Logf("api exit code %d after SIGTERM", ee.ExitCode())
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("api still running 8 s after SIGTERM with 3 streams open; spec §2: shutdown is not held up by streams")
	}
	for i, s := range streams {
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
			t.Errorf("stream %d still open after the api exited", i)
		}
	}
}

// TestLiveStreamStress: 300 concurrent clients all receive each new snapshot
// within 2 s, and the hub refreshes once per poll (spec §8).
func TestLiveStreamStress(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ensurePartitions(t, pool)
	metricsAddr := freeAddr(t)
	a := newAPI(startAPIEnv(t, dsn, "METRICS_ADDR="+metricsAddr, "LIVE_STREAM_MAX_CLIENTS=400"))
	waitReady(t, a)
	fleet := testFleet(200, "e", func(int) time.Duration { return time.Second })
	stagePoll(t, pool, "replay", fleet)

	const clients, polls = 300, 3
	streams := make([]*sseStream, clients)
	errs := make([]error, clients)
	// The test is about 300 clients connected at once, not 300 handshakes at
	// once: Windows caps the accept backlog near 200 and refuses the rest, so
	// dial at most 50 at a time.
	dials := make(chan struct{}, 50)
	var wg sync.WaitGroup
	for i := range streams {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			dials <- struct{}{}
			s, err := openStreamErr(a.base, "")
			<-dials
			if err != nil {
				errs[i] = err
				return
			}
			streams[i] = s
			_, _, errs[i] = s.waitFor(20*time.Second, func(f sseFrame) bool { return f.event == "snapshot" })
		}(i)
	}
	wg.Wait()
	t.Cleanup(func() {
		for _, s := range streams {
			if s != nil {
				s.close()
			}
		}
	})
	for i, err := range errs {
		if err != nil {
			t.Fatalf("client %d: connect: %v", i, err)
		}
	}
	waitMetric(t, metricsAddr, 10*time.Second, "contrail_live_stream_clients", nil, "300 clients", func(v float64) bool { return v == clients })

	samples := scrape(t, metricsAddr)
	notify0 := metricSum(samples, "contrail_live_stream_refresh_total", map[string]string{"trigger": "notify"})
	all0 := metricSum(samples, "contrail_live_stream_refresh_total", nil)

	for k := 0; k < polls; k++ {
		for i := range fleet {
			fleet[i].lon += 0.01
		}
		id := stagePoll(t, pool, "replay", fleet)
		committed := time.Now()
		late := make([]string, clients)
		for i, s := range streams {
			wg.Add(1)
			go func(i int, s *sseStream) {
				defer wg.Done()
				snap, err := s.waitSnapshotErr(time.Until(committed.Add(2*time.Second)), id)
				switch {
				case err != nil:
					late[i] = err.Error()
				case len(snap.Items) != len(fleet):
					late[i] = fmt.Sprintf("%d items, want %d", len(snap.Items), len(fleet))
				}
			}(i, s)
		}
		wg.Wait()
		bad := 0
		for i, msg := range late {
			if msg != "" {
				if bad < 5 {
					t.Errorf("poll %d, client %d: %s", k+1, i, msg)
				}
				bad++
			}
		}
		if bad > 0 {
			t.Fatalf("poll %d: %d of %d clients missed the snapshot within 2 s of commit", k+1, bad, clients)
		}
	}

	samples = scrape(t, metricsAddr)
	notify := metricSum(samples, "contrail_live_stream_refresh_total", map[string]string{"trigger": "notify"}) - notify0
	all := metricSum(samples, "contrail_live_stream_refresh_total", nil) - all0
	if notify != polls {
		t.Errorf(`refresh_total{trigger="notify"} rose by %v over %d polls with %d clients; spec §8: the hub reads the database once per poll`, notify, polls, clients)
	}
	if all > polls+1 {
		t.Errorf("refresh_total (all triggers) rose by %v over %d polls; want at most one extra (a timer refresh)", all, polls)
	}
}

// TestLiveStreamPoller runs the real poller (replay, 1 s interval, 50
// aircraft) and checks that its notifications drive the stream.
func TestLiveStreamPoller(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	a := newAPI(startAPIEnv(t, dsn))
	waitReady(t, a)
	s := openStream(t, a.base, "")
	s.connectSequence(t)
	startPoller(t, dsn, "LIVE_SIM_AIRCRAFT=50")

	var last int64
	for got := 0; got < 3; {
		f, _, err := s.waitFor(30*time.Second, func(f sseFrame) bool { return f.event == "snapshot" })
		if err != nil {
			t.Fatalf("snapshot %d from the poller: %v", got+1, err)
		}
		snap := decodeSnapshot(t, f)
		if snap.PollID == nil {
			t.Fatal("snapshot with poll_id null while the poller runs")
		}
		if *snap.PollID <= last {
			t.Errorf("poll_id %d after %d; snapshots follow the polls in order", *snap.PollID, last)
		}
		last = *snap.PollID
		var status string
		if err := pool.QueryRow(context.Background(), "SELECT status FROM poll_runs WHERE id = $1", last).Scan(&status); err != nil || status != "ok" {
			t.Errorf("poll_id %d: poll_runs status %q (%v), want an ok poll", last, status, err)
		}
		if snap.Source == nil || *snap.Source != "replay" || !snap.Simulated {
			t.Errorf("source %s simulated %v, want replay/true", str(snap.Source), snap.Simulated)
		}
		if len(snap.Items) == 0 || len(snap.Items) > 50 {
			t.Errorf("%d items from a 50-aircraft fleet", len(snap.Items))
		}
		for _, it := range snap.Items {
			if it.Source != "replay" {
				t.Errorf("%s: source %q", it.ICAO24, it.Source)
				break
			}
		}
		got++
	}
}
