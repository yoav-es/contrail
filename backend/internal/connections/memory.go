package connections

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// Graph is the route network as an adjacency list: airports are nodes,
// distinct (src, dst) pairs are directed edges. It is immutable once built,
// so any number of searches can read it concurrently without locks.
//
// Nodes are addressed by a dense int32 index instead of the airport id, so
// per-node data lives in slices (fast, compact) rather than maps.
type Graph struct {
	index map[int64]int32 // airport id -> node index
	nodes []node
}

type node struct {
	summary  model.AirportSummary
	lat, lon float64 // radians, for the heuristic
	out      []edge
	in       []inEdge // edges arriving here, to find final legs quickly
}

type edge struct {
	to       int32
	km       float64
	airlines []model.LegAirline // by name, then id (the query's order)
}

type inEdge struct {
	from int32
	e    *edge // points into nodes[from].out
}

// GraphStore is what BuildGraph reads.
type GraphStore interface {
	ListGraphAirports(ctx context.Context) ([]store.ListGraphAirportsRow, error)
	ListGraphLegs(ctx context.Context) ([]store.ListGraphLegsRow, error)
}

// BuildGraph loads the whole network.
func BuildGraph(ctx context.Context, db GraphStore) (*Graph, error) {
	airports, err := db.ListGraphAirports(ctx)
	if err != nil {
		return nil, fmt.Errorf("graph airports: %w", err)
	}
	legs, err := db.ListGraphLegs(ctx)
	if err != nil {
		return nil, fmt.Errorf("graph legs: %w", err)
	}

	g := &Graph{index: make(map[int64]int32, len(airports)), nodes: make([]node, len(airports))}
	for i, a := range airports {
		g.index[a.ID] = int32(i)
		g.nodes[i] = node{
			summary: model.SummaryFields{
				Ident: a.Ident, IATA: a.Iata, Name: a.Name, Type: a.Type,
				Municipality: a.Municipality, CountryCode: a.CountryCode, Lat: a.Lat, Lon: a.Lon,
			}.Summary(),
			lat: a.Lat * math.Pi / 180,
			lon: a.Lon * math.Pi / 180,
		}
	}

	// The rows come grouped by (src, dst): consecutive rows of one pair
	// become one edge carrying all their airlines.
	for i := 0; i < len(legs); {
		r := legs[i]
		src, okS := g.index[r.SrcAirportID]
		dst, okD := g.index[r.DstAirportID]
		if !okS || !okD {
			return nil, fmt.Errorf("graph: route %d->%d references an unknown airport", r.SrcAirportID, r.DstAirportID)
		}
		e := edge{to: dst, km: r.DistanceKm}
		for ; i < len(legs) && legs[i].SrcAirportID == r.SrcAirportID && legs[i].DstAirportID == r.DstAirportID; i++ {
			l := legs[i]
			e.airlines = append(e.airlines, model.LegAirline{
				ID: l.AirlineID, Name: l.AirlineName, IATA: model.Text(l.AirlineIata),
				Codeshare: l.Codeshare, Stops: l.Stops,
			})
		}
		g.nodes[src].out = append(g.nodes[src].out, e)
	}
	// Incoming edges point into the out slices, so they are filled in only
	// after every out slice has stopped growing (append may move a slice).
	for from := range g.nodes {
		for k := range g.nodes[from].out {
			e := &g.nodes[from].out[k]
			g.nodes[e.to].in = append(g.nodes[e.to].in, inEdge{from: int32(from), e: e})
		}
	}
	return g, nil
}

// MemoryEngine searches the in-memory Graph of the current data snapshot.
type MemoryEngine struct {
	graph func() *Graph // the current graph, nil until the first snapshot
}

// NewMemoryEngine returns an engine reading the graph that graph() returns.
func NewMemoryEngine(graph func() *Graph) *MemoryEngine { return &MemoryEngine{graph: graph} }

// Name implements Engine.
func (*MemoryEngine) Name() string { return "memory" }

// heuristicFactor scales the spherical great-circle distance down so it is
// never more than the spheroid (WGS84) distance PostGIS uses for the legs;
// the two differ by under 0.7%. That keeps the estimate a true lower bound.
const heuristicFactor = 0.99

// earthRadiusKm is the mean Earth radius.
const earthRadiusKm = 6371.0088

// candidate is a found path in compact form; only the best Limit of them
// are turned into Paths.
type candidate struct {
	nodes  [4]int32 // nodes[0] = from, nodes[n] = to
	edges  [3]*edge
	n      int // number of legs
	total  float64
	common []int64 // with SameAirline: the airlines on every leg
}

