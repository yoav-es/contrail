package live

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// The simulator (LIVE_SOURCE=replay, spec §2): simulated traffic on the
// real route network, with no external calls.
//
// Determinism: the snapshot is a pure function of (seed, time, routes).
// Every aircraft runs an endless chain of legs that starts at a fixed
// anchor time; to know where it is at time t the chain is walked from the
// anchor, choosing each next route from a hash of (seed, aircraft, leg).
// Walking is cheap (a hash and an addition per leg, about 3,000 legs per
// aircraft per year), and the simulator caches each aircraft's current leg
// so the next poll only walks forward from it. The cache is an
// optimisation: the result is the same as walking from the anchor, so a
// restart puts every aircraft exactly where it was.

// Flight-model constants (spec §2).
const (
	CruiseSpeedMS   = 230.0   // 828 km/h
	MinSpeedMS      = 75.0    // speed at take-off and touch-down
	SpeedRampM      = 30000.0 // 75 -> 230 m/s over the first and last 30 km
	ClimbM          = 200000.0
	MaxCruiseAltM   = 11000.0
	AltPerKmM       = 30.0 // cruise altitude = min(11000, distance_km x 30)
	Turnaround      = 40 * time.Minute
	extraLegSeconds = 600.0 // a leg lasts distance / cruise speed + 10 min
)

// accel is the constant acceleration that takes 75 m/s to 230 m/s in 30 km
// (v^2 = v0^2 + 2 a s).
const accel = (CruiseSpeedMS*CruiseSpeedMS - MinSpeedMS*MinSpeedMS) / (2 * SpeedRampM)

// Anchor is when every aircraft's chain of legs begins (minus its own
// offset of up to a day). Times before it show the aircraft parked at its
// starting airport.
var Anchor = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// SimRoute is one non-codeshare row of routes, with what the simulator
// needs about its airports and airline.
type SimRoute struct {
	SrcID, DstID   int64
	SrcLat, SrcLon float64
	DstLat, DstLon float64
	AirlineICAO    string // "" when the airline has none
	AirlineCountry string // country name, "" when unknown
}

// SimConfig configures a Simulator.
type SimConfig struct {
	Seed     int64
	Aircraft int         // fleet size, worldwide
	Clock    clock.Clock // nil means the real clock
}

// ErrNoRoutes means the routes table had no usable rows (the importer has
// not run yet).
var ErrNoRoutes = errors.New("no routes to simulate (run the importer)")

// Simulator is the replay PositionSource. Create it with NewSimulator, or
// NewReplay to load the routes lazily.
type Simulator struct {
	seed  uint64
	clock clock.Clock
	legs  []leg   // one per route
	deps  [][]int // airport index -> indexes into legs leaving it
	apLat []float64
	apLon []float64
	fleet []plane
	mu    sync.Mutex // guards the plane cursors
}

type leg struct {
	src, dst    int // airport indexes
	dist        float64
	omega       float64 // central angle, radians
	a, b        vec3
	total       float64 // leg duration, seconds
	airborne    float64 // time in the air, seconds
	taxi        float64 // on the ground at each end, seconds
	rampDist    float64 // speed ramp length (30 km, or half a short hop)
	peakSpeed   float64
	rampTime    float64
	cruiseTime  float64
	climbDist   float64 // altitude ramp length (200 km, or half a short hop)
	cruiseAlt   float64
	callsignICA string // airline ICAO code or "SIM"
	country     string
}

// legRef is a leg flown forwards or backwards ("flies back the way it
// came" from an airport with no departures).
type legRef struct {
	leg int
	rev bool
}

type plane struct {
	icao24  string
	start   int     // starting airport index
	origin  float64 // seconds since Anchor when leg 0 starts (<= 0)
	cur     cursor
	hasCurs bool
}

// cursor is the leg a plane is on (or in the turnaround after).
type cursor struct {
	n       int     // leg number
	start   float64 // leg start, seconds since Anchor
	airport int     // where leg n departs
	ref     legRef  // leg n
}

var icaoCodeRe = regexp.MustCompile(`^[A-Z]{3}$`)

