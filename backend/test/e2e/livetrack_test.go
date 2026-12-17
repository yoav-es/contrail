package e2e

import (
	"context"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestLiveTrack checks /live/aircraft/{icao24}/track against positions and
// aircraft rows staged directly (spec §4, §8). Offsets are seconds before
// now.
func TestLiveTrack(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ensurePartitions(t, pool)
	a := newAPI(startAPIEnv(t, dsn))
	waitReady(t, a)
	ctx := context.Background()
	exec := func(t *testing.T, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	// pos inserts one positions row observed ago seconds before now.
	pos := func(t *testing.T, source, icao string, ago int, lat, lon float64, alt, vel, hdg *float64, onGround bool) {
		t.Helper()
		exec(t, `INSERT INTO positions (source, icao24, observed_at, poll_run_id, location,
		                                baro_altitude_m, velocity_ms, heading_deg, on_ground)
			VALUES ($1, $2, now() - make_interval(secs => $3::int), 1, ST_MakePoint($5, $4)::geography, $6, $7, $8, $9)`,
			source, icao, ago, lat, lon, alt, vel, hdg, onGround)
	}
	// ac inserts one aircraft row last seen ago seconds before now.
	ac := func(t *testing.T, source, icao, callsign string, ago int) {
		t.Helper()
		exec(t, `INSERT INTO aircraft (source, icao24, callsign, first_seen, last_seen, location, on_ground)
			VALUES ($1, $2, NULLIF($3, ''), now() - interval '1 day', now() - make_interval(secs => $4::int),
			        ST_MakePoint(0, 0)::geography, false)`, source, icao, callsign, ago)
	}
	track := func(t *testing.T, path string) liveTrack {
		t.Helper()
		var tr liveTrack
		a.ok(t, "/live/aircraft/{icao24}/track", path, &tr)
		return tr
	}
	// agesOf returns each point's age in whole seconds (rounded).
	agesOf := func(tr liveTrack) []int {
		out := make([]int, len(tr.Points))
		now := time.Now()
		for i, p := range tr.Points {
			out[i] = int(math.Round(now.Sub(p.At).Seconds()))
		}
		return out
	}
	nearAges := func(got, want []int) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if abs(got[i]-want[i]) > 5 {
				return false
			}
		}
		return true
	}

	// b00001: replay, with an opensky row of the same address that must be
	// ignored (the aircraft table names replay).
	ac(t, "replay", "b00001", "TRK1", 10)
	for _, p := range []struct {
		ago      int
		lat, lon float64
	}{{10800, 30, 30}, {7000, 31, 31}, {3000, 32, 32}, {50, 33, 33}} {
		pos(t, "replay", "b00001", p.ago, p.lat, p.lon, f64(float64(p.ago)), f64(200), f64(90), false)
	}
	pos(t, "replay", "b00001", 10, 34, 34, nil, nil, nil, true)
	pos(t, "opensky", "b00001", 5, 50, 50, f64(1), f64(1), f64(1), false)

	t.Run("order_window_fields", func(t *testing.T) {
		tr := track(t, "/live/aircraft/b00001/track")
		if tr.ICAO24 != "b00001" || tr.Source != "replay" || str(tr.Callsign) != "TRK1" || tr.Truncated {
			t.Errorf("track: icao24 %q source %q callsign %s truncated %v; want b00001, replay, TRK1, false",
				tr.ICAO24, tr.Source, str(tr.Callsign), tr.Truncated)
		}
		if got, want := agesOf(tr), []int{7000, 3000, 50, 10}; !nearAges(got, want) {
			t.Fatalf("default since_s=7200: point ages %v, want %v (oldest first; the 3 h old row out; the opensky row out)", got, want)
		}
		p := tr.Points[0]
		if p.Location.Lat != 31 || p.Location.Lon != 31 || p.AltitudeM == nil || *p.AltitudeM != 7000 ||
			p.VelocityMS == nil || *p.VelocityMS != 200 || p.HeadingDeg == nil || *p.HeadingDeg != 90 || p.OnGround {
			t.Errorf("first point %+v; want 31,31 alt 7000 vel 200 hdg 90 airborne", p)
		}
		g := tr.Points[3]
		if !g.OnGround || g.AltitudeM != nil || g.VelocityMS != nil || g.HeadingDeg != nil {
			t.Errorf("last point %+v; want on the ground with null altitude, velocity and heading", g)
		}
		checkNoStore(t, a, "/live/aircraft/b00001/track")
	})

	t.Run("since_s", func(t *testing.T) {
		for _, c := range []struct {
			q    string
			want []int
		}{
			{"since_s=3600", []int{3000, 50, 10}},
			{"since_s=60", []int{50, 10}},
			{"since_s=14400", []int{10800, 7000, 3000, 50, 10}},
			{"since_s=172800", []int{10800, 7000, 3000, 50, 10}},
		} {
			if got := agesOf(track(t, "/live/aircraft/b00001/track?"+c.q)); !nearAges(got, c.want) {
				t.Errorf("%s: point ages %v, want %v", c.q, got, c.want)
			}
		}
	})

	t.Run("uppercase_address", func(t *testing.T) {
		tr := track(t, "/live/aircraft/B00001/track")
		if tr.ICAO24 != "b00001" || len(tr.Points) != 4 {
			t.Errorf("B00001: icao24 %q with %d points; spec §4: lowercased", tr.ICAO24, len(tr.Points))
		}
	})

	t.Run("two_sources_latest_row", func(t *testing.T) {
		ac(t, "replay", "c00001", "OLD1", 600)
		ac(t, "adsblol", "c00001", "NEW1", 5)
		pos(t, "replay", "c00001", 600, 1, 1, nil, nil, nil, false)
		pos(t, "replay", "c00001", 500, 1, 1, nil, nil, nil, false)
		pos(t, "adsblol", "c00001", 300, 2, 2, nil, nil, nil, false)
		pos(t, "adsblol", "c00001", 5, 2, 2, nil, nil, nil, false)
		tr := track(t, "/live/aircraft/c00001/track")
		if tr.Source != "adsblol" || str(tr.Callsign) != "NEW1" {
			t.Errorf("two sources: source %q callsign %s, want adsblol and NEW1 (the latest aircraft row)", tr.Source, str(tr.Callsign))
		}
		if got := agesOf(tr); !nearAges(got, []int{300, 5}) {
			t.Errorf("two sources: point ages %v, want [300 5] (adsblol rows only)", got)
		}
	})

	t.Run("no_aircraft_row", func(t *testing.T) {
		// No aircraft row: the source of the latest positions row in the
		// window; callsign null.
		pos(t, "replay", "d00001", 1000, 3, 3, nil, nil, nil, false)
		pos(t, "opensky", "d00001", 100, 4, 4, nil, nil, nil, false)
		tr := track(t, "/live/aircraft/d00001/track")
		if tr.Source != "opensky" || tr.Callsign != nil {
			t.Errorf("no aircraft row: source %q callsign %s, want opensky and null", tr.Source, str(tr.Callsign))
		}
		if got := agesOf(tr); !nearAges(got, []int{100}) {
			t.Errorf("no aircraft row: point ages %v, want [100]", got)
		}
		raw := a.raw(t, "/live/aircraft/{icao24}/track", "/live/aircraft/d00001/track")
		if v, ok := raw["callsign"]; !ok || v != nil {
			t.Errorf("callsign %v (present %v), want null", v, ok)
		}
	})

	t.Run("thinning", func(t *testing.T) {
		// 12,000 points 1 s apart, altitude = index 1..12000: k = 3, and the
		// newest (index 12000, not a multiple of the step from either end
		// convention) must be kept.
		ac(t, "replay", "a1b2c3", "THIN", 1)
		exec(t, `INSERT INTO positions (source, icao24, observed_at, poll_run_id, location, baro_altitude_m, on_ground)
			SELECT 'replay', 'a1b2c3', now() - make_interval(secs => 12001 - g), 1, ST_MakePoint(0, 0)::geography, g, false
			FROM generate_series(1, 12000) AS g`)
		start := time.Now()
		tr := track(t, "/live/aircraft/a1b2c3/track?since_s=14400")
		t.Logf("12,000-point track in %v", time.Since(start))
		if !tr.Truncated {
			t.Error("12,000 points: truncated false; spec §4: thinning sets truncated")
		}
		if n := len(tr.Points); n < 4000 || n > 4001 {
			t.Fatalf("12,000 points: %d kept, want every 3rd (k = ceil(12000/5000) = 3) plus the last: 4000-4001", n)
		}
		prev := 0.0
		for i, p := range tr.Points {
			if p.AltitudeM == nil {
				t.Fatalf("point %d: altitude null", i)
			}
			v := *p.AltitudeM
			if v <= prev || v-prev > 3 || v != math.Trunc(v) {
				t.Fatalf("point %d: index %v after %v; want rows in order, at most every 3rd", i, v, prev)
			}
			if i > 0 && !p.At.After(tr.Points[i-1].At) {
				t.Fatalf("point %d not after point %d; oldest first", i, i-1)
			}
			prev = v
		}
		if prev != 12000 {
			t.Errorf("last point is row %v, want 12000; spec §4: always keep the last one", prev)
		}
		if first := *tr.Points[0].AltitudeM; first > 3 {
			t.Errorf("first point is row %v; thinning keeps every 3rd row from the start", first)
		}

		// Exactly 5,000: no thinning.
		ac(t, "replay", "a1b2c4", "FULL", 1)
		exec(t, `INSERT INTO positions (source, icao24, observed_at, poll_run_id, location, baro_altitude_m, on_ground)
			SELECT 'replay', 'a1b2c4', now() - make_interval(secs => 5001 - g), 1, ST_MakePoint(0, 0)::geography, g, false
			FROM generate_series(1, 5000) AS g`)
		full := track(t, "/live/aircraft/a1b2c4/track?since_s=7200")
		if len(full.Points) != 5000 || full.Truncated {
			t.Errorf("5,000 points: %d kept, truncated %v; want all, false", len(full.Points), full.Truncated)
		}
	})

	t.Run("404", func(t *testing.T) {
		ac(t, "replay", "f00001", "OLD", 10800)
		pos(t, "replay", "f00001", 10800, 1, 1, nil, nil, nil, false)
		ac(t, "replay", "f00002", "NOPOS", 5)
		for _, p := range []string{
			"/live/aircraft/eeeeee/track",              // unknown
			"/live/aircraft/f00001/track",              // only a 3 h old point, window 2 h
			"/live/aircraft/f00001/track?since_s=3600", // same
			"/live/aircraft/f00002/track",              // aircraft row, no positions
		} {
			a.problem(t, p, http.StatusNotFound, "spec §4: no points in the window gives 404")
		}
	})

	t.Run("400", func(t *testing.T) {
		const rule = "spec §4: icao24 matches ^[0-9a-fA-F]{6}$; since_s 60..172800"
		for _, p := range []string{
			"/live/aircraft/b0000/track",
			"/live/aircraft/b000011/track",
			"/live/aircraft/g00001/track",
			"/live/aircraft/xyzxyz/track",
			"/live/aircraft/b00001/track?since_s=59",
			"/live/aircraft/b00001/track?since_s=172801",
			"/live/aircraft/b00001/track?since_s=0",
			"/live/aircraft/b00001/track?since_s=abc",
			"/live/aircraft/b00001/track?since_s=1.5",
		} {
			a.problem(t, p, http.StatusBadRequest, rule)
		}
	})
}

