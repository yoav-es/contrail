package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestLiveStream checks /live/stream and /live/snapshot against polls staged
// directly in the database, the way the poller writes them (spec §1-3, §8).
// No poller runs, so nothing changes unless a subtest stages a poll. The
// subtests run in order and share one API process; each checks only the
// aircraft it staged (by icao24 prefix).
func TestLiveStream(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ensurePartitions(t, pool)
	metricsAddr := freeAddr(t)
	a := newAPI(startAPIEnv(t, dsn, "METRICS_ADDR="+metricsAddr))
	waitReady(t, a)

	t.Run("startup_empty", func(t *testing.T) {
		s := openStream(t, a.base, "")
		st, snap := s.connectSequence(t)
		if st.State != "no_data" {
			t.Errorf("no polls yet: status state %q, want no_data", st.State)
		}
		if snap.PollID != nil || len(snap.Items) != 0 || snap.Truncated {
			t.Errorf("no data yet: poll_id %s, %d items, truncated %v; spec §1: the picture is empty and poll_id is null",
				pollIDString(snap.PollID), len(snap.Items), snap.Truncated)
		}
		raw := a.raw(t, "/live/snapshot", "/live/snapshot")
		if v, ok := raw["poll_id"]; !ok || v != nil {
			t.Errorf("/live/snapshot before any poll: poll_id %v (present %v), want null", v, ok)
		}
		if items, ok := raw["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("/live/snapshot before any poll: items %v, want []", raw["items"])
		}
		samples := scrape(t, metricsAddr)
		if v, ok := metric(samples, "contrail_live_stream_refresh_total", map[string]string{"trigger": "startup"}); !ok || v != 1 {
			t.Errorf(`contrail_live_stream_refresh_total{trigger="startup"} = %v (present %v), want 1 (spec §1: the first picture is built before serving)`, v, ok)
		}
	})

	t.Run("headers", func(t *testing.T) {
		for _, h := range [][]string{nil, {"If-None-Match", "*"}, {"If-None-Match", `"anything"`}} {
			s := openStream(t, a.base, "", h...)
			hd := s.header
			if cc := hd.Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control %q, want no-store (spec §2)", cc)
			}
			if xa := hd.Get("X-Accel-Buffering"); xa != "no" {
				t.Errorf("X-Accel-Buffering %q, want no (spec §2)", xa)
			}
			if et := hd.Get("ETag"); et != "" {
				t.Errorf("ETag %q; spec §2: no ETag", et)
			}
			// Go's client may consume the hop-by-hop Connection header; if
			// it is visible it must not say close.
			if c := hd.Get("Connection"); c != "" && !strings.EqualFold(c, "keep-alive") {
				t.Errorf("Connection %q, want keep-alive (spec §2)", c)
			}
			s.connectSequence(t)
			s.close()
		}
	})

	// One poll with aircraft for the following subtests.
	base := []stagedAC{{icao: "aa0001", callsign: "BASE1", lat: 32, lon: 34.8, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second}}
	p0 := stagePoll(t, pool, "replay", base)

	t.Run("connect_sequence", func(t *testing.T) {
		pollUntil(t, 10*time.Second, "/live/snapshot at the staged poll", func() bool {
			var snap liveSnapshot
			a.ok(t, "/live/snapshot", "/live/snapshot", &snap)
			return snap.PollID != nil && *snap.PollID >= p0
		}, func() string { return "poll_id never reached the staged poll" })

		s := openStream(t, a.base, "")
		st, snap := s.connectSequence(t)
		if snap.PollID == nil || *snap.PollID != p0 {
			t.Errorf("snapshot poll_id %s, want %d", pollIDString(snap.PollID), p0)
		}
		if snap.Source == nil || *snap.Source != "replay" || !snap.Simulated {
			t.Errorf("snapshot source %s simulated %v, want replay/true", str(snap.Source), snap.Simulated)
		}
		if st.State != "live" || st.Aircraft != 1 {
			t.Errorf("status after the staged poll: state %q aircraft %d, want live and 1", st.State, st.Aircraft)
		}
		if got := snapshotKeys(snap, "aa"); !equalStrings(got, []string{"aa0001/replay"}) {
			t.Errorf("snapshot items %v, want [aa0001/replay]", got)
		}
		for _, it := range snap.Items {
			if it.ICAO24 != "aa0001" {
				continue
			}
			want := int(snap.AsOf.Sub(it.LastSeen).Seconds())
			if it.AgeS < 0 || abs(it.AgeS-want) > 1 {
				t.Errorf("age_s %d, want as_of - last_seen = %d (spec §1)", it.AgeS, want)
			}
			if str(it.Callsign) != "BASE1" || it.Location.Lat != 32 || it.Location.Lon != 34.8 {
				t.Errorf("aa0001: callsign %s location %v", str(it.Callsign), it.Location)
			}
		}
		if pe := s.protocolErrors(); len(pe) > 0 {
			t.Errorf("framing problems: %v", pe)
		}
	})

	t.Run("last_event_id_ignored", func(t *testing.T) {
		s := openStream(t, a.base, "", "Last-Event-ID", strconv.FormatInt(p0, 10))
		_, snap := s.connectSequence(t)
		if snap.PollID == nil || *snap.PollID != p0 || len(snapshotKeys(snap, "aa")) != 1 {
			t.Errorf("Last-Event-ID %d: snapshot poll_id %s with %d items; spec §2: every connect gets a full snapshot",
				p0, pollIDString(snap.PollID), len(snap.Items))
		}
	})

	t.Run("poll_pushes_to_every_client", func(t *testing.T) {
		clients := make([]*sseStream, 3)
		for i := range clients {
			clients[i] = openStream(t, a.base, "")
			clients[i].connectSequence(t)
		}
		acs := []stagedAC{
			{icao: "ab0001", callsign: "PUSH1", lat: 10, lon: 10, alt: f64(5000), vel: f64(150), hdg: f64(45), age: time.Second},
			{icao: "ab0002", callsign: "PUSH2", lat: 11, lon: 11, alt: f64(6000), vel: f64(160), hdg: f64(46), age: time.Second},
		}
		id := stagePoll(t, pool, "replay", acs)
		for i, s := range clients {
			const rule = "spec §2: after each new picture: status, then snapshot"
			st := decodeStatus(t, s.expect(t, 10*time.Second, "status", rule))
			if st.Aircraft != 2 || st.State != "live" {
				t.Errorf("client %d: status aircraft %d state %q, want 2 (the new poll's count) and live", i, st.Aircraft, st.State)
			}
			snap := decodeSnapshot(t, s.expect(t, 10*time.Second, "snapshot", rule))
			if snap.PollID == nil || *snap.PollID != id {
				t.Errorf("client %d: snapshot poll_id %s, want %d", i, pollIDString(snap.PollID), id)
			}
			if got := snapshotKeys(snap, "ab"); !equalStrings(got, []string{"ab0001/replay", "ab0002/replay"}) {
				t.Errorf("client %d: new poll's aircraft %v, want ab0001 and ab0002", i, got)
			}
			if got := snapshotKeys(snap, "aa"); len(got) != 1 {
				t.Errorf("client %d: the snapshot is the whole picture, never a diff; aa0001 missing: %v", i, got)
			}
		}
	})

	t.Run("burst_ends_at_latest", func(t *testing.T) {
		// Notifications during a refresh coalesce into one more refresh
		// (spec §1): the last poll of a burst must still arrive.
		s := openStream(t, a.base, "")
		s.connectSequence(t)
		var last int64
		for i := 0; i < 5; i++ {
			last = stagePoll(t, pool, "replay", []stagedAC{{icao: "ac0001", lat: 1, lon: float64(i), alt: f64(1000), vel: f64(100), hdg: f64(10), age: 0}})
		}
		snap := s.waitSnapshot(t, 15*time.Second, last)
		for _, it := range snap.Items {
			if it.ICAO24 == "ac0001" && it.Location.Lon != 4 {
				t.Errorf("after the burst: ac0001 lon %v, want 4 (the last poll's state)", it.Location.Lon)
			}
		}
	})

	t.Run("filters", func(t *testing.T) {
		acs := []stagedAC{
			{icao: "ad0001", lat: 50, lon: 10, alt: f64(3000), vel: f64(150), hdg: f64(10), age: 5 * time.Second},
			{icao: "ad0002", lat: 40, lon: 5, alt: f64(3000), vel: f64(150), hdg: f64(10), age: 5 * time.Second}, // on the box edge
			{icao: "ad0003", lat: 40, lon: -100, alt: f64(3000), vel: f64(150), hdg: f64(10), age: 5 * time.Second},
			{icao: "ad0004", lat: 50, lon: 10, alt: f64(3000), vel: f64(150), hdg: f64(10), age: 300 * time.Second},
			{icao: "ad0005", lat: 50, lon: 10, alt: f64(3000), vel: f64(150), hdg: f64(10), age: 700 * time.Second},
			{icao: "ad0006", lat: 50, lon: 10, alt: f64(3000), vel: f64(150), hdg: f64(10), age: 1000 * time.Second},
		}
		id := stagePoll(t, pool, "replay", acs)
		box := "bbox=" + url.QueryEscape("0,40,20,60")
		cases := []struct {
			query string
			want  []string
			why   string
		}{
			{"", []string{"ad0001", "ad0002", "ad0003", "ad0004"}, "default max_age_s 600; the hub reads at most 900 s"},
			{box, []string{"ad0001", "ad0002", "ad0004"}, "bbox inclusive, default max_age_s 600"},
			{"max_age_s=120", []string{"ad0001", "ad0002", "ad0003"}, "max_age_s=120"},
			{"max_age_s=900", []string{"ad0001", "ad0002", "ad0003", "ad0004", "ad0005"}, "max_age_s=900; 1000 s is beyond the hub's 900 s"},
			{box + "&max_age_s=900", []string{"ad0001", "ad0002", "ad0004", "ad0005"}, "bbox and max_age_s=900"},
			{"bbox=-180,-90,180,90&max_age_s=10", []string{"ad0001", "ad0002", "ad0003"}, "whole world, max_age_s=10 (the minimum)"},
		}
		streams := make([]*sseStream, len(cases))
		for i, c := range cases {
			streams[i] = openStream(t, a.base, c.query)
		}
		for i, c := range cases {
			// The connect snapshot may predate the poll; wait for it.
			snap := streams[i].waitSnapshot(t, 10*time.Second, id)
			if got := icaos(snapshotKeys(snap, "ad")); !equalStrings(got, c.want) {
				t.Errorf("stream ?%s: %v, want %v (%s)", c.query, got, c.want, c.why)
			}
			var one liveSnapshot
			a.ok(t, "/live/snapshot", "/live/snapshot?"+c.query, &one)
			if got := icaos(snapshotKeys(one, "ad")); !equalStrings(got, c.want) {
				t.Errorf("/live/snapshot?%s: %v, want %v (%s)", c.query, got, c.want, c.why)
			}
		}

		// The next poll moves ad0003 into the box: the filtered stream
		// picks it up.
		id2 := stagePoll(t, pool, "replay", []stagedAC{{icao: "ad0003", lat: 45, lon: 15, alt: f64(3000), vel: f64(150), hdg: f64(10), age: time.Second}})
		snap := streams[1].waitSnapshot(t, 10*time.Second, id2)
		if got := icaos(snapshotKeys(snap, "ad")); !equalStrings(got, []string{"ad0001", "ad0002", "ad0003", "ad0004"}) {
			t.Errorf("after ad0003 moved into the box: %v", got)
		}
		for _, s := range streams {
			s.close()
		}
	})

	t.Run("bad_request", func(t *testing.T) {
		const rule = "spec §2: bbox and max_age_s are validated like /live/aircraft; 400 before the stream starts"
		for _, q := range []string{
			"bbox=", "bbox=1,2,3", "bbox=a,b,c,d", "bbox=NaN,0,10,10", "bbox=0,-91,10,10",
			"bbox=0,50,10,40", "bbox=170,0,-170,10", "bbox=-181,0,0,10",
			"max_age_s=9", "max_age_s=901", "max_age_s=abc", "max_age_s=1.5",
		} {
			a.problem(t, "/live/stream?"+q, http.StatusBadRequest, rule)
			a.problem(t, "/live/snapshot?"+q, http.StatusBadRequest, "spec §3: filtered like the stream")
		}
	})

	t.Run("ping", func(t *testing.T) {
		s := openStream(t, a.base, "")
		s.connectSequence(t)
		f, _, err := s.waitFor(20*time.Second, func(f sseFrame) bool { return f.comment })
		if err != nil {
			t.Fatalf("no comment within 20 s; spec §2: a \": ping\" comment every 15 s: %v", err)
		}
		if f.text != "ping" {
			t.Errorf("comment %q, want \"ping\"", f.text)
		}
	})

	t.Run("clients_gauge", func(t *testing.T) {
		const g = "contrail_live_stream_clients"
		g0 := waitMetric(t, metricsAddr, 10*time.Second, g, nil, "the clients gauge to settle", func(float64) bool { return true })
		// Earlier subtests' streams are closed; wait for the gauge to drop
		// to a stable value before counting.
		pollUntil(t, 10*time.Second, "the clients gauge to stop falling", func() bool {
			v := metricSum(scrape(t, metricsAddr), g, nil)
			stable := v == g0
			g0 = v
			return stable
		}, func() string { return "gauge kept changing" })
		ss := make([]*sseStream, 3)
		for i := range ss {
			ss[i] = openStream(t, a.base, "")
			ss[i].connectSequence(t)
		}
		waitMetric(t, metricsAddr, 10*time.Second, g, nil, "gauge +3 with 3 streams open", func(v float64) bool { return v == g0+3 })
		ss[0].close()
		waitMetric(t, metricsAddr, 10*time.Second, g, nil, "gauge -1 after one disconnect (spec §2)", func(v float64) bool { return v == g0+2 })
		ss[1].close()
		ss[2].close()
		waitMetric(t, metricsAddr, 10*time.Second, g, nil, "gauge back after all disconnect", func(v float64) bool { return v == g0 })
	})

	t.Run("snapshot_equals_stream", func(t *testing.T) {
		id := stagePoll(t, pool, "replay", []stagedAC{
			{icao: "ae0001", callsign: "EQ1", lat: 45, lon: 12, alt: f64(10000.25), vel: f64(230.06), hdg: f64(271.26), age: 3 * time.Second},
			{icao: "ae0002", lat: 45.5, lon: 12.5, onGround: true, vel: f64(0), age: 200 * time.Second},
		})
		pollUntil(t, 10*time.Second, "/live/snapshot at the new poll", func() bool {
			var snap liveSnapshot
			a.ok(t, "/live/snapshot", "/live/snapshot", &snap)
			return snap.PollID != nil && *snap.PollID == id
		}, func() string { return "poll_id never reached the new poll" })
		checkNoStore(t, a, "/live/snapshot")
		for _, q := range []string{"", "bbox=0,40,20,60", "max_age_s=120", "bbox=0,40,20,60&max_age_s=900"} {
			s := openStream(t, a.base, q)
			_, fromStream := s.connectSequence(t)
			r := a.get(t, "/live/snapshot?"+q)
			if r.status != http.StatusOK {
				t.Fatalf("/live/snapshot?%s: %d %s", q, r.status, r.body)
			}
			validateResponse(t, "/live/snapshot", r.status, "application/json", r.body)
			var once liveSnapshot
			if err := json.Unmarshal(r.body, &once); err != nil {
				t.Fatal(err)
			}
			compareSnapshots(t, q, fromStream, once)
			s.close()
		}
	})

	t.Run("startup_with_data", func(t *testing.T) {
		// A second API over the same data: its first picture is built
		// before it serves, so the first client gets the latest poll
		// without waiting for a notification (spec §1).
		var latest int64
		if err := pool.QueryRow(t.Context(), "SELECT max(id) FROM poll_runs WHERE status = 'ok'").Scan(&latest); err != nil {
			t.Fatal(err)
		}
		b := newAPI(startAPIEnv(t, dsn))
		s := openStream(t, b.base, "")
		_, snap := s.connectSequence(t)
		if snap.PollID == nil || *snap.PollID != latest || len(snapshotKeys(snap, "aa")) != 1 {
			t.Errorf("first client of a fresh API: poll_id %s, want %d with aa0001", pollIDString(snap.PollID), latest)
		}
	})

	t.Run("client_limit", func(t *testing.T) {
		m := freeAddr(t)
		b := newAPI(startAPIEnv(t, dsn, "METRICS_ADDR="+m, "LIVE_STREAM_MAX_CLIENTS=2"))
		s1 := openStream(t, b.base, "")
		s1.connectSequence(t)
		s2 := openStream(t, b.base, "")
		s2.connectSequence(t)
		waitMetric(t, m, 10*time.Second, "contrail_live_stream_clients", nil, "2 clients", func(v float64) bool { return v == 2 })

		resp, cancel, err := dialStream(b.base, "")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("third stream with LIVE_STREAM_MAX_CLIENTS=2: status %d, want 503 (spec §2)\n%s", resp.StatusCode, body)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Errorf("503: Content-Type %q, want application/problem+json", ct)
		}
		validateResponse(t, "", resp.StatusCode, "application/problem+json", body)
		if ra := resp.Header.Get("Retry-After"); ra != "10" {
			t.Errorf("503: Retry-After %q, want 10 (spec §2)", ra)
		}
		// /live/snapshot is not a stream: it still answers.
		var snap liveSnapshot
		b.ok(t, "/live/snapshot", "/live/snapshot", &snap)

		// A slot frees when a client leaves.
		s1.close()
		pollUntil(t, 10*time.Second, "a stream to be accepted after one closed", func() bool {
			s, err := openStreamErr(b.base, "")
			if err != nil {
				return false
			}
			defer s.close()
			_, err = s.nextEvent(5 * time.Second)
			return err == nil
		}, func() string { return "still refused" })
	})

	t.Run("metrics", func(t *testing.T) {
		samples := scrape(t, metricsAddr)
		for _, name := range []string{
			"contrail_live_stream_clients",
			"contrail_live_stream_dropped_total",
			"contrail_live_stream_listen_reconnects_total",
		} {
			if len(find(samples, name, nil)) != 1 {
				t.Errorf("%s: %d series, want 1 (spec §2)\n%s", name, len(find(samples, name, nil)), dumpSeries(samples, name))
			}
		}
		labelSet := func(name, label string, allowed ...string) {
			ok := map[string]bool{}
			for _, v := range allowed {
				ok[v] = true
			}
			for _, s := range find(samples, name, nil) {
				if !ok[s.labels[label]] {
					t.Errorf("%s has %s=%q; spec §2 allows %v", name, label, s.labels[label], allowed)
				}
			}
		}
		labelSet("contrail_live_stream_events_total", "event", "status", "snapshot")
		labelSet("contrail_live_stream_refresh_total", "trigger", "notify", "timer", "reconnect", "startup")
		for _, ev := range []string{"status", "snapshot"} {
			if v := metricSum(samples, "contrail_live_stream_events_total", map[string]string{"event": ev}); v < 1 {
				t.Errorf(`contrail_live_stream_events_total{event=%q} = %v after streams received events`, ev, v)
			}
		}
		if v := metricSum(samples, "contrail_live_stream_refresh_total", map[string]string{"trigger": "notify"}); v < 1 {
			t.Errorf(`contrail_live_stream_refresh_total{trigger="notify"} = %v after staged polls`, v)
		}

		const route = "/api/v1/live/stream"
		if v := metricSum(samples, "contrail_http_requests_total", map[string]string{"route": route}); v < 1 {
			t.Errorf("contrail_http_requests_total{route=%q} = %v; spec §2: streams count in it\n%s", route, v, dumpSeries(samples, "contrail_http_requests_total"))
		}
		for _, suffix := range []string{"_count", "_sum", "_bucket"} {
			name := "contrail_http_request_duration_seconds" + suffix
			if got := find(samples, name, map[string]string{"route": route}); len(got) > 0 {
				t.Errorf("%s has route=%q; spec §2: streams are left out of the duration histogram", name, route)
			}
		}
	})

	// Last: it disturbs the hub's database connection.
	t.Run("listen_reconnect", func(t *testing.T) {
		s := openStream(t, a.base, "")
		s.connectSequence(t)
		samples := scrape(t, metricsAddr)
		r0 := metricSum(samples, "contrail_live_stream_listen_reconnects_total", nil)
		rr0 := metricSum(samples, "contrail_live_stream_refresh_total", map[string]string{"trigger": "reconnect"})

		pids := listenerPIDs(t, pool)
		if len(pids) == 0 {
			t.Fatal("no backend whose last statement is LISTEN; spec §1: one dedicated connection runs LISTEN positions")
		}
		for _, pid := range pids {
			var ok bool
			if err := pool.QueryRow(t.Context(), "SELECT pg_terminate_backend($1)", pid).Scan(&ok); err != nil || !ok {
				t.Fatalf("pg_terminate_backend(%d): %v %v", pid, ok, err)
			}
		}
		waitMetric(t, metricsAddr, 40*time.Second, "contrail_live_stream_listen_reconnects_total", nil,
			"listen_reconnects_total to rise (spec §1: reconnect with backoff from 1 s)", func(v float64) bool { return v > r0 })
		waitMetric(t, metricsAddr, 10*time.Second, "contrail_live_stream_refresh_total", map[string]string{"trigger": "reconnect"},
			`refresh_total{trigger="reconnect"} to rise (spec §1: refresh right after reconnecting)`, func(v float64) bool { return v > rr0 })
		pollUntil(t, 10*time.Second, "a new LISTEN backend", func() bool {
			for _, p := range listenerPIDs(t, pool) {
				if !containsPID(pids, p) {
					return true
				}
			}
			return false
		}, func() string { return "no new LISTEN backend" })

		id := stagePoll(t, pool, "replay", []stagedAC{{icao: "af0001", lat: 20, lon: 20, alt: f64(4000), vel: f64(120), hdg: f64(180), age: 0}})
		// Well under the 60 s refresh timer: the notification got through.
		snap, err := s.waitSnapshotErr(10*time.Second, id)
		if err != nil {
			t.Fatalf("existing client after the LISTEN reconnect: %v", err)
		}
		if len(snapshotKeys(snap, "af")) != 1 {
			t.Errorf("snapshot after reconnect lacks af0001: %v", snapshotKeys(snap, "af"))
		}
		fresh := openStream(t, a.base, "")
		_, snap = fresh.connectSequence(t)
		if snap.PollID == nil || *snap.PollID != id {
			t.Errorf("new client after reconnect: poll_id %s, want %d", pollIDString(snap.PollID), id)
		}
	})
}