// NewSimulator builds the fleet from routes. Codeshare rows must already be
// excluded. It returns ErrNoRoutes when routes is empty.
func NewSimulator(cfg SimConfig, routes []SimRoute) (*Simulator, error) {
	if len(routes) == 0 {
		return nil, ErrNoRoutes
	}
	if cfg.Aircraft < 1 || cfg.Aircraft > 1<<24 {
		return nil, fmt.Errorf("simulator: fleet size %d out of range 1..%d", cfg.Aircraft, 1<<24)
	}
	s := &Simulator{seed: uint64(cfg.Seed), clock: cfg.Clock}
	if s.clock == nil {
		s.clock = clock.Real{}
	}

	// Airports get dense indexes in id order, so the fleet doesn't depend on
	// the order the routes were read in.
	sorted := append([]SimRoute(nil), routes...)
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.SrcID != b.SrcID {
			return a.SrcID < b.SrcID
		}
		if a.DstID != b.DstID {
			return a.DstID < b.DstID
		}
		if a.AirlineICAO != b.AirlineICAO {
			return a.AirlineICAO < b.AirlineICAO
		}
		return a.AirlineCountry < b.AirlineCountry
	})
	index := map[int64]int{}
	airport := func(id int64, lat, lon float64) int {
		if i, ok := index[id]; ok {
			return i
		}
		index[id] = len(s.apLat)
		s.apLat = append(s.apLat, lat)
		s.apLon = append(s.apLon, lon)
		return index[id]
	}
	for _, r := range sorted {
		src := airport(r.SrcID, r.SrcLat, r.SrcLon)
		dst := airport(r.DstID, r.DstLat, r.DstLon)
		s.legs = append(s.legs, s.newLeg(src, dst, r))
	}
	s.deps = make([][]int, len(s.apLat))
	for i, l := range s.legs {
		s.deps[l.src] = append(s.deps[l.src], i)
	}

	// Starting airports are drawn weighted by departures: hubs get more
	// aircraft. cum[i] is the number of departures from airports 0..i.
	cum := make([]int, len(s.deps))
	total := 0
	for i, d := range s.deps {
		total += len(d)
		cum[i] = total
	}
	s.fleet = make([]plane, cfg.Aircraft)
	for i := range s.fleet {
		u := int(s.hash(uint64(i), 0, saltStart) % uint64(total))
		start := sort.SearchInts(cum, u+1)
		s.fleet[i] = plane{
			icao24: s.icao24(uint64(i)),
			start:  start,
			origin: -float64(s.hash(uint64(i), 0, saltOffset) % 86400),
		}
	}
	return s, nil
}

func (s *Simulator) newLeg(src, dst int, r SimRoute) leg {
	l := leg{src: src, dst: dst, a: toVec(r.SrcLat, r.SrcLon), b: toVec(r.DstLat, r.DstLon)}
	l.dist = Distance(r.SrcLat, r.SrcLon, r.DstLat, r.DstLon)
	l.omega = l.dist / EarthRadiusM

	// Speed: constant acceleration from 75 m/s over the ramp, cruise, then
	// the mirror image. A hop shorter than two ramps peaks in the middle.
	l.rampDist = math.Min(SpeedRampM, l.dist/2)
	l.peakSpeed = math.Sqrt(MinSpeedMS*MinSpeedMS + 2*accel*l.rampDist)
	l.rampTime = (l.peakSpeed - MinSpeedMS) / accel
	l.cruiseTime = (l.dist - 2*l.rampDist) / l.peakSpeed
	l.airborne = 2*l.rampTime + l.cruiseTime

	// The leg lasts distance/cruise + 10 min. The slow take-off and landing
	// use part of the 10 min; the rest is taxiing, split between the ends.
	l.total = l.dist/CruiseSpeedMS + extraLegSeconds
	l.taxi = math.Max(0, (l.total-l.airborne)/2)

	l.climbDist = math.Min(ClimbM, l.dist/2)
	l.cruiseAlt = math.Min(MaxCruiseAltM, l.dist/1000*AltPerKmM)

	l.callsignICA = "SIM"
	if icaoCodeRe.MatchString(r.AirlineICAO) {
		l.callsignICA = r.AirlineICAO
	}
	l.country = r.AirlineCountry
	return l
}

// Hash salts keep the different random choices independent.
const (
	saltStart uint64 = iota + 1
	saltOffset
	saltRoute
	saltFlight
	saltICAO
)

// splitmix64 is a tiny, high-quality integer mixer: a deterministic
// stand-in for a random generator, so any choice can be recomputed from its
// inputs alone instead of depending on how many numbers were drawn before.
func splitmix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func (s *Simulator) hash(aircraft, n, salt uint64) uint64 {
	return splitmix64(splitmix64(splitmix64(s.seed^salt*0x632be59bd9b4e019)+aircraft) + n)
}

