package httpapi

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/yoav-es/contrail/backend/internal/connections"
	"github.com/yoav-es/contrail/backend/internal/stats"
)

// Limits and defaults from api/openapi.yaml for the M4 endpoints.
const (
	defaultConnectionsLimit = 20
	maxConnectionsLimit     = 50
	defaultMaxStops         = 1
	defaultMaxDetour        = 1.5
	defaultStatsLimit       = 20
	defaultNetworkLimit     = 500
	defaultBucketKm         = 500
)

func listConnections(s ConnectionService) endpoint {
	return func(r *http.Request) (any, error) {
		v := r.URL.Query()
		var (
			p   connections.Params
			err error
		)
		if p.From, err = parseAirportParam(v, "from"); err != nil {
			return nil, err
		}
		if p.To, err = parseAirportParam(v, "to"); err != nil {
			return nil, err
		}
		if p.MaxStops, err = parseInt(v, "max_stops", defaultMaxStops, 0, 2); err != nil {
			return nil, err
		}
		if p.MaxDetour, err = parseFloat(v, "max_detour", false, defaultMaxDetour, 1, 3, false); err != nil {
			return nil, err
		}
		same, err := parseBool(v, "same_airline")
		if err != nil {
			return nil, err
		}
		p.SameAirline = same != nil && *same
		if p.Limit, err = parseLimit(v, defaultConnectionsLimit, maxConnectionsLimit); err != nil {
			return nil, err
		}
		return s.Search(r.Context(), p)
	}
}

func listTopAirports(s StatsService) endpoint {
	return func(r *http.Request) (any, error) {
		v := r.URL.Query()
		by, err := parseEnum(v, "by", stats.AirportMeasures)
		if err != nil {
			return nil, err
		}
		limit, err := parseLimit(v, defaultStatsLimit, stats.MaxTopAirports)
		if err != nil {
			return nil, err
		}
		return s.TopAirports(r.Context(), by, limit)
	}
}

func getDistanceHistogram(s StatsService) endpoint {
	return func(r *http.Request) (any, error) {
		v := r.URL.Query()
		bucket := defaultBucketKm
		if v.Has("bucket_km") {
			raw := v.Get("bucket_km")
			n, err := strconv.Atoi(raw)
			if err != nil || !slices.Contains(stats.BucketSizes, n) {
				return nil, badParam("bucket_km", "must be one of 250, 500, 1000, 2000, got %q", raw)
			}
			bucket = n
		}
		return s.Histogram(r.Context(), bucket)
	}
}

func listCountryStats(s StatsService) endpoint {
	return func(r *http.Request) (any, error) {
		v := r.URL.Query()
		by, err := parseEnum(v, "by", stats.CountryMeasures)
		if err != nil {
			return nil, err
		}
		limit, err := parseLimit(v, defaultStatsLimit, stats.MaxCountries)
		if err != nil {
			return nil, err
		}
		return s.Countries(r.Context(), by, limit)
	}
}

func getNetwork(s StatsService) endpoint {
	return func(r *http.Request) (any, error) {
		limit, err := parseLimit(r.URL.Query(), defaultNetworkLimit, stats.MaxNetwork)
		if err != nil {
			return nil, err
		}
		return s.Network(r.Context(), limit)
	}
}

// parseAirportParam reads a required airport code from the query string.
// Unlike a path code, a missing or malformed one is a 400.
func parseAirportParam(v url.Values, name string) (string, error) {
	if !v.Has(name) {
		return "", badParam(name, "is required")
	}
	s := v.Get(name)
	if !validAirportCode(s) {
		return "", badParam(name, "must be 3 to 10 letters, digits or '-', got %q", s)
	}
	return s, nil
}

// parseInt reads an optional integer in [lo, hi], def when absent.
func parseInt(v url.Values, name string, def, lo, hi int) (int, error) {
	if !v.Has(name) {
		return def, nil
	}
	s := v.Get(name)
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return 0, badParam(name, "must be an integer from %d to %d, got %q", lo, hi, s)
	}
	return n, nil
}

// parseEnum reads an optional value from allowed; the first is the default.
func parseEnum(v url.Values, name string, allowed []string) (string, error) {
	if !v.Has(name) {
		return allowed[0], nil
	}
	s := v.Get(name)
	if !slices.Contains(allowed, s) {
		return "", badParam(name, "must be one of %s, got %q", strings.Join(allowed, ", "), s)
	}
	return s, nil
}
