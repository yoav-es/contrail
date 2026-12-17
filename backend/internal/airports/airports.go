// Package airports implements airport search, nearby lookup, detail and
// destinations on top of the sqlc queries in internal/store.
//
// The service trusts its inputs: the HTTP layer has already validated
// ranges and enums. It owns what the HTTP layer can't know: how sort keys
// become cursors, and how rows become response objects.
package airports

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/yoav-es/contrail/backend/internal/cursor"
	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// Store is the subset of *store.Queries this package uses.
type Store interface {
	ListAirports(ctx context.Context, arg store.ListAirportsParams) ([]store.ListAirportsRow, error)
	CountAirportMatches(ctx context.Context, arg store.CountAirportMatchesParams) (int32, error)
	SearchAirports(ctx context.Context, arg store.SearchAirportsParams) ([]store.SearchAirportsRow, error)
	SearchAirportsBroad(ctx context.Context, arg store.SearchAirportsBroadParams) ([]store.SearchAirportsBroadRow, error)
	ListAirportsNearby(ctx context.Context, arg store.ListAirportsNearbyParams) ([]store.ListAirportsNearbyRow, error)
	FindAirportByCode(ctx context.Context, code string) (store.FindAirportByCodeRow, error)
	GetAirportStats(ctx context.Context, airportID int64) (store.GetAirportStatsRow, error)
	ListAirportDestinations(ctx context.Context, arg store.ListAirportDestinationsParams) ([]store.ListAirportDestinationsRow, error)
}

// BroadMatches is the number of substring matches from which search
// switches from SearchAirports (score every match, then sort) to
// SearchAirportsBroad (walk the GiST indexes nearest-first). Both return
// the same page, so this only affects speed. Measured through the API on
// the full dataset: the plain query grows with the matches (~20 ms at
// 800-1,500), the broad one stays at a fairly flat 18-25 ms.
// See docs/specs/api-static.md, "Search performance".
const BroadMatches = 800

// Service answers airport queries.
type Service struct{ db Store }

// NewService returns a Service reading from db.
func NewService(db Store) *Service { return &Service{db: db} }

// ListParams are the validated inputs of GET /airports.
type ListParams struct {
	Q         string   // trimmed; "" means browse mode
	Country   string   // "" means any
	Types     []string // empty means any
	HasRoutes *bool    // nil means either
	Limit     int
	Cursor    string // "" means the first page
}

// Cursor kinds: the sort key differs between browse and search, so a cursor
// from one mode is rejected in the other.
const (
	kindBrowse = "airports.browse"
	kindSearch = "airports.search"
)

type browseKey struct {
	Rank int32  `json:"r"`
	Name string `json:"n"`
	ID   int64  `json:"id"`
}

type searchKey struct {
	Rank  int32   `json:"r"`
	Score float64 `json:"s"`
	ID    int64   `json:"id"`
}

// List returns one page of airports.
func (s *Service) List(ctx context.Context, p ListParams) (model.Page[model.AirportSummary], error) {
	if p.Q != "" {
		return s.search(ctx, p)
	}
	return s.browse(ctx, p)
}

func (s *Service) browse(ctx context.Context, p ListParams) (model.Page[model.AirportSummary], error) {
	arg := store.ListAirportsParams{
		RowLimit:  int32(p.Limit + 1), // one extra row tells us if there is a next page
		Country:   model.OptText(p.Country),
		Types:     model.Strings(p.Types),
		HasRoutes: model.OptBool(p.HasRoutes),
	}
	if p.Cursor != "" {
		k, err := cursor.Decode[browseKey](kindBrowse, p.Cursor)
		if err != nil {
			return model.Page[model.AirportSummary]{}, err
		}
		arg.After, arg.AfterRank, arg.AfterName, arg.AfterID = true, k.Rank, k.Name, k.ID
	}
	rows, err := s.db.ListAirports(ctx, arg)
	if err != nil {
		return model.Page[model.AirportSummary]{}, fmt.Errorf("list airports: %w", err)
	}
	return model.Paginate(rows, p.Limit,
		func(r store.ListAirportsRow) model.AirportSummary {
			return model.SummaryFields{
				Ident: r.Ident, IATA: r.Iata, Name: r.Name, Type: r.Type,
				Municipality: r.Municipality, CountryCode: r.CountryCode, Lat: r.Lat, Lon: r.Lon,
			}.Summary()
		},
		func(r store.ListAirportsRow) string {
			return cursor.Encode(kindBrowse, browseKey{Rank: r.TypeRank, Name: r.Name, ID: r.ID})
		}), nil
}

