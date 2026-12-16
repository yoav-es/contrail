// Package connections finds itineraries between two airports with up to two
// stops (docs/specs/connections.md).
//
// The search itself sits behind the Engine interface, with two
// implementations: MemoryEngine walks an adjacency map held in memory, and
// SQLEngine asks PostgreSQL on every request. Service does the parts both
// share: resolving the airport codes, the direct distance, and turning the
// engine's paths into the response with the spec's rounding.
package connections

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// Query is what an engine searches for. The service has already resolved
// the airports and computed the distance cap.
type Query struct {
	FromID, ToID int64
	MaxLegs      int     // max_stops + 1: 1 to 3
	Cap          float64 // max_detour x direct distance, unrounded
	SameAirline  bool
	Limit        int
}

// Path is one itinerary as an engine returns it, before rounding.
type Path struct {
	TotalKm float64 // sum of the unrounded leg distances, left to right
	Legs    []PathLeg
}

// PathLeg is one hop of a Path.
type PathLeg struct {
	Src, Dst model.AirportSummary
	Km       float64
	Airlines []model.LegAirline // by name, then id; only the common ones with SameAirline
}

// Engine finds the best Query.Limit paths, ordered as the spec says: total
// distance, then number of legs, then the airport idents in byte order.
// Both engines must return identical results for the same data.
type Engine interface {
	Name() string // "memory" or "sql", the metric label
	Search(ctx context.Context, q Query) ([]Path, error)
}

// Store is the subset of *store.Queries the service uses.
type Store interface {
	FindAirportByCode(ctx context.Context, code string) (store.FindAirportByCodeRow, error)
	GetAirportDistanceKm(ctx context.Context, arg store.GetAirportDistanceKmParams) (float64, error)
}

// Params are the validated inputs of GET /connections.
type Params struct {
	From, To    string
	MaxStops    int
	MaxDetour   float64
	SameAirline bool
	Limit       int
}

// capEpsilon widens the detour cap by a relative 1e-9 (about a millimetre
// on a long-haul flight). A direct route's distance and the direct distance
// come from the same PostGIS formula, but the slack makes sure float
// rounding never drops the direct route at max_detour=1. Both engines get
// the same cap, so they still agree exactly.
const capEpsilon = 1e-9

// Service answers /connections.
type Service struct {
	db      Store
	engine  Engine
	observe func(engine string, d time.Duration) // search-time metric; may be nil
}

// NewService returns a Service. observe, if not nil, is called with the
// time spent inside engine.Search on every request.
func NewService(db Store, engine Engine, observe func(engine string, d time.Duration)) *Service {
	return &Service{db: db, engine: engine, observe: observe}
}

// Search returns the itineraries from p.From to p.To. Unknown codes give an
// error wrapping model.ErrNotFound; the same airport twice gives one
// wrapping model.ErrInvalid.
func (s *Service) Search(ctx context.Context, p Params) (model.Connections, error) {
	from, err := s.find(ctx, p.From)
	if err != nil {
		return model.Connections{}, err
	}
	to, err := s.find(ctx, p.To)
	if err != nil {
		return model.Connections{}, err
	}
	if from.ID == to.ID {
		return model.Connections{}, fmt.Errorf("from and to are the same airport (%s): %w", from.Ident, model.ErrInvalid)
	}

	direct, err := s.db.GetAirportDistanceKm(ctx, store.GetAirportDistanceKmParams{FromID: from.ID, ToID: to.ID})
	if err != nil {
		return model.Connections{}, fmt.Errorf("direct distance: %w", err)
	}

	start := time.Now()
	paths, err := s.engine.Search(ctx, Query{
		FromID:      from.ID,
		ToID:        to.ID,
		MaxLegs:     p.MaxStops + 1,
		Cap:         p.MaxDetour * direct * (1 + capEpsilon),
		SameAirline: p.SameAirline,
		Limit:       p.Limit,
	})
	if s.observe != nil {
		s.observe(s.engine.Name(), time.Since(start))
	}
	if err != nil {
		return model.Connections{}, fmt.Errorf("%s search: %w", s.engine.Name(), err)
	}

	items := make([]model.Itinerary, 0, len(paths))
	for _, pa := range paths {
		items = append(items, itinerary(pa, direct))
	}
	return model.Connections{
		From:             summaryOf(from),
		To:               summaryOf(to),
		DirectDistanceKm: model.Km(direct),
		Items:            items,
	}, nil
}

// itinerary applies the spec's rounding: distances to 1 decimal, the
// detour factor to 3, both computed from unrounded values.
func itinerary(p Path, direct float64) model.Itinerary {
	legs := make([]model.Leg, 0, len(p.Legs))
	for _, l := range p.Legs {
		legs = append(legs, model.Leg{Src: l.Src, Dst: l.Dst, DistanceKm: model.Km(l.Km), Airlines: l.Airlines})
	}
	detour := 1.0
	if direct > 0 { // two distinct airports at the same spot would divide by zero
		detour = math.Round(p.TotalKm/direct*1000) / 1000
	}
	return model.Itinerary{
		Stops:           len(p.Legs) - 1,
		TotalDistanceKm: model.Km(p.TotalKm),
		DetourFactor:    detour,
		Legs:            legs,
	}
}

func (s *Service) find(ctx context.Context, code string) (store.FindAirportByCodeRow, error) {
	a, err := s.db.FindAirportByCode(ctx, code)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, fmt.Errorf("airport %q %w", code, model.ErrNotFound)
	}
	if err != nil {
		return a, fmt.Errorf("find airport %q: %w", code, err)
	}
	return a, nil
}

func summaryOf(a store.FindAirportByCodeRow) model.AirportSummary {
	return model.SummaryFields{
		Ident: a.Ident, IATA: a.Iata, Name: a.Name, Type: a.Type,
		Municipality: a.Municipality, CountryCode: a.CountryCode, Lat: a.Lat, Lon: a.Lon,
	}.Summary()
}

// comparePaths is the spec's order. The SQL engine sorts the same way in
// SQL; tests use this to check both. It returns <0, 0 or >0, the
// convention of slices.SortFunc and the cmp package.
func comparePaths(a, b Path) int {
	if c := cmp.Compare(a.TotalKm, b.TotalKm); c != 0 {
		return c
	}
	if c := cmp.Compare(len(a.Legs), len(b.Legs)); c != 0 {
		return c
	}
	return slices.Compare(idents(a), idents(b))
}

func idents(p Path) []string {
	out := make([]string, 0, len(p.Legs)+1)
	for i, l := range p.Legs {
		if i == 0 {
			out = append(out, l.Src.Ident)
		}
		out = append(out, l.Dst.Ident)
	}
	return out
}
