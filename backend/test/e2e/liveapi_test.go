package e2e

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"sort"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// Decoded views of LiveStatus and LiveAircraft (api/openapi.yaml).

type liveStatus struct {
	State            string     `json:"state"`
	Source           *string    `json:"source"`
	Simulated        bool       `json:"simulated"`
	LastPollAt       *time.Time `json:"last_poll_at"`
	LastSuccessAt    *time.Time `json:"last_success_at"`
	StalenessS       *int       `json:"staleness_s"`
	Aircraft         int        `json:"aircraft"`
	PollsLastHour    int        `json:"polls_last_hour"`
	FailuresLastHour int        `json:"failures_last_hour"`
}

type liveAircraft struct {
	ICAO24         string    `json:"icao24"`
	Source         string    `json:"source"`
	Callsign       *string   `json:"callsign"`
	OriginCountry  *string   `json:"origin_country"`
	Location       location  `json:"location"`
	AltitudeM      *float64  `json:"altitude_m"`
	VelocityMS     *float64  `json:"velocity_ms"`
	HeadingDeg     *float64  `json:"heading_deg"`
	VerticalRateMS *float64  `json:"vertical_rate_ms"`
	OnGround       bool      `json:"on_ground"`
	LastSeen       time.Time `json:"last_seen"`
	AgeS           int       `json:"age_s"`
}

type liveAircraftPage struct {
	AsOf      time.Time      `json:"as_of"`
	Truncated bool           `json:"truncated"`
	Items     []liveAircraft `json:"items"`
}

// checkNoStore requires the live caching rules: Cache-Control: no-store and
// no ETag, also when the client sends If-None-Match (never a 304).
func checkNoStore(t *testing.T, a *api, path string) {
	t.Helper()
	for _, inm := range []string{"", "*", `"anything"`} {
		var r fullResponse
		if inm == "" {
			r = a.getH(t, path)
		} else {
			r = a.getH(t, path, "If-None-Match", inm)
		}
		if r.status != http.StatusOK {
			t.Errorf("GET %s (If-None-Match %q): status %d, want 200 (live endpoints are never 304)", path, inm, r.status)
		}
		if cc := r.header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("GET %s: Cache-Control %q, want no-store", path, cc)
		}
		if et := r.header.Get("ETag"); et != "" {
			t.Errorf("GET %s: ETag %q; live endpoints carry no ETag", path, et)
		}
	}
}