// compareSnapshots requires /live/snapshot to equal the stream's snapshot
// for the same filters (spec §3, §8). If a timer refresh rebuilt the
// picture in between (same poll, new as_of), only the poll and the aircraft
// set must agree.
func compareSnapshots(t *testing.T, q string, s, o liveSnapshot) {
	t.Helper()
	if pollIDString(s.PollID) != pollIDString(o.PollID) || str(s.Source) != str(o.Source) ||
		s.Simulated != o.Simulated || s.Truncated != o.Truncated {
		t.Errorf("?%s: stream poll %s/%s/%v/%v, /live/snapshot %s/%s/%v/%v (poll_id/source/simulated/truncated)", q,
			pollIDString(s.PollID), str(s.Source), s.Simulated, s.Truncated,
			pollIDString(o.PollID), str(o.Source), o.Simulated, o.Truncated)
	}
	if !equalStrings(snapshotKeys(s, ""), snapshotKeys(o, "")) {
		t.Errorf("?%s: stream items %v, /live/snapshot items %v", q, snapshotKeys(s, ""), snapshotKeys(o, ""))
		return
	}
	if !s.AsOf.Equal(o.AsOf) {
		t.Logf("?%s: as_of differs (%v vs %v): a refresh happened in between; compared poll and items only", q, s.AsOf, o.AsOf)
		return
	}
	sortItems := func(items []liveAircraft) []liveAircraft {
		out := append([]liveAircraft(nil), items...)
		sort.Slice(out, func(i, j int) bool {
			return out[i].ICAO24+"/"+out[i].Source < out[j].ICAO24+"/"+out[j].Source
		})
		return out
	}
	if !reflect.DeepEqual(sortItems(s.Items), sortItems(o.Items)) {
		t.Errorf("?%s: same poll and as_of, but the items differ:\nstream   %+v\nsnapshot %+v", q, s.Items, o.Items)
	}
}

// listenerPIDs returns the backends (other than our own) whose last
// statement was a LISTEN.
func listenerPIDs(t *testing.T, pool *pgxpool.Pool) []int32 {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT pid FROM pg_stat_activity
		WHERE pid <> pg_backend_pid() AND datname = current_database()
		  AND query ILIKE 'listen%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int32
	for rows.Next() {
		var pid int32
		if err := rows.Scan(&pid); err != nil {
			t.Fatal(err)
		}
		out = append(out, pid)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func containsPID(ps []int32, p int32) bool {
	for _, x := range ps {
		if x == p {
			return true
		}
	}
	return false
}

// icaos strips the "/source" part of snapshotKeys.
func icaos(keys []string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i], _, _ = strings.Cut(k, "/")
	}
	return out
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
