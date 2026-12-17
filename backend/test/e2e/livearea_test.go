package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestLiveArea checks the area filter (point and radius) on /live/stream and
// /live/snapshot (docs/specs/live-ui.md §2a, §3, §8), against polls staged
// directly in the database. Aircraft are placed at chosen great-circle
// distances from a centre; the ones near the edge keep a 5 km margin, since
// the spec measures on a spherical earth and small differences in the
// earth radius must not decide a case.
func TestLiveArea(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ensurePartitions(t, pool)
	a := newAPI(startAPIEnv(t, dsn))
	waitReady(t, a)

	// Centre (32.0, 34.9), the OpenAPI example. Each aircraft is at the
	// given distance and bearing from it.
	const cLat, cLon = 32.0, 34.9
	type placed struct {
		icao       string
		km, bearDg float64
	}
	ring := []placed{
		{"ba0001", 0, 0},       // the centre itself
		{"ba0002", 100, 45},    // clearly inside 500
		{"ba0003", 300, 200},   // inside 500
		{"ba0004", 495, 300},   // edge, inside 500
		{"ba0005", 505, 120},   // edge, outside 500
		{"ba0006", 800, 10},    // outside 500, inside 1000
		{"ba0007", 995, 250},   // edge, inside the default 1000
		{"ba0008", 1005, 80},   // edge, outside the default 1000
		{"ba0009", 2000, 180},  // outside 1000
		{"ba000a", 4990, 330},  // edge, inside 5000
		{"ba000b", 5010, 150},  // edge, outside 5000
		{"ba000c", 45, 90},     // inside the minimum radius 50
		{"ba000d", 55, 270},    // outside 50
		{"ba000e", 10000, 270}, // far away
	}
	var acs []stagedAC
	for _, p := range ring {
		lat, lon := destPoint(cLat, cLon, p.bearDg, p.km)
		if d := distM(cLat, cLon, lat, lon) / 1000; math.Abs(d-p.km) > 0.01 {
			t.Fatalf("test geometry: %s placed at %.3f km, want %.0f", p.icao, d, p.km)
		}
		acs = append(acs, stagedAC{icao: p.icao, callsign: "DUMMY1", lat: lat, lon: lon,
			alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second})
	}

	// Antimeridian: centre (10, 179.5). One degree of longitude at lat 10 is
	// about 109.5 km.
	acs = append(acs,
		stagedAC{icao: "bb0001", lat: 10, lon: -179.5, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second}, // ~109.5 km, across
		stagedAC{icao: "bb0002", lat: 10, lon: 179.0, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second},  // ~54.8 km, same side
		stagedAC{icao: "bb0003", lat: 10, lon: -178.0, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second}, // ~273.8 km, across, outside 200
		stagedAC{icao: "bb0004", lat: 10, lon: -90, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second},    // far away
		stagedAC{icao: "bb0005", lat: 10, lon: 178.0, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second},  // ~164 km, same side, inside 200
	)

	// North pole: centre (90, 0). Every aircraft at lat 87.5 is ~278 km
	// away whatever its longitude; at lat 86, ~445 km.
	acs = append(acs,
		stagedAC{icao: "bc0001", lat: 87.5, lon: 0, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second},
		stagedAC{icao: "bc0002", lat: 87.5, lon: 180, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second},
		stagedAC{icao: "bc0003", lat: 87.5, lon: -90, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second},
		stagedAC{icao: "bc0004", lat: 86, lon: 45, alt: f64(9000), vel: f64(220), hdg: f64(90), age: 2 * time.Second},
	)

	id := stagePoll(t, pool, "replay", acs)
	pollUntil(t, 10*time.Second, "/live/snapshot at the staged poll", func() bool {
		var snap liveSnapshot
		a.ok(t, "/live/snapshot", "/live/snapshot", &snap)
		return snap.PollID != nil && *snap.PollID == id
	}, func() string { return "poll_id never reached the staged poll" })

	centre := fmt.Sprintf("lat=%s&lon=%s", ftoa(cLat), ftoa(cLon))
	cases := []struct {
		name, query, prefix string
		want                []string
		why                 string
	}{
		{"radius_500", centre + "&radius_km=500", "ba",
			[]string{"ba0001", "ba0002", "ba0003", "ba0004", "ba000c", "ba000d"}, "within 500 km; 505 km is out"},
		{"radius_default", centre, "ba",
			[]string{"ba0001", "ba0002", "ba0003", "ba0004", "ba0005", "ba0006", "ba0007", "ba000c", "ba000d"}, "radius_km defaults to 1000"},
		{"radius_1000_explicit", centre + "&radius_km=1000", "ba",
			[]string{"ba0001", "ba0002", "ba0003", "ba0004", "ba0005", "ba0006", "ba0007", "ba000c", "ba000d"}, "radius_km=1000 equals the default"},
		{"radius_min_50", centre + "&radius_km=50", "ba",
			[]string{"ba0001", "ba000c"}, "radius_km=50 (the minimum): 45 km in, 55 km out"},
		{"radius_max_5000", centre + "&radius_km=5000", "ba",
			[]string{"ba0001", "ba0002", "ba0003", "ba0004", "ba0005", "ba0006", "ba0007", "ba0008", "ba0009", "ba000a", "ba000c", "ba000d"},
			"radius_km=5000 (the maximum): 4990 km in, 5010 km out"},
		{"radius_with_max_age", centre + "&radius_km=500&max_age_s=10", "ba",
			[]string{"ba0001", "ba0002", "ba0003", "ba0004", "ba000c", "ba000d"}, "the area and max_age_s combine"},
		{"antimeridian", "lat=10&lon=179.5&radius_km=200", "bb",
			[]string{"bb0001", "bb0002", "bb0005"}, "the circle crosses the antimeridian (spec §2a)"},
		{"antimeridian_lon_minus180", "lat=10&lon=-180&radius_km=200", "bb",
			[]string{"bb0001", "bb0002"}, "lon=-180 (the minimum): 54.8 and 109.5 km in; 219 km out on both sides"},
		{"antimeridian_lon_180", "lat=10&lon=180&radius_km=200", "bb",
			[]string{"bb0001", "bb0002"}, "lon=180 (the maximum) is the same meridian as -180"},
		{"north_pole", "lat=90&lon=0&radius_km=350", "bc",
			[]string{"bc0001", "bc0002", "bc0003"}, "over the pole: every longitude at 87.5° is ~278 km; 86° is ~445 km"},
		{"pole_far_side", "lat=88&lon=0&radius_km=300", "bc",
			[]string{"bc0001"}, "from (88, 0): 55 km in; across the pole at lon 180, 500 km out; lon -90 ~356 km, lon 45 ~328 km out"},
	}
	// Guard the hand-written expectations with the test's own haversine:
	// every expected aircraft is inside by more than 4 km, every other one
	// (of any prefix) is outside by more than 4 km.
	for _, c := range cases {
		q, _ := url.ParseQuery(c.query)
		lat, lon, r := mustF(t, q.Get("lat")), mustF(t, q.Get("lon")), 1000.0
		if q.Has("radius_km") {
			r = mustF(t, q.Get("radius_km"))
		}
		want := map[string]bool{}
		for _, w := range c.want {
			want[w] = true
		}
		for _, ac := range acs {
			d := distM(lat, lon, ac.lat, ac.lon) / 1000
			if want[ac.icao] != (d <= r) || math.Abs(d-r) < 4 {
				t.Fatalf("test geometry: case %s: %s at %.2f km, radius %v, expected inside %v", c.name, ac.icao, d, r, want[ac.icao])
			}
		}
	}

	for _, c := range cases {
		t.Run("snapshot_"+c.name, func(t *testing.T) {
			var snap liveSnapshot
			a.ok(t, "/live/snapshot", "/live/snapshot?"+c.query, &snap)
			if got := icaos(snapshotKeys(snap, c.prefix)); !equalStrings(got, c.want) {
				t.Errorf("/live/snapshot?%s: %v, want %v (%s; spec §2a, §3)", c.query, got, c.want, c.why)
			}
			if got := icaos(snapshotKeys(snap, "")); len(got) != len(c.want) {
				t.Errorf("/live/snapshot?%s: %d aircraft in all, want only the %d of this area: %v", c.query, len(got), len(c.want), got)
			}
			if snap.PollID == nil || *snap.PollID != id {
				t.Errorf("/live/snapshot?%s: poll_id %s, want %d", c.query, pollIDString(snap.PollID), id)
			}
		})
	}

	t.Run("stream_matches_snapshot", func(t *testing.T) {
		for _, c := range cases {
			s := openStream(t, a.base, c.query)
			_, fromStream := s.connectSequence(t)
			if got := icaos(snapshotKeys(fromStream, c.prefix)); !equalStrings(got, c.want) {
				t.Errorf("stream ?%s: %v, want %v (%s; spec §2a)", c.query, got, c.want, c.why)
			}
			var once liveSnapshot
			a.ok(t, "/live/snapshot", "/live/snapshot?"+c.query, &once)
			compareSnapshots(t, c.query, fromStream, once)
			s.close()
		}
	})

	t.Run("stream_follows_new_polls", func(t *testing.T) {
		// A filtered client gets later polls filtered too: ba0009 (2000 km)
		// moves to 200 km from the centre, ba0002 moves 3000 km away.
		q := centre + "&radius_km=500"
		s := openStream(t, a.base, q)
		s.connectSequence(t)
		inLat, inLon := destPoint(cLat, cLon, 0, 200)
		outLat, outLon := destPoint(cLat, cLon, 90, 3000)
		id2 := stagePoll(t, pool, "replay", []stagedAC{
			{icao: "ba0009", lat: inLat, lon: inLon, alt: f64(9000), vel: f64(220), hdg: f64(90), age: time.Second},
			{icao: "ba0002", lat: outLat, lon: outLon, alt: f64(9000), vel: f64(220), hdg: f64(90), age: time.Second},
		})
		snap := s.waitSnapshot(t, 10*time.Second, id2)
		want := []string{"ba0001", "ba0003", "ba0004", "ba0009", "ba000c", "ba000d"}
		if got := icaos(snapshotKeys(snap, "ba")); !equalStrings(got, want) {
			t.Errorf("stream ?%s after the move: %v, want %v", q, got, want)
		}
		var once liveSnapshot
		a.ok(t, "/live/snapshot", "/live/snapshot?"+q, &once)
		if got := icaos(snapshotKeys(once, "ba")); !equalStrings(got, want) {
			t.Errorf("/live/snapshot?%s after the move: %v, want %v", q, got, want)
		}
	})

	t.Run("valid_boundaries", func(t *testing.T) {
		for _, q := range []string{
			"lat=90&lon=0", "lat=-90&lon=0", "lat=0&lon=180", "lat=0&lon=-180",
			"lat=0&lon=0&radius_km=50", "lat=0&lon=0&radius_km=5000",
			"lat=-33.5&lon=151.25&radius_km=1234",
		} {
			r := a.get(t, "/live/snapshot?"+q)
			if r.status != http.StatusOK {
				t.Errorf("/live/snapshot?%s: status %d, want 200 (in range, spec §2a)\n%s", q, r.status, r.body)
			}
			s, err := openStreamErr(a.base, q)
			if err != nil {
				t.Errorf("stream ?%s: %v", q, err)
				continue
			}
			if _, err := s.nextEvent(10 * time.Second); err != nil {
				t.Errorf("stream ?%s: no first event: %v", q, err)
			}
			s.close()
		}
	})

	t.Run("bad_request", func(t *testing.T) {
		cases := []struct{ query, why string }{
			{"lat=32", "only lat"},
			{"lon=34.9", "only lon"},
			{"lat=32&radius_km=500", "only lat, with radius_km"},
			{"lon=34.9&radius_km=500", "only lon, with radius_km"},
			{"radius_km=500", "radius_km without lat and lon"},
			{"lat=91&lon=0", "lat out of range"},
			{"lat=-91&lon=0", "lat out of range"},
			{"lat=90.0001&lon=0", "lat just out of range"},
			{"lat=0&lon=181", "lon out of range"},
			{"lat=0&lon=-181", "lon out of range"},
			{"lat=0&lon=180.0001", "lon just out of range"},
			{"lat=0&lon=0&radius_km=49", "radius_km below 50"},
			{"lat=0&lon=0&radius_km=5001", "radius_km above 5000"},
			{"lat=0&lon=0&radius_km=0", "radius_km below 50"},
			{"lat=0&lon=0&radius_km=-100", "radius_km negative"},
			{"lat=abc&lon=0", "non-numeric lat"},
			{"lat=0&lon=abc", "non-numeric lon"},
			{"lat=0&lon=0&radius_km=abc", "non-numeric radius_km"},
			{"lat=0&lon=0&radius_km=500.5", "radius_km is an integer"},
			{"lat=&lon=0", "empty lat"},
			{"lat=0&lon=", "empty lon"},
			{"lat=0&lon=0&radius_km=", "empty radius_km"},
			{"lat=NaN&lon=0", "NaN is not in -90..90"},
			{"lat=0&lon=Inf", "Inf is not in -180..180"},
			{"lat=32,34.9", "lat as a pair (separate parameters, spec §2a)"},
			{"bbox=0,40,20,60&lat=50&lon=10", "bbox together with lat/lon"},
			{"bbox=0,40,20,60&lat=50&lon=10&radius_km=500", "bbox together with lat/lon/radius_km"},
			{"bbox=0,40,20,60&radius_km=500", "radius_km without lat and lon (with bbox)"},
			{"lat=0&lon=0&max_age_s=9", "a valid area does not hide a bad max_age_s"},
		}
		for _, c := range cases {
			rule := "spec §2a: " + c.why + " is a 400"
			a.problem(t, "/live/snapshot?"+c.query, http.StatusBadRequest, rule)
			streamProblem(t, a.base, c.query, rule)
		}
	})
}

