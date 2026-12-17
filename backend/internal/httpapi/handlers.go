package httpapi

import (
	"context"
	"fmt"
	"net/http"

	"github.com/yoav-es/contrail/backend/internal/airlines"
	"github.com/yoav-es/contrail/backend/internal/airports"
	"github.com/yoav-es/contrail/backend/internal/connections"
	"github.com/yoav-es/contrail/backend/internal/model"
)

// The interfaces below are what the handlers need from the services,
// declared here where they are used. *airports.Service etc. satisfy them
// without saying so, and handler tests can pass small fakes instead.

// CountryService lists countries.
type CountryService interface {
	List(ctx context.Context) (model.List[model.Country], error)
}

// AirportService answers airport queries.
type AirportService interface {
	List(ctx context.Context, p airports.ListParams) (model.Page[model.AirportSummary], error)
	Nearby(ctx context.Context, p airports.NearbyParams) (model.List[model.NearbyAirport], error)
	Get(ctx context.Context, code string) (model.Airport, error)
	Routes(ctx context.Context, code string, inbound bool) (model.AirportRoutes, error)
}

// AirlineService answers airline queries.
type AirlineService interface {
	List(ctx context.Context, p airlines.ListParams) (model.Page[model.AirlineSummary], error)
	Get(ctx context.Context, id int64) (model.Airline, error)
	Routes(ctx context.Context, id int64) (model.AirlineRoutes, error)
}

// ConnectionService answers /connections.
type ConnectionService interface {
	Search(ctx context.Context, p connections.Params) (model.Connections, error)
}

// StatsService answers /stats/*.
type StatsService interface {
	TopAirports(ctx context.Context, by string, limit int) (model.TopAirports, error)
	Histogram(ctx context.Context, bucketKm int) (model.DistanceHistogram, error)
	Countries(ctx context.Context, by string, limit int) (model.CountryStatsList, error)
	Network(ctx context.Context, limit int) (model.List[model.NetworkAirport], error)
}

// Services bundles the data services the handlers call.
type Services struct {
	Countries   CountryService
	Airports    AirportService
	Airlines    AirlineService
	Connections ConnectionService
	Stats       StatsService
	Live        LiveService // nil leaves /live/* unrouted (handler tests)
	Stream      LiveStream  // nil leaves /live/stream and /live/snapshot unrouted
}

// Page sizes from the spec.
const (
	defaultPageLimit   = 50
	maxLimit           = 200
	defaultNearbyLimit = 20
	defaultRadiusKm    = 100
	maxRadiusKm        = 1000
)

// Each handler: parse and validate, call one service method, return.

func listCountries(s CountryService) endpoint {
	return func(r *http.Request) (any, error) {
		return s.List(r.Context())
	}
}

func listAirports(s AirportService) endpoint {
	return func(r *http.Request) (any, error) {
		v := r.URL.Query()
		var (
			p   = airports.ListParams{Cursor: v.Get("cursor")}
			err error
		)
		if p.Q, err = parseQuery(v); err != nil {
			return nil, err
		}
		if p.Country, err = parseCountry(v); err != nil {
			return nil, err
		}
		if p.Types, err = parseTypes(v); err != nil {
			return nil, err
		}
		if p.HasRoutes, err = parseBool(v, "has_routes"); err != nil {
			return nil, err
		}
		if p.Limit, err = parseLimit(v, defaultPageLimit, maxLimit); err != nil {
			return nil, err
		}
		return s.List(r.Context(), p)
	}
}

func listAirportsNearby(s AirportService) endpoint {
	return func(r *http.Request) (any, error) {
		v := r.URL.Query()
		var (
			p   airports.NearbyParams
			err error
		)
		if p.Lat, err = parseFloat(v, "lat", true, 0, -90, 90, false); err != nil {
			return nil, err
		}
		if p.Lon, err = parseFloat(v, "lon", true, 0, -180, 180, false); err != nil {
			return nil, err
		}
		if p.RadiusKm, err = parseFloat(v, "radius_km", false, defaultRadiusKm, 0, maxRadiusKm, true); err != nil {
			return nil, err
		}
		if p.Types, err = parseTypes(v); err != nil {
			return nil, err
		}
		if p.Limit, err = parseLimit(v, defaultNearbyLimit, maxLimit); err != nil {
			return nil, err
		}
		return s.Nearby(r.Context(), p)
	}
}

func getAirport(s AirportService) endpoint {
	return func(r *http.Request) (any, error) {
		code := r.PathValue("code")
		if !validAirportCode(code) {
			return nil, airportNotFound(code)
		}
		return s.Get(r.Context(), code)
	}
}

func listAirportRoutes(s AirportService) endpoint {
	return func(r *http.Request) (any, error) {
		code := r.PathValue("code")
		inbound, err := parseDirection(r.URL.Query())
		if err != nil {
			return nil, err
		}
		if !validAirportCode(code) {
			return nil, airportNotFound(code)
		}
		return s.Routes(r.Context(), code, inbound)
	}
}

func listAirlines(s AirlineService) endpoint {
	return func(r *http.Request) (any, error) {
		v := r.URL.Query()
		var (
			p   = airlines.ListParams{Cursor: v.Get("cursor")}
			err error
		)
		if p.Q, err = parseQuery(v); err != nil {
			return nil, err
		}
		if p.Country, err = parseCountry(v); err != nil {
			return nil, err
		}
		if p.Active, err = parseBool(v, "active"); err != nil {
			return nil, err
		}
		if p.Limit, err = parseLimit(v, defaultPageLimit, maxLimit); err != nil {
			return nil, err
		}
		return s.List(r.Context(), p)
	}
}

func getAirline(s AirlineService) endpoint {
	return func(r *http.Request) (any, error) {
		id, err := parseAirlineID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.Get(r.Context(), id)
	}
}

func listAirlineRoutes(s AirlineService) endpoint {
	return func(r *http.Request) (any, error) {
		id, err := parseAirlineID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.Routes(r.Context(), id)
	}
}

// notFound is the catch-all for unknown paths, so they get problem+json too.
func notFound(r *http.Request) (any, error) {
	return nil, fmt.Errorf("no endpoint at %s: %w", r.URL.Path, model.ErrNotFound)
}

// airportNotFound matches the services' message: airport "XYZ" not found.
func airportNotFound(code string) error {
	return fmt.Errorf("airport %q %w", code, model.ErrNotFound)
}