// TestLiveHistory checks /live/history against poll_runs rows staged
// directly (spec §5, §8).
func TestLiveHistory(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	a := newAPI(startAPIEnv(t, dsn))
	waitReady(t, a)
	ctx := context.Background()
	exec := func(t *testing.T, sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	// aircraft_count values are unique markers (0 for failures, as the
	// poller writes them; those are told apart by finished_at).
	exec(t, `INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count, error) VALUES
		('replay',  now() - interval '7230 seconds', now() - interval '7200 seconds', 'ok',           11, NULL),
		('replay',  now() - interval '3720 seconds', now() - interval '3700 seconds', 'ok',           12, NULL),
		('replay',  now() - interval '3700 seconds', now() - interval '3500 seconds', 'ok',           19, NULL),
		('opensky', now() - interval '1830 seconds', now() - interval '1800 seconds', 'rate_limited',  0, '429'),
		('replay',  now() - interval '630 seconds',  now() - interval '600 seconds',  'ok',           13, NULL),
		('adsblol', now() - interval '250 seconds',  now() - interval '240 seconds',  'error',         0, 'boom'),
		('replay',  now() - interval '65 seconds',   now() - interval '60 seconds',   'ok',           17, NULL)`)

	type want struct {
		ago      int
		source   string
		status   string
		aircraft int
	}
	get := func(t *testing.T, q string) liveHistory {
		t.Helper()
		var h liveHistory
		a.ok(t, "/live/history", "/live/history"+q, &h)
		return h
	}
	check := func(t *testing.T, q string, h liveHistory, ws []want) {
		t.Helper()
		if len(h.Items) != len(ws) {
			t.Fatalf("%s: %d items %+v, want %d", q, len(h.Items), h.Items, len(ws))
		}
		now := time.Now()
		for i, w := range ws {
			it := h.Items[i]
			ago := int(math.Round(now.Sub(it.At).Seconds()))
			if abs(ago-w.ago) > 5 || it.Source != w.source || it.Status != w.status || it.Aircraft != w.aircraft {
				t.Errorf("%s item %d: %+v (%d s ago), want finished %d s ago, %s, %s, aircraft %d (at = finished_at, aircraft = aircraft_count, oldest first)",
					q, i, it, ago, w.ago, w.source, w.status, w.aircraft)
			}
		}
	}

	t.Run("default_window", func(t *testing.T) {
		h := get(t, "")
		if h.WindowS != 3600 {
			t.Errorf("window_s %d, want 3600 (the default)", h.WindowS)
		}
		// The row started 3700 s ago but finished 3500 s ago is in: the
		// window is on finished_at.
		check(t, "default", h, []want{
			{3500, "replay", "ok", 19},
			{1800, "opensky", "rate_limited", 0},
			{600, "replay", "ok", 13},
			{240, "adsblol", "error", 0},
			{60, "replay", "ok", 17},
		})
		checkNoStore(t, a, "/live/history")
	})

	t.Run("windows", func(t *testing.T) {
		h := get(t, "?window_s=300")
		if h.WindowS != 300 {
			t.Errorf("window_s %d, want 300", h.WindowS)
		}
		check(t, "window_s=300", h, []want{{240, "adsblol", "error", 0}, {60, "replay", "ok", 17}})
		check(t, "window_s=86400", get(t, "?window_s=86400"), []want{
			{7200, "replay", "ok", 11},
			{3700, "replay", "ok", 12},
			{3500, "replay", "ok", 19},
			{1800, "opensky", "rate_limited", 0},
			{600, "replay", "ok", 13},
			{240, "adsblol", "error", 0},
			{60, "replay", "ok", 17},
		})
	})

	t.Run("400", func(t *testing.T) {
		for _, q := range []string{"window_s=299", "window_s=86401", "window_s=0", "window_s=abc", "window_s=1.5"} {
			a.problem(t, "/live/history?"+q, http.StatusBadRequest, "spec: window_s 300..86400")
		}
	})

	t.Run("limit_keeps_newest", func(t *testing.T) {
		exec(t, "TRUNCATE poll_runs")
		exec(t, `INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count)
			SELECT 'replay', now() - make_interval(secs => (2101 - g) * 0.5 + 1), now() - make_interval(secs => (2101 - g) * 0.5), 'ok', g
			FROM generate_series(1, 2100) AS g`)
		h := get(t, "")
		if len(h.Items) != 2000 {
			t.Fatalf("2,100 polls in the window: %d items, want 2000 (spec §5)", len(h.Items))
		}
		for i, it := range h.Items {
			if it.Aircraft != 101+i {
				t.Fatalf("item %d: aircraft_count %d, want %d (the newest 2,000, oldest first)", i, it.Aircraft, 101+i)
			}
		}
	})
}