// icao24 maps the aircraft index to a 24-bit address through a bijection
// keyed by the seed (each step is invertible modulo 2^24), so addresses are
// unique within the fleet and change with the seed.
func (s *Simulator) icao24(i uint64) string {
	const mask = 1<<24 - 1
	k := splitmix64(s.seed ^ saltICAO)
	x := (i ^ k) & mask
	for r := 0; r < 3; r++ {
		x = (x * 0x9e3779) & mask // odd multiplier: invertible mod 2^24
		x ^= x >> 11
		x = (x + (k >> (24 * uint(r%2)))) & mask
	}
	h := strconv.FormatUint(x, 16)
	for len(h) < 6 {
		h = "0" + h
	}
	return h
}

func (s *Simulator) legOf(r legRef) (src, dst int) {
	l := &s.legs[r.leg]
	if r.rev {
		return l.dst, l.src
	}
	return l.src, l.dst
}

// choose picks leg n of plane i, departing from airport ap. prev is leg
// n-1 (unused for n = 0).
func (s *Simulator) choose(i int, n int, ap int, prev legRef) legRef {
	if d := s.deps[ap]; len(d) > 0 {
		return legRef{leg: d[s.hash(uint64(i), uint64(n), saltRoute)%uint64(len(d))]}
	}
	return legRef{leg: prev.leg, rev: !prev.rev} // dead end: fly back
}

// at returns plane i's cursor for time t (seconds since Anchor), walking
// from its cached cursor or, if t is before that, from leg 0.
func (s *Simulator) at(i int, t float64) cursor {
	p := &s.fleet[i]
	if !p.hasCurs || t < p.cur.start {
		ap := p.start
		p.cur = cursor{n: 0, start: p.origin, airport: ap, ref: s.choose(i, 0, ap, legRef{})}
		p.hasCurs = true
	}
	c := p.cur
	for {
		next := c.start + s.legs[c.ref.leg].total + Turnaround.Seconds()
		if t < next {
			break
		}
		_, dst := s.legOf(c.ref)
		c = cursor{n: c.n + 1, start: next, airport: dst, ref: s.choose(i, c.n+1, dst, c.ref)}
	}
	p.cur = c
	return c
}

// Name is "replay".
func (s *Simulator) Name() string { return "replay" }

// Size is the fleet size.
func (s *Simulator) Size() int { return len(s.fleet) }

// Fetch returns the snapshot at the clock's current time.
func (s *Simulator) Fetch(ctx context.Context, area BBox) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	return s.Snapshot(s.clock.Now(), area), nil
}

// Snapshot is the pure function behind Fetch: the aircraft inside area at
// time t (truncated to whole seconds), in fleet order.
func (s *Simulator) Snapshot(t time.Time, area BBox) Snapshot {
	t = t.UTC().Truncate(time.Second)
	secs := t.Sub(Anchor).Seconds()

	s.mu.Lock()
	defer s.mu.Unlock()
	states := make([]State, 0, len(s.fleet)/4)
	for i := range s.fleet {
		st := s.state(i, secs)
		if !area.Contains(st.Lat, st.Lon) {
			continue
		}
		st.ObservedAt = t
		states = append(states, st)
	}
	return Snapshot{ObservedAt: t, States: states}
}

func ptr(v float64) *float64 { return &v }

