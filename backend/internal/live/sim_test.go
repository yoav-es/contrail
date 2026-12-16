package live

import (
	"context"
	"math"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
)

// Routes shaped like the static_small fixture (real coordinates), plus a
// dead end (ETM is only reachable here, never left) and a short hop.
type ap struct {
	id       int64
	lat, lon float64
}

var (
	tlv = ap{1, 32.0114, 34.8867}
	etm = ap{2, 29.7237, 35.0114}
	lhr = ap{4, 51.4706, -0.461941}
	cdg = ap{6, 49.0128, 2.55}
	fra = ap{7, 50.0333, 8.57056}
	jfk = ap{8, 40.6398, -73.7789}
	dxb = ap{9, 25.2528, 55.3644}
	ist = ap{10, 41.2753, 28.7519}
	lgw = ap{5, 51.1481, -0.190278}
)

func route(a, b ap, icao, country string) SimRoute {
	return SimRoute{SrcID: a.id, DstID: b.id, SrcLat: a.lat, SrcLon: a.lon, DstLat: b.lat, DstLon: b.lon,
		AirlineICAO: icao, AirlineCountry: country}
}

func testRoutes() []SimRoute {
	return []SimRoute{
		route(tlv, lhr, "ELY", "Israel"), route(lhr, tlv, "ELY", "Israel"),
		route(tlv, jfk, "ELY", "Israel"), route(jfk, tlv, "ELY", "Israel"),
		route(tlv, cdg, "ELY", "Israel"), route(cdg, tlv, "ELY", "Israel"),
		route(tlv, etm, "", ""), // dead end, airline without ICAO code
		route(lhr, jfk, "BAW", "United Kingdom"), route(jfk, lhr, "BAW", "United Kingdom"),
		route(lhr, dxb, "BAW", "United Kingdom"), route(lgw, tlv, "BAW", "United Kingdom"),
		route(lhr, lgw, "BAW", "United Kingdom"), // a 40 km hop
		route(fra, tlv, "DLH", "Germany"), route(tlv, fra, "DLH", "Germany"),
		route(fra, ist, "DLH", "Germany"), route(ist, jfk, "DLH", "Germany"),
		route(dxb, tlv, "UAE", "United Arab Emirates"), route(dxb, lhr, "UAE", "United Arab Emirates"),
		route(dxb, jfk, "UAE", "United Arab Emirates"),
	}
}

var testAirports = []ap{tlv, etm, lhr, cdg, fra, jfk, dxb, ist, lgw}

func newSim(t *testing.T, seed int64, n int) *Simulator {
	t.Helper()
	s, err := NewSimulator(SimConfig{Seed: seed, Aircraft: n}, testRoutes())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var t0 = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

func TestSimulatorDeterministic(t *testing.T) {
	a, b := newSim(t, 1, 500), newSim(t, 1, 500)
	// b is asked about a later time first, so its cursors have to walk
	// back: the answer must not depend on what was asked before.
	b.Snapshot(t0.Add(48*time.Hour), World)
	for _, at := range []time.Time{t0, t0.Add(37 * time.Minute), t0.Add(-200 * 24 * time.Hour)} {
		sa, sb := a.Snapshot(at, World), b.Snapshot(at, World)
		if !reflect.DeepEqual(sa, sb) {
			t.Fatalf("same seed and time, different snapshots at %s", at)
		}
	}

	// Reversed route order: same fleet (the routes table has no order).
	routes := testRoutes()
	for i, j := 0, len(routes)-1; i < j; i, j = i+1, j-1 {
		routes[i], routes[j] = routes[j], routes[i]
	}
	c, err := NewSimulator(SimConfig{Seed: 1, Aircraft: 500}, routes)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Snapshot(t0, World), c.Snapshot(t0, World)) {
		t.Fatal("route order changed the snapshot")
	}

	// Sub-second clock times are the same snapshot (whole seconds).
	if !reflect.DeepEqual(a.Snapshot(t0, World), a.Snapshot(t0.Add(999*time.Millisecond), World)) {
		t.Fatal("snapshot differs within one second")
	}
}

func TestSimulatorSeedsDiffer(t *testing.T) {
	a, b := newSim(t, 1, 200), newSim(t, 2, 200)
	ia := map[string]bool{}
	for _, s := range a.Snapshot(t0, World).States {
		ia[s.ICAO24] = true
	}
	same := 0
	for _, s := range b.Snapshot(t0, World).States {
		if ia[s.ICAO24] {
			same++
		}
	}
	if same > 10 {
		t.Fatalf("%d of 200 addresses shared between seeds 1 and 2", same)
	}
}

