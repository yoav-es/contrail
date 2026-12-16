// Package model holds the API's response types: the JSON shapes from
// api/openapi.yaml, written as Go structs.
//
// Two rules from the spec are enforced by the types themselves:
//   - Nullable fields are pointers WITHOUT `omitempty`, so a nil pointer is
//     encoded as `null` and the key is always present.
//   - Lists are built with make(...) or []T{}, never left nil, because a nil
//     slice encodes as `null` and the spec wants `[]`.
package model

import "errors"

// ErrNotFound is returned (wrapped) by services when a requested airport or
// airline does not exist. The HTTP layer maps it to 404.
var ErrNotFound = errors.New("not found")

// Page is one page of a paginated list. NextCursor is nil on the last page.
// It is generic: Page[AirportSummary] and Page[AirlineSummary] share it.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// List is an unpaginated list response: {"items": [...]}.
type List[T any] struct {
	Items []T `json:"items"`
}

// Country is an ISO country.
type Country struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Continent string `json:"continent"`
}

// Location is a WGS84 point, rounded to 6 decimals.
type Location struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// AirportSummary is the compact airport used in lists and inside routes.
type AirportSummary struct {
	Ident        string   `json:"ident"`
	IATA         *string  `json:"iata"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Municipality *string  `json:"municipality"`
	CountryCode  string   `json:"country_code"`
	Location     Location `json:"location"`
}

// NearbyAirport adds the distance from the query point. Embedding
// AirportSummary makes encoding/json write its fields at the top level,
// which is exactly the OpenAPI `allOf`.
type NearbyAirport struct {
	AirportSummary
	DistanceKm float64 `json:"distance_km"`
}

// Airport is the full airport detail.
type Airport struct {
	AirportSummary
	ICAO             *string      `json:"icao"`
	Country          Country      `json:"country"`
	RegionCode       *string      `json:"region_code"`
	ElevationFt      *int32       `json:"elevation_ft"`
	ScheduledService bool         `json:"scheduled_service"`
	Stats            AirportStats `json:"stats"`
}

// AirportStats are route counts for one airport.
type AirportStats struct {
	RoutesOut    int64 `json:"routes_out"`
	RoutesIn     int64 `json:"routes_in"`
	Destinations int64 `json:"destinations"`
	Airlines     int64 `json:"airlines"`
}

// AirportRoutes is the response of /airports/{code}/routes.
type AirportRoutes struct {
	Airport AirportSummary `json:"airport"`
	Items   []Destination  `json:"items"`
}

// Destination is one airport pair, with every airline flying it.
type Destination struct {
	Airport    AirportSummary       `json:"airport"`
	DistanceKm float64              `json:"distance_km"`
	Airlines   []DestinationAirline `json:"airlines"`
}

// DestinationAirline is one route row inside a Destination.
type DestinationAirline struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	IATA      *string  `json:"iata"`
	Codeshare bool     `json:"codeshare"`
	Stops     int16    `json:"stops"`
	Equipment []string `json:"equipment"`
}

// AirlineSummary is the compact airline used in lists.
type AirlineSummary struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	IATA        *string `json:"iata"`
	ICAO        *string `json:"icao"`
	CountryCode *string `json:"country_code"`
	Active      bool    `json:"active"`
}

// Airline is the full airline detail. Country is nil (null) when the
// airline has no country.
type Airline struct {
	AirlineSummary
	Alias    *string      `json:"alias"`
	Callsign *string      `json:"callsign"`
	Country  *Country     `json:"country"`
	Stats    AirlineStats `json:"stats"`
}

// AirlineStats are network counts for one airline.
type AirlineStats struct {
	Routes    int64 `json:"routes"`
	Airports  int64 `json:"airports"`
	Countries int64 `json:"countries"`
}

// AirlineRoutes is the response of /airlines/{id}/routes.
type AirlineRoutes struct {
	Airline AirlineSummary `json:"airline"`
	Items   []Route        `json:"items"`
}

// Route is one airline route between two airports.
type Route struct {
	Src        AirportSummary `json:"src"`
	Dst        AirportSummary `json:"dst"`
	DistanceKm float64        `json:"distance_km"`
	Codeshare  bool           `json:"codeshare"`
	Stops      int16          `json:"stops"`
	Equipment  []string       `json:"equipment"`
}
