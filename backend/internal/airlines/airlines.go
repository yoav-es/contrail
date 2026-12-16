// Package airlines implements airline search, detail and network queries
// on top of the sqlc queries in internal/store.
package airlines

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/yoav-es/contrail/backend/internal/cursor"
	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// Store is the subset of *store.Queries this package uses.
type Store interface {
	ListAirlines(ctx context.Context, arg store.ListAirlinesParams) ([]store.ListAirlinesRow, error)
	SearchAirlines(ctx context.Context, arg store.SearchAirlinesParams) ([]store.SearchAirlinesRow, error)
	GetAirline(ctx context.Context, id int64) (store.GetAirlineRow, error)
	GetAirlineStats(ctx context.Context, airlineID int64) (store.GetAirlineStatsRow, error)
	ListAirlineRoutes(ctx context.Context, airlineID int64) ([]store.ListAirlineRoutesRow, error)
}

// Service answers airline queries.
type Service struct{ db Store }

// NewService returns a Service reading from db.
func NewService(db Store) *Service { return &Service{db: db} }

// ListParams are the validated inputs of GET /airlines.
type ListParams struct {
	Q       string // trimmed; "" means browse mode
	Country string // "" means any
	Active  *bool  // nil means both
	Limit   int
	Cursor  string // "" means the first page
}

const (
	kindBrowse = "airlines.browse"
	kindSearch = "airlines.search"
)

type browseKey struct {
	NegRoutes int64  `json:"r"`
	Name      string `json:"n"`
	ID        int64  `json:"id"`
}

type searchKey struct {
	Rank  int32   `json:"r"`
	Score float64 `json:"s"`
	ID    int64   `json:"id"`
}

// List returns one page of airlines.
func (s *Service) List(ctx context.Context, p ListParams) (model.Page[model.AirlineSummary], error) {
	if p.Q != "" {
		return s.search(ctx, p)
	}
	return s.browse(ctx, p)
}

func (s *Service) browse(ctx context.Context, p ListParams) (model.Page[model.AirlineSummary], error) {
	arg := store.ListAirlinesParams{
		RowLimit: int32(p.Limit + 1),
		Country:  model.OptText(p.Country),
		Active:   model.OptBool(p.Active),
	}
	if p.Cursor != "" {
		k, err := cursor.Decode[browseKey](kindBrowse, p.Cursor)
		if err != nil {
			return model.Page[model.AirlineSummary]{}, err
		}
		arg.After, arg.AfterNegRoutes, arg.AfterName, arg.AfterID = true, k.NegRoutes, k.Name, k.ID
	}
	rows, err := s.db.ListAirlines(ctx, arg)
	if err != nil {
		return model.Page[model.AirlineSummary]{}, fmt.Errorf("list airlines: %w", err)
	}
	return model.Paginate(rows, p.Limit,
		func(r store.ListAirlinesRow) model.AirlineSummary {
			return summary(r.ID, r.Name, r.Iata, r.Icao, r.CountryCode, r.Active)
		},
		func(r store.ListAirlinesRow) string {
			return cursor.Encode(kindBrowse, browseKey{NegRoutes: r.NegRoutes, Name: r.Name, ID: r.ID})
		}), nil
}

func (s *Service) search(ctx context.Context, p ListParams) (model.Page[model.AirlineSummary], error) {
	arg := store.SearchAirlinesParams{
		RowLimit: int32(p.Limit + 1),
		Q:        p.Q,
		Pattern:  model.ContainsPattern(p.Q),
		Country:  model.OptText(p.Country),
		Active:   model.OptBool(p.Active),
	}
	if p.Cursor != "" {
		k, err := cursor.Decode[searchKey](kindSearch, p.Cursor)
		if err != nil {
			return model.Page[model.AirlineSummary]{}, err
		}
		arg.After, arg.AfterRank, arg.AfterScore, arg.AfterID = true, k.Rank, k.Score, k.ID
	}
	rows, err := s.db.SearchAirlines(ctx, arg)
	if err != nil {
		return model.Page[model.AirlineSummary]{}, fmt.Errorf("search airlines: %w", err)
	}
	return model.Paginate(rows, p.Limit,
		func(r store.SearchAirlinesRow) model.AirlineSummary {
			return summary(r.ID, r.Name, r.Iata, r.Icao, r.CountryCode, r.Active)
		},
		func(r store.SearchAirlinesRow) string {
			return cursor.Encode(kindSearch, searchKey{Rank: r.ExactRank, Score: r.NegScore, ID: r.ID})
		}), nil
}