func (s *Service) search(ctx context.Context, p ListParams) (model.Page[model.AirportSummary], error) {
	arg := store.SearchAirportsParams{
		RowLimit:  int32(p.Limit + 1),
		Q:         p.Q,
		Pattern:   model.ContainsPattern(p.Q),
		Country:   model.OptText(p.Country),
		Types:     model.Strings(p.Types),
		HasRoutes: model.OptBool(p.HasRoutes),
	}
	if p.Cursor != "" {
		k, err := cursor.Decode[searchKey](kindSearch, p.Cursor)
		if err != nil {
			return model.Page[model.AirportSummary]{}, err
		}
		arg.After, arg.AfterRank, arg.AfterScore, arg.AfterID = true, k.Rank, k.Score, k.ID
	}
	rows, err := s.searchRows(ctx, arg)
	if err != nil {
		return model.Page[model.AirportSummary]{}, err
	}
	return model.Paginate(rows, p.Limit,
		func(r store.SearchAirportsRow) model.AirportSummary {
			return model.SummaryFields{
				Ident: r.Ident, IATA: r.Iata, Name: r.Name, Type: r.Type,
				Municipality: r.Municipality, CountryCode: r.CountryCode, Lat: r.Lat, Lon: r.Lon,
			}.Summary()
		},
		func(r store.SearchAirportsRow) string {
			return cursor.Encode(kindSearch, searchKey{Rank: r.ExactRank, Score: r.NegScore, ID: r.ID})
		}), nil
}

// searchRows runs whichever search query is faster for this term: a cheap
// capped count first, then the plain or the broad query. Both return the
// same rows in the same order, so the caller can't tell which one ran.
func (s *Service) searchRows(ctx context.Context, arg store.SearchAirportsParams) ([]store.SearchAirportsRow, error) {
	n, err := s.db.CountAirportMatches(ctx, store.CountAirportMatchesParams{
		Pattern: arg.Pattern, Country: arg.Country, Types: arg.Types,
		HasRoutes: arg.HasRoutes, Cap: BroadMatches,
	})
	if err != nil {
		return nil, fmt.Errorf("count airport matches: %w", err)
	}
	if n < BroadMatches {
		rows, err := s.db.SearchAirports(ctx, arg)
		if err != nil {
			return nil, fmt.Errorf("search airports: %w", err)
		}
		return rows, nil
	}
	// The two generated types have identical fields, so Go converts between
	// them directly: one set of params, one row type for the caller.
	broad, err := s.db.SearchAirportsBroad(ctx, store.SearchAirportsBroadParams(arg))
	if err != nil {
		return nil, fmt.Errorf("search airports (broad): %w", err)
	}
	rows := make([]store.SearchAirportsRow, len(broad))
	for i, r := range broad {
		rows[i] = store.SearchAirportsRow(r)
	}
	return rows, nil
}

// NearbyParams are the validated inputs of GET /airports/nearby.
type NearbyParams struct {
	Lat, Lon, RadiusKm float64
	Types              []string
	Limit              int
}

