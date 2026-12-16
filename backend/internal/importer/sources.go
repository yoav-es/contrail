// Package importer loads the static reference data (countries, airports,
// airlines, aircraft types, routes) from OurAirports and OpenFlights into
// PostgreSQL. The behaviour contract is docs/specs/importer.md.
//
// The pipeline is: download -> checksum (maybe skip) -> parse and clean in Go
// -> load in one transaction -> bookkeeping in import_runs / import_issues.
package importer

// Source is one input file: where it lives under the data directory and
// where it is downloaded from.
type Source struct {
	Path string // relative to the data directory; also import_runs.source
	URL  string
}

// The six source paths. They double as import_runs.source values.
const (
	PathCountries   = "ourairports/countries.csv"
	PathAirports    = "ourairports/airports.csv"
	PathAirlines    = "openflights/airlines.dat"
	PathRoutes      = "openflights/routes.dat"
	PathPlanes      = "openflights/planes.dat"
	PathCountryMap  = "openflights/countries.dat"
	ourAirportsBase = "https://davidmegginson.github.io/ourairports-data/"
	openFlightsBase = "https://raw.githubusercontent.com/jpatokal/openflights/master/data/"
)

// DefaultSources returns the real upstream sources, in load order.
func DefaultSources() []Source {
	return []Source{
		{PathCountries, ourAirportsBase + "countries.csv"},
		{PathAirports, ourAirportsBase + "airports.csv"},
		{PathAirlines, openFlightsBase + "airlines.dat"},
		{PathRoutes, openFlightsBase + "routes.dat"},
		{PathPlanes, openFlightsBase + "planes.dat"},
		{PathCountryMap, openFlightsBase + "countries.dat"},
	}
}