// Search implements Engine with a depth-first walk of at most q.MaxLegs
// legs.
//
// Pruning (the A* idea): a partial path that has flown d km and stands at
// airport x needs at least great_circle(x, to) more, because no route is
// shorter than the straight line. If d + that lower bound already exceeds
// the cap, no extension can come back under it, so the branch is cut.
// Because the bound never overestimates (it is "admissible"), no valid
// itinerary is lost.
func (m *MemoryEngine) Search(_ context.Context, q Query) ([]Path, error) {
	g := m.graph()
	if g == nil {
		return nil, model.ErrUnavailable
	}
	from, okF := g.index[q.FromID]
	to, okT := g.index[q.ToID]
	if !okF || !okT {
		return []Path{}, nil // an airport without routes: no path
	}

	// final[x] is the edge x -> to, if there is one. Looking it up replaces
	// scanning every edge out of x on the last leg.
	final := make(map[int32]*edge, len(g.nodes[to].in))
	for _, ie := range g.nodes[to].in {
		final[ie.from] = ie.e
	}

	s := searcher{g: g, q: q, to: to, final: final}
	s.cur.nodes[0] = from
	s.walk(0, 0, nil)

	slices.SortFunc(s.found, func(a, b candidate) int { return s.compare(a, b) })
	out := make([]Path, 0, min(len(s.found), q.Limit))
	for _, c := range s.found[:min(len(s.found), q.Limit)] {
		out = append(out, s.path(c))
	}
	return out, nil
}

type searcher struct {
	g     *Graph
	q     Query
	to    int32
	final map[int32]*edge
	cur   candidate // the path being extended
	found []candidate
}

// walk extends s.cur, which has n legs, flown km and (with SameAirline)
// the airlines common to all its legs (nil = no legs yet).
func (s *searcher) walk(n int, km float64, common []int64) {
	at := s.cur.nodes[n]

	// Finish here: one more leg straight to the destination.
	if e, ok := s.final[at]; ok {
		if total := km + e.km; total <= s.q.Cap {
			c, ok := s.narrow(common, n, e)
			if ok {
				done := s.cur
				done.n = n + 1
				done.nodes[n+1] = s.to
				done.edges[n] = e
				done.total = total
				done.common = c
				s.found = append(s.found, done)
			}
		}
	}

	// Or go via another airport, if a leg remains after that one.
	if n+2 > s.q.MaxLegs {
		return
	}
	for k := range s.g.nodes[at].out {
		e := &s.g.nodes[at].out[k]
		if e.to == s.to || s.visited(e.to, n) {
			continue
		}
		next := km + e.km
		if next+s.lowerBound(e.to) > s.q.Cap {
			continue // pruned: can't get back under the cap from here
		}
		c, ok := s.narrow(common, n, e)
		if !ok {
			continue
		}
		s.cur.nodes[n+1] = e.to
		s.cur.edges[n] = e
		s.walk(n+1, next, c)
	}
}

// narrow intersects the common airlines with those of e. Without
// SameAirline it always succeeds. n is the number of legs before e.
func (s *searcher) narrow(common []int64, n int, e *edge) ([]int64, bool) {
	if !s.q.SameAirline {
		return nil, true
	}
	var out []int64
	for _, a := range e.airlines {
		if n == 0 || slices.Contains(common, a.ID) {
			out = append(out, a.ID)
		}
	}
	return out, len(out) > 0
}

func (s *searcher) visited(x int32, n int) bool {
	return slices.Contains(s.cur.nodes[:n+1], x)
}

// lowerBound is a distance x -> destination that no real path undercuts.
func (s *searcher) lowerBound(x int32) float64 {
	a, b := &s.g.nodes[x], &s.g.nodes[s.to]
	return heuristicFactor * haversineKm(a.lat, a.lon, b.lat, b.lon)
}

func haversineKm(lat1, lon1, lat2, lon2 float64) float64 {
	sinLat := math.Sin((lat2 - lat1) / 2)
	sinLon := math.Sin((lon2 - lon1) / 2)
	h := sinLat*sinLat + math.Cos(lat1)*math.Cos(lat2)*sinLon*sinLon
	return 2 * earthRadiusKm * math.Asin(math.Sqrt(min(h, 1)))
}

// compare orders candidates like comparePaths does Paths.
func (s *searcher) compare(a, b candidate) int {
	if a.total != b.total {
		if a.total < b.total {
			return -1
		}
		return 1
	}
	if a.n != b.n {
		return a.n - b.n
	}
	for i := 1; i < a.n; i++ { // same length: from and to are equal, compare the stops
		x, y := s.g.nodes[a.nodes[i]].summary.Ident, s.g.nodes[b.nodes[i]].summary.Ident
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// path materialises a candidate. The airline slices are shared with the
// graph unless SameAirline filters them; callers must treat them as
// read-only.
func (s *searcher) path(c candidate) Path {
	p := Path{TotalKm: c.total, Legs: make([]PathLeg, c.n)}
	for i := range c.n {
		e := c.edges[i]
		airlines := e.airlines
		if s.q.SameAirline {
			airlines = make([]model.LegAirline, 0, len(c.common))
			for _, a := range e.airlines {
				if slices.Contains(c.common, a.ID) {
					airlines = append(airlines, a)
				}
			}
		}
		p.Legs[i] = PathLeg{
			Src:      s.g.nodes[c.nodes[i]].summary,
			Dst:      s.g.nodes[c.nodes[i+1]].summary,
			Km:       e.km,
			Airlines: airlines,
		}
	}
	return p
}
