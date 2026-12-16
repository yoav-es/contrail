package httpapi

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Parameter parsing turns raw query strings into typed, validated values.
// Every parser returns a *paramError for bad input; the error mapping in
// errors.go turns that into a 400 whose detail names the parameter.
// Unknown parameters are simply never read, so they are ignored.

type paramError struct {
	name string // the query or path parameter
	msg  string
}

func (e *paramError) Error() string { return e.name + ": " + e.msg }

func badParam(name, format string, args ...any) error {
	return &paramError{name: name, msg: fmt.Sprintf(format, args...)}
}

var (
	countryRe     = regexp.MustCompile(`^[A-Z]{2}$`)
	airportCodeRe = regexp.MustCompile(`^[A-Za-z0-9-]{3,10}$`)
	airportTypes  = []string{"large_airport", "medium_airport", "small_airport", "seaplane_base"}
)

// parseLimit reads `limit`: an integer in [1, maxLimit], def when absent.
func parseLimit(v url.Values, def, maxLimit int) (int, error) {
	if !v.Has("limit") {
		return def, nil
	}
	s := v.Get("limit")
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > maxLimit {
		return 0, badParam("limit", "must be an integer from 1 to %d, got %q", maxLimit, s)
	}
	return n, nil
}

// parseQuery reads `q`: trimmed, 1-100 characters. "" means absent.
func parseQuery(v url.Values) (string, error) {
	if !v.Has("q") {
		return "", nil
	}
	q := strings.TrimSpace(v.Get("q"))
	if n := utf8.RuneCountInString(q); n < 1 || n > 100 {
		return "", badParam("q", "must be 1 to 100 characters after trimming, got %d", n)
	}
	return q, nil
}

// parseCountry reads `country`: an ISO code like "IL". "" means absent.
func parseCountry(v url.Values) (string, error) {
	if !v.Has("country") {
		return "", nil
	}
	s := v.Get("country")
	if !countryRe.MatchString(s) {
		return "", badParam("country", "must be two uppercase letters (ISO 3166-1), got %q", s)
	}
	return s, nil
}

// parseTypes reads the repeatable `type`. Every value must be a known type.
func parseTypes(v url.Values) ([]string, error) {
	types := v["type"] // all values, e.g. ?type=a&type=b
	for _, t := range types {
		if !slices.Contains(airportTypes, t) {
			return nil, badParam("type", "must be one of %s, got %q", strings.Join(airportTypes, ", "), t)
		}
	}
	return types, nil
}

// parseBool reads an optional boolean ("true" or "false"). nil means absent.
func parseBool(v url.Values, name string) (*bool, error) {
	if !v.Has(name) {
		return nil, nil
	}
	switch s := v.Get(name); s {
	case "true":
		b := true
		return &b, nil
	case "false":
		b := false
		return &b, nil
	default:
		return nil, badParam(name, "must be true or false, got %q", s)
	}
}

// parseFloat reads a finite number in [lo, hi]. With required=false, def is
// returned when the parameter is absent. loExclusive makes the lower bound
// strict (radius_km > 0).
func parseFloat(v url.Values, name string, required bool, def, lo, hi float64, loExclusive bool) (float64, error) {
	if !v.Has(name) {
		if required {
			return 0, badParam(name, "is required")
		}
		return def, nil
	}
	s := v.Get(name)
	f, err := strconv.ParseFloat(s, 64)
	tooLow := f < lo || (loExclusive && f == lo)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || tooLow || f > hi {
		lower := "from %g"
		if loExclusive {
			lower = "greater than %g and at most"
		}
		return 0, badParam(name, "must be a number "+lower+" %g, got %q", lo, hi, s)
	}
	return f, nil
}

// parseDirection reads `direction` of /airports/{code}/routes.
// It returns inbound=true for "in"; "out" is the default.
func parseDirection(v url.Values) (inbound bool, err error) {
	if !v.Has("direction") {
		return false, nil
	}
	switch s := v.Get("direction"); s {
	case "out":
		return false, nil
	case "in":
		return true, nil
	default:
		return false, badParam("direction", "must be out or in, got %q", s)
	}
}

// parseAirlineID reads the {id} path segment: a positive int64.
func parseAirlineID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return 0, badParam("id", "must be a positive integer, got %q", s)
	}
	return id, nil
}

// validAirportCode reports whether s can be an airport code at all. A code
// that can't is reported as not found, like any unknown code.
func validAirportCode(s string) bool { return airportCodeRe.MatchString(s) }