func TestSimulatorIdentity(t *testing.T) {
	s := newSim(t, 7, 20000)
	snap := s.Snapshot(t0, World)
	if len(snap.States) != 20000 {
		t.Fatalf("world snapshot has %d states, want the whole fleet", len(snap.States))
	}
	if !snap.ObservedAt.Equal(t0) || snap.ObservedAt.Location() != time.UTC {
		t.Errorf("ObservedAt %v", snap.ObservedAt)
	}
	callsignRe := regexp.MustCompile(`^(ELY|BAW|DLH|UAE|SIM)[0-9]{1,4}$`)
	seen := map[string]bool{}
	for _, st := range snap.States {
		if !st.Valid() {
			t.Fatalf("invalid state %+v", st)
		}
		if seen[st.ICAO24] {
			t.Fatalf("duplicate icao24 %s", st.ICAO24)
		}
		seen[st.ICAO24] = true
		if !callsignRe.MatchString(st.Callsign) {
			t.Fatalf("callsign %q", st.Callsign)
		}
		if st.Callsign[:3] == "SIM" && st.OriginCountry != "" {
			t.Fatalf("SIM callsign with country %q", st.OriginCountry)
		}
		if st.Callsign[:3] == "ELY" && st.OriginCountry != "Israel" {
			t.Fatalf("ELY callsign with country %q", st.OriginCountry)
		}
		if !st.ObservedAt.Equal(t0) {
			t.Fatalf("state ObservedAt %v", st.ObservedAt)
		}
	}
}

func TestSimulatorBBox(t *testing.T) {
	s := newSim(t, 1, 3000)
	world := s.Snapshot(t0, World)
	box := BBox{MinLon: -25, MinLat: 10, MaxLon: 65, MaxLat: 72}
	got := s.Snapshot(t0, box)
	var want []State
	for _, st := range world.States {
		if box.Contains(st.Lat, st.Lon) {
			want = append(want, st)
		}
	}
	if !reflect.DeepEqual(got.States, want) {
		t.Fatalf("bbox snapshot has %d states, world filtered has %d", len(got.States), len(want))
	}
	for _, st := range got.States {
		if !box.Contains(st.Lat, st.Lon) {
			t.Fatalf("state outside box: %+v", st)
		}
	}
	if len(got.States) == 0 || len(got.States) == len(world.States) {
		t.Fatalf("box share %d of %d: the test routes should be partly outside", len(got.States), len(world.States))
	}

	// A box exactly on an airport: boundaries are inclusive.
	pt := BBox{MinLon: tlv.lon, MinLat: tlv.lat, MaxLon: tlv.lon, MaxLat: tlv.lat}
	if n := len(s.Snapshot(t0, pt).States); n == 0 {
		t.Fatal("no parked aircraft found in a zero-size box on TLV")
	}
}

func TestSimulatorPhysics(t *testing.T) {
	s := newSim(t, 3, 1500)
	const dt = 10 * time.Second
	cruiseChecked, airborne := 0, 0
	for k := range 12 {
		at := t0.Add(time.Duration(k) * 47 * time.Minute)
		now, later := s.Snapshot(at, World), s.Snapshot(at.Add(dt), World)
		for i, st := range now.States {
			alt := *st.BaroAltitudeM
			if alt < 0 || alt > MaxCruiseAltM {
				t.Fatalf("altitude %v out of range", alt)
			}
			if st.OnGround {
				if *st.VelocityMS != 0 || alt != 0 || st.HeadingDeg != nil || st.VerticalRateMS != nil {
					t.Fatalf("on ground: %+v", st)
				}
				if d := nearestAirport(st.Lat, st.Lon); d > 3000 {
					t.Fatalf("on ground %0.f m from the nearest airport", d)
				}
				continue
			}
			airborne++
			h := *st.HeadingDeg
			if h < 0 || h >= 360 {
				t.Fatalf("heading %v", h)
			}
			if !nearRoute(st.Lat, st.Lon) {
				t.Fatalf("airborne aircraft off every route: %+v", st)
			}
			next := later.States[i]
			if next.OnGround || *st.VerticalRateMS != 0 || *next.VerticalRateMS != 0 || *st.VelocityMS != CruiseSpeedMS {
				continue // not in cruise for the whole 10 s
			}
			cruiseChecked++
			disp := Distance(st.Lat, st.Lon, next.Lat, next.Lon)
			if v := disp / dt.Seconds(); math.Abs(v-*st.VelocityMS) > 0.05**st.VelocityMS {
				t.Fatalf("displacement speed %.1f m/s, reported %.1f", v, *st.VelocityMS)
			}
			b := Bearing(st.Lat, st.Lon, next.Lat, next.Lon)
			if diff := math.Abs(math.Mod(b-h+540, 360) - 180); diff > 5 {
				t.Fatalf("displacement bearing %.1f, heading %.1f", b, h)
			}
		}
	}
	if cruiseChecked < 100 || airborne < 200 {
		t.Fatalf("only %d cruise / %d airborne samples", cruiseChecked, airborne)
	}
}

func nearestAirport(lat, lon float64) float64 {
	best := math.Inf(1)
	for _, a := range testAirports {
		best = math.Min(best, Distance(lat, lon, a.lat, a.lon))
	}
	return best
}