// Get returns one airline with its stats, or an error wrapping
// model.ErrNotFound.
func (s *Service) Get(ctx context.Context, id int64) (model.Airline, error) {
	a, err := s.find(ctx, id)
	if err != nil {
		return model.Airline{}, err
	}
	st, err := s.db.GetAirlineStats(ctx, id)
	if err != nil {
		return model.Airline{}, fmt.Errorf("airline stats %d: %w", id, err)
	}

	var country *model.Country // stays nil (JSON null) for airlines without a country
	if a.CountryCode.Valid {
		country = &model.Country{
			Code:      a.CountryCode.String,
			Name:      a.CountryName.String,
			Continent: a.CountryContinent.String,
		}
	}
	return model.Airline{
		AirlineSummary: summary(a.ID, a.Name, a.Iata, a.Icao, a.CountryCode, a.Active),
		Alias:          model.Text(a.Alias),
		Callsign:       model.Text(a.Callsign),
		Country:        country,
		Stats:          model.AirlineStats{Routes: st.Routes, Airports: st.Airports, Countries: st.Countries},
	}, nil
}

// Routes returns every route the airline flies.
func (s *Service) Routes(ctx context.Context, id int64) (model.AirlineRoutes, error) {
	a, err := s.find(ctx, id)
	if err != nil {
		return model.AirlineRoutes{}, err
	}
	rows, err := s.db.ListAirlineRoutes(ctx, id)
	if err != nil {
		return model.AirlineRoutes{}, fmt.Errorf("airline routes %d: %w", id, err)
	}
	items := make([]model.Route, 0, len(rows))
	for _, r := range rows {
		items = append(items, model.Route{
			Src: model.SummaryFields{
				Ident: r.SrcIdent, IATA: r.SrcIata, Name: r.SrcName, Type: r.SrcType,
				Municipality: r.SrcMunicipality, CountryCode: r.SrcCountryCode, Lat: r.SrcLat, Lon: r.SrcLon,
			}.Summary(),
			Dst: model.SummaryFields{
				Ident: r.DstIdent, IATA: r.DstIata, Name: r.DstName, Type: r.DstType,
				Municipality: r.DstMunicipality, CountryCode: r.DstCountryCode, Lat: r.DstLat, Lon: r.DstLon,
			}.Summary(),
			DistanceKm: model.Km(r.DistanceKm),
			Codeshare:  r.Codeshare,
			Stops:      r.Stops,
			Equipment:  model.Strings(r.Equipment),
		})
	}
	return model.AirlineRoutes{
		Airline: summary(a.ID, a.Name, a.Iata, a.Icao, a.CountryCode, a.Active),
		Items:   items,
	}, nil
}

func (s *Service) find(ctx context.Context, id int64) (store.GetAirlineRow, error) {
	a, err := s.db.GetAirline(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, fmt.Errorf("airline %d %w", id, model.ErrNotFound)
	}
	if err != nil {
		return a, fmt.Errorf("get airline %d: %w", id, err)
	}
	return a, nil
}

func summary(id int64, name string, iata, icao, country pgtype.Text, active bool) model.AirlineSummary {
	return model.AirlineSummary{
		ID:          id,
		Name:        name,
		IATA:        model.Text(iata),
		ICAO:        model.Text(icao),
		CountryCode: model.Text(country),
		Active:      active,
	}
}