// streamProblem opens /live/stream with query and requires a problem+json
// 400 before any stream starts (spec §2a). A 200 stream is closed at once,
// so a missing check fails fast instead of hanging.
func streamProblem(t *testing.T, base, query, rule string) {
	t.Helper()
	resp, cancel, err := dialStream(base, query)
	if err != nil {
		t.Errorf("GET /live/stream?%s: %v", query, err)
		return
	}
	defer cancel()
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode != http.StatusBadRequest {
		_ = resp.Body.Close()
		t.Errorf("GET /live/stream?%s: status %d (Content-Type %q), want 400 (%s)", query, resp.StatusCode, ct, rule)
		return
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	_ = resp.Body.Close()
	if !strings.HasPrefix(ct, "application/problem+json") {
		t.Errorf("GET /live/stream?%s: 400 with Content-Type %q, want application/problem+json (%s)", query, ct, rule)
		return
	}
	validateResponse(t, "", resp.StatusCode, "application/problem+json", body)
	var p struct {
		Status *int    `json:"status"`
		Detail *string `json:"detail"`
	}
	if err := json.Unmarshal(body, &p); err != nil || p.Status == nil || *p.Status != http.StatusBadRequest || p.Detail == nil {
		t.Errorf("GET /live/stream?%s: problem body %s; want status 400 and a detail", query, body)
	}
}

// destPoint returns the point km from (lat, lon) along the initial
// bearing bearDg, on the spherical earth of distM. The longitude is
// normalised to [-180, 180].
func destPoint(lat, lon, bearDg, km float64) (float64, float64) {
	d := km * 1000 / earthRadiusM
	p1, l1, th := rad(lat), rad(lon), rad(bearDg)
	p2 := math.Asin(math.Sin(p1)*math.Cos(d) + math.Cos(p1)*math.Sin(d)*math.Cos(th))
	l2 := l1 + math.Atan2(math.Sin(th)*math.Sin(d)*math.Cos(p1), math.Cos(d)-math.Sin(p1)*math.Sin(p2))
	lonDg := math.Mod(l2*180/math.Pi+540, 360) - 180
	return p2 * 180 / math.Pi, lonDg
}

func mustF(t *testing.T, s string) float64 {
	t.Helper()
	var f float64
	if _, err := fmt.Sscan(s, &f); err != nil {
		t.Fatalf("test query: %q is not a number: %v", s, err)
	}
	return f
}