// Nearby returns airports within RadiusKm of a point, nearest first.
func (s *Service) Nearby(ctx context.Context, p NearbyParams) (model.List[model.NearbyAirport], error) {
	rows, err := s.db.ListAirportsNearby(ctx, store.ListAirportsNearbyParams{
		Lat:      p.Lat,
		Lon:      p.Lon,
		RadiusM:  p.RadiusKm * 1000,
		Types:    model.Strings(p.Types),
		RowLimit: int32(p.Limit),
	})
	if err != nil {
		return model.List[model.NearbyAirport]{}, fmt.Errorf("nearby airports: %w", err)
	}
	items := make([]model.NearbyAirport, 0, len(rows))
	for _, r := range rows {
		items = append(items, model.NearbyAirport{
			AirportSummary: model.SummaryFields{
				Ident: r.Ident, IATA: r.Iata, Name: r.Name, Type: r.Type,
				Municipality: r.Municipality, CountryCode: r.CountryCode, Lat: r.Lat, Lon: r.Lon,
			}.Summary(),
			DistanceKm: model.Km(r.DistanceKm),
		})
	}
	return model.List[model.NearbyAirport]{Items: items}, nil
}

// Get returns the full detail of the airport with the given IATA, ident or
// ICAO code. It returns an error wrapping model.ErrNotFound if none matches.
func (s *Service) Get(ctx context.Context, code string) (model.Airport, error) {
	a, err := s.find(ctx, code)
	if err != nil {
		return model.Airport{}, err
	}
	st, err := s.db.GetAirportStats(ctx, a.ID)
	if err != nil {
		return model.Airport{}, fmt.Errorf("airport stats %q: %w", code, err)
	}
	return model.Airport{
		AirportSummary:   summaryOf(a),
		ICAO:             model.Text(a.Icao),
		Country:          model.Country{Code: a.CountryCode, Name: a.CountryName, Continent: a.CountryContinent},
		RegionCode:       model.Text(a.RegionCode),
		ElevationFt:      model.Int4(a.ElevationFt),
		ScheduledService: a.ScheduledService,
		Stats: model.AirportStats{
			RoutesOut:    st.RoutesOut,
			RoutesIn:     st.RoutesIn,
			Destinations: st.Destinations,
			Airlines:     st.Airlines,
		},
	}, nil
}

// Routes returns the airports served from (inbound=false) or to
// (inbound=true) the given airport, one entry per airport pair.
func (s *Service) Routes(ctx context.Context, code string, inbound bool) (model.AirportRoutes, error) {
	a, err := s.find(ctx, code)
	if err != nil {
		return model.AirportRoutes{}, err
	}
	rows, err := s.db.ListAirportDestinations(ctx, store.ListAirportDestinationsParams{
		Inbound:   inbound,
		AirportID: a.ID,
	})
	if err != nil {
		return model.AirportRoutes{}, fmt.Errorf("airport routes %q: %w", code, err)
	}

	// The query returns one row per route, already in the final order with
	// the rows of each airport pair adjacent. Group them in one pass.
	items := []model.Destination{}
	var lastID int64
	for _, r := range rows {
		if len(items) == 0 || r.OtherID != lastID {
			lastID = r.OtherID
			items = append(items, model.Destination{
				Airport: model.SummaryFields{
					Ident: r.Ident, IATA: r.Iata, Name: r.Name, Type: r.Type,
					Municipality: r.Municipality, CountryCode: r.CountryCode, Lat: r.Lat, Lon: r.Lon,
				}.Summary(),
				DistanceKm: model.Km(r.DistanceKm),
				Airlines:   make([]model.DestinationAirline, 0, r.AirlineCount),
			})
		}
		d := &items[len(items)-1]
		d.Airlines = append(d.Airlines, model.DestinationAirline{
			ID:        r.AirlineID,
			Name:      r.AirlineName,
			IATA:      model.Text(r.AirlineIata),
			Codeshare: r.Codeshare,
			Stops:     r.Stops,
			Equipment: model.Strings(r.Equipment),
		})
	}
	return model.AirportRoutes{Airport: summaryOf(a), Items: items}, nil
}

func (s *Service) find(ctx context.Context, code string) (store.FindAirportByCodeRow, error) {
	a, err := s.db.FindAirportByCode(ctx, code)
	if errors.Is(err, pgx.ErrNoRows) {
		// Reads as: airport "XYZ" not found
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