// TestLiveAPI checks /live/status and /live/aircraft against rows staged
// directly in poll_runs and aircraft (spec §7, §8). No poller runs.
func TestLiveAPI(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	a := newAPI(startAPI(t, dsn))
	waitReady(t, a)
	ctx := context.Background()
	exec := func(t *testing.T, sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	status := func(t *testing.T) liveStatus {
		t.Helper()
		var st liveStatus
		a.ok(t, "/live/status", "/live/status", &st)
		return st
	}
	staleNear := func(t *testing.T, st liveStatus, want int) {
		t.Helper()
		if st.StalenessS == nil || math.Abs(float64(*st.StalenessS-want)) > 5 {
			t.Errorf("staleness_s %v, want about %d", st.StalenessS, want)
		}
	}
	nearAgo := func(t *testing.T, what string, ts *time.Time, ago time.Duration) {
		t.Helper()
		if ts == nil {
			t.Errorf("%s is null, want about %v ago", what, ago)
			return
		}
		if d := time.Since(*ts) - ago; d < -5*time.Second || d > 5*time.Second {
			t.Errorf("%s = %v, want about %v ago (off by %v)", what, ts, ago, d)
		}
	}

	t.Run("status_no_data", func(t *testing.T) {
		m := a.raw(t, "/live/status", "/live/status")
		for _, k := range []string{"source", "last_poll_at", "last_success_at", "staleness_s"} {
			if v, ok := m[k]; !ok || v != nil {
				t.Errorf("no poll_runs: %s = %v (present %v), want null", k, v, ok)
			}
		}
		st := status(t)
		if st.State != "no_data" || st.Simulated || st.Aircraft != 0 || st.PollsLastHour != 0 || st.FailuresLastHour != 0 {
			t.Errorf("no poll_runs: %+v; want no_data, simulated false, zero counts", st)
		}
		checkNoStore(t, a, "/live/status")
	})

	t.Run("status_delayed_with_failures", func(t *testing.T) {
		exec(t, `INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count, error) VALUES
			('replay', now() - interval '2 hours',    now() - interval '2 hours',    'error',        0, 'old'),
			('replay', now() - interval '10 minutes', now() - interval '10 minutes', 'ok',          42, NULL),
			('replay', now() - interval '5 minutes',  now() - interval '5 minutes',  'error',        0, 'boom'),
			('replay', now() - interval '2 minutes',  now() - interval '2 minutes',  'rate_limited', 0, '429')`)
		st := status(t)
		if st.State != "delayed" {
			t.Errorf("last success 10 min ago: state %q, want delayed", st.State)
		}
		if st.Source == nil || *st.Source != "replay" || !st.Simulated {
			t.Errorf("source %s simulated %v, want replay/true", str(st.Source), st.Simulated)
		}
		nearAgo(t, "last_poll_at", st.LastPollAt, 2*time.Minute)
		nearAgo(t, "last_success_at", st.LastSuccessAt, 10*time.Minute)
		staleNear(t, st, 600)
		if st.Aircraft != 42 {
			t.Errorf("aircraft %d, want 42 (from the newest ok row)", st.Aircraft)
		}
		if st.PollsLastHour != 3 || st.FailuresLastHour != 2 {
			t.Errorf("polls_last_hour %d failures_last_hour %d, want 3 and 2 (the 2 h old row is out)", st.PollsLastHour, st.FailuresLastHour)
		}
	})

	t.Run("status_down", func(t *testing.T) {
		exec(t, "TRUNCATE poll_runs")
		exec(t, `INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count, error) VALUES
			('opensky', now() - interval '30 minutes', now() - interval '30 minutes', 'ok',    7, NULL),
			('opensky', now() - interval '1 minute',   now() - interval '1 minute',   'error', 0, 'timeout')`)
		st := status(t)
		if st.State != "down" || st.Simulated || st.Source == nil || *st.Source != "opensky" {
			t.Errorf("last success 30 min ago from opensky: %+v; want down, simulated false, source opensky", st)
		}
		staleNear(t, st, 1800)
		if st.Aircraft != 7 || st.PollsLastHour != 2 || st.FailuresLastHour != 1 {
			t.Errorf("counts: aircraft %d polls %d failures %d, want 7, 2, 1", st.Aircraft, st.PollsLastHour, st.FailuresLastHour)
		}
	})

	t.Run("status_only_failures", func(t *testing.T) {
		exec(t, "TRUNCATE poll_runs")
		exec(t, `INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count, error) VALUES
			('replay', now() - interval '1 minute', now() - interval '1 minute', 'error', 0, 'x')`)
		m := a.raw(t, "/live/status", "/live/status")
		for _, k := range []string{"last_success_at", "staleness_s"} {
			if v, ok := m[k]; !ok || v != nil {
				t.Errorf("no ok poll yet: %s = %v, want null", k, v)
			}
		}
		st := status(t)
		// Rows exist, so not no_data; no success means unbounded staleness.
		if st.State != "down" || st.Aircraft != 0 || st.PollsLastHour != 1 || st.FailuresLastHour != 1 {
			t.Errorf("only a failure: %+v; want down, aircraft 0, 1 poll, 1 failure", st)
		}
	})

	t.Run("status_thresholds", func(t *testing.T) {
		for _, c := range []struct {
			ago  string
			want string
		}{{"30 seconds", "live"}, {"170 seconds", "live"}, {"190 seconds", "delayed"}, {"890 seconds", "delayed"}, {"910 seconds", "down"}} {
			exec(t, "TRUNCATE poll_runs")
			exec(t, `INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count)
				VALUES ('replay', now() - interval '`+c.ago+`', now() - interval '`+c.ago+`', 'ok', 3)`)
			if st := status(t); st.State != c.want {
				t.Errorf("last success %s ago: state %q, want %q (live <= 180 s, delayed <= 900 s)", c.ago, st.State, c.want)
			}
		}
		checkNoStore(t, a, "/live/status")
	})

	// --- /live/aircraft ---
	exec(t, `INSERT INTO aircraft (source, icao24, callsign, origin_country, first_seen, last_seen, location,
	                               baro_altitude_m, velocity_ms, heading_deg, vertical_rate_ms, on_ground)
	VALUES
	  -- inside 0,40,20,60, with values to round
	  ('replay',  'a00001', 'TST1', 'Germany', now() - interval '1 hour', now() - interval '5 seconds',
	   ST_MakePoint(10.12345678, 50.98765432)::geography, 10000.04, 230.06, 271.26, -1.26, false),
	  -- on the box's edge (lat = minLat) and corner (maxLon, maxLat)
	  ('replay',  'a00002', 'TST2', 'France',  now() - interval '1 hour', now() - interval '5 seconds',
	   ST_MakePoint(5, 40)::geography, 3000, 150, 10, 5, false),
	  ('replay',  'a00003', 'TST3', 'France',  now() - interval '1 hour', now() - interval '5 seconds',
	   ST_MakePoint(20, 60)::geography, 3000, 150, 10, 5, false),
	  -- 200 s old: out by default (120 s), in with max_age_s=300
	  ('replay',  'a00004', 'TST4', 'Germany', now() - interval '1 hour', now() - interval '200 seconds',
	   ST_MakePoint(10, 50)::geography, 3000, 150, 10, 5, false),
	  -- outside the box (west)
	  ('replay',  'a00005', 'TST5', 'United States', now() - interval '1 hour', now() - interval '5 seconds',
	   ST_MakePoint(-100, 40)::geography, 3000, 150, 10, 5, false),
	  -- empty and null callsign/country; on the ground with null heading
	  ('replay',  'a00006', '',   NULL,    now() - interval '1 hour', now() - interval '5 seconds',
	   ST_MakePoint(8.57056, 50.0333)::geography, 0, 0, NULL, NULL, true),
	  ('replay',  'a00008', NULL, '',      now() - interval '1 hour', now() - interval '60 seconds',
	   ST_MakePoint(12, 45)::geography, NULL, NULL, NULL, NULL, false),
	  -- one address from two sources: ordered by icao24, then source
	  ('replay',  'a00007', 'TST7', 'Israel', now() - interval '1 hour', now() - interval '5 seconds',
	   ST_MakePoint(15, 55)::geography, 3000, 150, 10, 5, false),
	  ('opensky', 'a00007', 'TST7', 'Israel', now() - interval '1 hour', now() - interval '5 seconds',
	   ST_MakePoint(15, 55)::geography, 3000, 150, 10, 5, false)`)

	box := "0,40,20,60"
	list := func(t *testing.T, query string) liveAircraftPage {
		t.Helper()
		var page liveAircraftPage
		a.ok(t, "/live/aircraft", "/live/aircraft"+query, &page)
		return page
	}
	keys := func(p liveAircraftPage) []string {
		out := make([]string, len(p.Items))
		for i, it := range p.Items {
			out[i] = it.ICAO24 + "/" + it.Source
		}
		return out
	}

	t.Run("aircraft_bbox_and_order", func(t *testing.T) {
		p := list(t, "?bbox="+url.QueryEscape(box))
		want := []string{"a00001/replay", "a00002/replay", "a00003/replay", "a00006/replay", "a00007/opensky", "a00007/replay", "a00008/replay"}
		if got := keys(p); !equalStrings(got, want) {
			t.Errorf("bbox %s: got %v, want %v (boundaries inclusive, 200 s old row out, ordered by icao24 then source)", box, got, want)
		}
		if p.Truncated {
			t.Error("truncated true with 7 of 5000")
		}
		if d := time.Since(p.AsOf); d < -5*time.Second || d > 5*time.Second {
			t.Errorf("as_of %v is not the server time (now)", p.AsOf)
		}
	})

	t.Run("aircraft_whole_world", func(t *testing.T) {
		for _, q := range []string{"", "?bbox=-180,-90,180,90"} {
			got := keys(list(t, q))
			if len(got) != 8 || !sort.StringsAreSorted(got) || got[3] != "a00005/replay" {
				t.Errorf("GET /live/aircraft%s: %v; want all 8 recent rows in order, a00005 included", q, got)
			}
		}
	})

	t.Run("aircraft_max_age", func(t *testing.T) {
		if got := keys(list(t, "?bbox="+box+"&max_age_s=300")); len(got) != 8 || got[3] != "a00004/replay" {
			t.Errorf("max_age_s=300: %v; want the 200 s old a00004 included", got)
		}
		got := keys(list(t, "?bbox="+box+"&max_age_s=30"))
		for _, k := range got {
			if k == "a00008/replay" {
				t.Errorf("max_age_s=30: 60 s old a00008 included: %v", got)
			}
		}
		if len(got) != 6 {
			t.Errorf("max_age_s=30: %v, want 6 rows", got)
		}
		for _, v := range []string{"10", "900"} {
			list(t, "?max_age_s="+v)
		}
	})

	t.Run("aircraft_limit", func(t *testing.T) {
		p := list(t, "?bbox="+box+"&limit=2")
		if got := keys(p); !equalStrings(got, []string{"a00001/replay", "a00002/replay"}) || !p.Truncated {
			t.Errorf("limit=2: %v truncated %v; want the first 2 in order, truncated true", got, p.Truncated)
		}
		if p := list(t, "?bbox="+box+"&limit=7"); len(p.Items) != 7 || p.Truncated {
			t.Errorf("limit=7 with 7 matches: %d items truncated %v; want 7, false", len(p.Items), p.Truncated)
		}
		for _, v := range []string{"1", "10000"} {
			list(t, "?limit="+v)
		}
	})

	t.Run("aircraft_fields", func(t *testing.T) {
		p := list(t, "?bbox="+box)
		by := map[string]liveAircraft{}
		for _, it := range p.Items {
			by[it.ICAO24+"/"+it.Source] = it
		}
		r := by["a00001/replay"]
		if r.Location.Lat != 50.987654 || r.Location.Lon != 10.123457 {
			t.Errorf("a00001 location %v, want 50.987654, 10.123457 (6 decimals)", r.Location)
		}
		one := func(name string, got *float64, want float64) {
			if got == nil || math.Abs(*got-want) > 1e-9 {
				t.Errorf("a00001 %s = %v, want %v (rounded to 1 decimal)", name, got, want)
			}
		}
		one("altitude_m", r.AltitudeM, 10000.0)
		one("velocity_ms", r.VelocityMS, 230.1)
		one("heading_deg", r.HeadingDeg, 271.3)
		one("vertical_rate_ms", r.VerticalRateMS, -1.3)
		if str(r.Callsign) != "TST1" || str(r.OriginCountry) != "Germany" || r.OnGround {
			t.Errorf("a00001: callsign %s country %s on_ground %v", str(r.Callsign), str(r.OriginCountry), r.OnGround)
		}
		for _, it := range p.Items {
			want := int(math.Floor(p.AsOf.Sub(it.LastSeen).Seconds()))
			if it.AgeS < 0 || math.Abs(float64(it.AgeS-want)) > 1 {
				t.Errorf("%s: age_s %d, want floor(as_of - last_seen) = %d", it.ICAO24, it.AgeS, want)
			}
		}
		if a1 := by["a00001/replay"].AgeS; a1 < 4 || a1 > 10 {
			t.Errorf("a00001 last seen 5 s ago: age_s %d", a1)
		}
		if a8 := by["a00008/replay"].AgeS; a8 < 59 || a8 > 65 {
			t.Errorf("a00008 last seen 60 s ago: age_s %d", a8)
		}
		// Empty or null callsign / country are null; on the ground heading is null.
		raw := a.raw(t, "/live/aircraft", "/live/aircraft?bbox="+box)
		items, _ := raw["items"].([]any)
		for _, x := range items {
			m, _ := x.(map[string]any)
			if m["icao24"] != "a00006" && m["icao24"] != "a00008" {
				continue
			}
			for _, k := range []string{"callsign", "origin_country", "heading_deg", "vertical_rate_ms"} {
				if v, ok := m[k]; !ok || v != nil {
					t.Errorf("%s: %s = %#v (present %v), want null", m["icao24"], k, v, ok)
				}
			}
		}
		if g := by["a00006/replay"]; !g.OnGround || g.VelocityMS == nil || *g.VelocityMS != 0 {
			t.Errorf("a00006: on_ground %v velocity %v, want true and 0", g.OnGround, g.VelocityMS)
		}
		if n := by["a00008/replay"]; n.AltitudeM != nil || n.VelocityMS != nil {
			t.Errorf("a00008: altitude %v velocity %v, want null (unknown)", n.AltitudeM, n.VelocityMS)
		}
	})

	t.Run("aircraft_400", func(t *testing.T) {
		const rule = "spec §8: bad bbox, max_age_s or limit is 400"
		for _, q := range []string{
			"bbox=",
			"bbox=1,2,3",
			"bbox=1,2,3,4,5",
			"bbox=a,b,c,d",
			"bbox=1,,3,4",
			"bbox=1;2;3;4",
			"bbox=NaN,0,10,10",
			"bbox=-Inf,0,10,10",
			"bbox=0,-91,10,10",
			"bbox=0,0,10,91",
			"bbox=-181,0,0,10",
			"bbox=0,0,181,10",
			"bbox=0,50,10,40",    // minLat > maxLat
			"bbox=10,0,0,10",     // minLon > maxLon
			"bbox=170,0,-170,10", // antimeridian
			"max_age_s=9",
			"max_age_s=901",
			"max_age_s=0",
			"max_age_s=-1",
			"max_age_s=abc",
			"max_age_s=1.5",
			"limit=0",
			"limit=10001",
			"limit=-1",
			"limit=x",
		} {
			a.problem(t, "/live/aircraft?"+q, http.StatusBadRequest, rule)
		}
	})

	t.Run("aircraft_no_store", func(t *testing.T) {
		checkNoStore(t, a, "/live/aircraft")
		checkNoStore(t, a, "/live/aircraft?bbox="+box)
	})
}