// state computes plane i at secs since Anchor.
func (s *Simulator) state(i int, secs float64) State {
	p := &s.fleet[i]
	c := s.at(i, secs)
	l := &s.legs[c.ref.leg]
	src, dst := s.legOf(c.ref)
	st := State{
		ICAO24:        p.icao24,
		Callsign:      l.callsignICA + strconv.FormatUint(s.hash(uint64(i), uint64(c.n), saltFlight)%9999+1, 10),
		OriginCountry: l.country,
	}

	e := secs - c.start // time into leg n (negative before leg 0)
	ground := func(ap int) State {
		st.Lat, st.Lon = s.apLat[ap], s.apLon[ap]
		st.OnGround = true
		st.BaroAltitudeM, st.VelocityMS = ptr(0), ptr(0)
		return st
	}
	switch {
	case e < l.taxi:
		return ground(src) // parked before leg 0, or taxiing out
	case e >= l.taxi+l.airborne:
		return ground(dst) // taxiing in, then the turnaround
	}

	// Airborne: distance flown and speed from the speed profile.
	tau := e - l.taxi
	var dist, v float64
	switch {
	case tau < l.rampTime:
		dist, v = MinSpeedMS*tau+accel*tau*tau/2, MinSpeedMS+accel*tau
	case tau < l.rampTime+l.cruiseTime:
		dist, v = l.rampDist+l.peakSpeed*(tau-l.rampTime), l.peakSpeed
	default:
		u := math.Min(tau-l.rampTime-l.cruiseTime, l.rampTime)
		dist = l.rampDist + l.peakSpeed*l.cruiseTime + l.peakSpeed*u - accel*u*u/2
		v = l.peakSpeed - accel*u
	}
	dist = math.Min(math.Max(dist, 0), l.dist)

	// Altitude: linear climb over climbDist, cruise, linear descent.
	alt, vrate := l.cruiseAlt, 0.0
	if l.climbDist > 0 {
		slope := l.cruiseAlt / l.climbDist
		switch {
		case dist < l.climbDist:
			alt, vrate = slope*dist, slope*v
		case dist > l.dist-l.climbDist:
			alt, vrate = slope*(l.dist-dist), -slope*v
		}
	}

	f := 0.0
	if l.dist > 0 {
		f = dist / l.dist
	}
	a, b := l.a, l.b
	if c.ref.rev {
		a, b = b, a
	}
	st.Lat, st.Lon = interpolate(a, b, l.omega, f).latLon()
	dLat, dLon := s.apLat[dst], s.apLon[dst]
	var heading float64
	if l.dist-dist > 1 {
		heading = Bearing(st.Lat, st.Lon, dLat, dLon)
	} else { // at the destination: the direction of arrival
		heading = normDeg(Bearing(dLat, dLon, s.apLat[src], s.apLon[src]) + 180)
	}
	st.BaroAltitudeM, st.VelocityMS = ptr(alt), ptr(v)
	st.HeadingDeg, st.VerticalRateMS = ptr(heading), ptr(vrate)
	return st
}

// Replay is the replay source with lazy fleet building: routes are loaded
// on the first Fetch, and again on later Fetches until a load succeeds
// (so the poller can start before the importer finished). Once built, the
// fleet never changes.
type Replay struct {
	cfg  SimConfig
	load func(ctx context.Context) ([]SimRoute, error)

	mu  sync.Mutex
	sim *Simulator
}

// NewReplay returns a replay source that loads routes with load.
func NewReplay(cfg SimConfig, load func(ctx context.Context) ([]SimRoute, error)) *Replay {
	return &Replay{cfg: cfg, load: load}
}

// Name is "replay".
func (r *Replay) Name() string { return "replay" }

// Fetch builds the fleet if needed, then asks the simulator.
func (r *Replay) Fetch(ctx context.Context, area BBox) (Snapshot, error) {
	sim, err := r.simulator(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	return sim.Fetch(ctx, area)
}

func (r *Replay) simulator(ctx context.Context) (*Simulator, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sim != nil {
		return r.sim, nil
	}
	routes, err := r.load(ctx)
	if err != nil {
		return nil, fmt.Errorf("load routes: %w", err)
	}
	sim, err := NewSimulator(r.cfg, routes)
	if err != nil {
		return nil, err
	}
	r.sim = sim
	return sim, nil
}

// RouteLister is what LoadRoutes needs; *store.Queries satisfies it.
type RouteLister interface {
	ListSimRoutes(ctx context.Context) ([]store.ListSimRoutesRow, error)
}

// LoadRoutes returns a loader for NewReplay that reads the routes table.
func LoadRoutes(db RouteLister) func(ctx context.Context) ([]SimRoute, error) {
	return func(ctx context.Context) ([]SimRoute, error) {
		rows, err := db.ListSimRoutes(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]SimRoute, len(rows))
		for i, r := range rows {
			out[i] = SimRoute{
				SrcID: r.SrcAirportID, DstID: r.DstAirportID,
				SrcLat: r.SrcLat, SrcLon: r.SrcLon, DstLat: r.DstLat, DstLon: r.DstLon,
				AirlineICAO: r.AirlineIcao, AirlineCountry: r.AirlineCountry,
			}
		}
		return out, nil
	}
}