func nearRoute(lat, lon float64) bool {
	for _, r := range testRoutes() {
		d := Distance(r.SrcLat, r.SrcLon, r.DstLat, r.DstLon)
		if Distance(r.SrcLat, r.SrcLon, lat, lon)+Distance(lat, lon, r.DstLat, r.DstLon) <= d*1.01 {
			return true
		}
	}
	return false
}

// One aircraft over three days: legs alternate with turnarounds of at
// least 40 min, altitude and speed follow the profile.
func TestSimulatorTimeline(t *testing.T) {
	s := newSim(t, 5, 40)
	for i := range 40 {
		var groundSince time.Time
		wasGround, flights := false, 0
		maxAlt := 0.0
		for at := t0; at.Before(t0.Add(72 * time.Hour)); at = at.Add(time.Minute) {
			st := s.Snapshot(at, World).States[i]
			switch {
			case st.OnGround && !wasGround:
				groundSince = at
			case !st.OnGround && wasGround:
				if !groundSince.IsZero() && groundSince.After(t0) && at.Sub(groundSince) < Turnaround {
					t.Fatalf("aircraft %d: on the ground only %s", i, at.Sub(groundSince))
				}
				flights++
			}
			if !st.OnGround {
				maxAlt = math.Max(maxAlt, *st.BaroAltitudeM)
			}
			wasGround = st.OnGround
		}
		if flights < 3 {
			t.Fatalf("aircraft %d took off %d times in 3 days", i, flights)
		}
		if maxAlt != MaxCruiseAltM && maxAlt < 1000 {
			t.Fatalf("aircraft %d never climbed (max %.0f m)", i, maxAlt)
		}
	}
}

func TestSimulatorShortHop(t *testing.T) {
	// LHR -> LGW only: a 40 km hop cruises at 40 x 30 = 1200 m at most.
	s, err := NewSimulator(SimConfig{Seed: 1, Aircraft: 50}, []SimRoute{
		route(lhr, lgw, "BAW", "United Kingdom"), route(lgw, lhr, "BAW", "United Kingdom"),
	})
	if err != nil {
		t.Fatal(err)
	}
	top := 0.0
	for k := range 200 {
		for _, st := range s.Snapshot(t0.Add(time.Duration(k)*time.Minute), World).States {
			top = math.Max(top, *st.BaroAltitudeM)
			if v := st.VelocityMS; v != nil && *v > CruiseSpeedMS {
				t.Fatalf("speed %v", *v)
			}
		}
	}
	km := Distance(lhr.lat, lhr.lon, lgw.lat, lgw.lon) / 1000
	if top <= 0 || top > km*AltPerKmM+1e-6 {
		t.Fatalf("short hop peaked at %.0f m (distance %.1f km)", top, km)
	}
}

func TestReplayFetch(t *testing.T) {
	clk := clock.NewFake(t0)
	loads := 0
	empty := true
	r := NewReplay(SimConfig{Seed: 1, Aircraft: 10, Clock: clk}, func(context.Context) ([]SimRoute, error) {
		loads++
		if empty {
			return nil, nil
		}
		return testRoutes(), nil
	})
	if r.Name() != "replay" {
		t.Fatal(r.Name())
	}
	if _, err := r.Fetch(context.Background(), World); err == nil {
		t.Fatal("no routes: want an error")
	}
	empty = false
	snap, err := r.Fetch(context.Background(), World)
	if err != nil || len(snap.States) != 10 || !snap.ObservedAt.Equal(t0) {
		t.Fatalf("fetch: %v, %d states, at %v", err, len(snap.States), snap.ObservedAt)
	}
	clk.Advance(time.Minute)
	snap, _ = r.Fetch(context.Background(), World)
	if loads != 2 || !snap.ObservedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("loads %d (the fleet is built once), at %v", loads, snap.ObservedAt)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Fetch(ctx, World); err == nil {
		t.Fatal("cancelled context: want an error")
	}
}

// BenchmarkColdSnapshot is the first poll after a start: every aircraft
// walks its legs from the anchor (about a year here).
func BenchmarkColdSnapshot(b *testing.B) {
	for b.Loop() {
		s, err := NewSimulator(SimConfig{Seed: 1, Aircraft: 6000}, testRoutes())
		if err != nil {
			b.Fatal(err)
		}
		s.Snapshot(t0, World)
	}
}

// BenchmarkWarmSnapshot is a regular poll, 30 s after the previous one.
func BenchmarkWarmSnapshot(b *testing.B) {
	s, err := NewSimulator(SimConfig{Seed: 1, Aircraft: 6000}, testRoutes())
	if err != nil {
		b.Fatal(err)
	}
	at := t0
	for b.Loop() {
		at = at.Add(30 * time.Second)
		s.Snapshot(at, World)
	}
}
