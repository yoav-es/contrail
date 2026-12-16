package model

import "errors"

// ErrUnavailable is returned (wrapped) when an answer needs the data
// snapshot and the first one is not built yet. The HTTP layer maps it to 503.
var ErrUnavailable = errors.New("data not loaded yet")

// ErrInvalid is returned (wrapped) when the inputs are well-formed but
// cannot be answered, such as the same airport as origin and destination.
// The HTTP layer maps it to 400.
var ErrInvalid = errors.New("invalid request")

// Connections is the response of /connections.
type Connections struct {
	From             AirportSummary `json:"from"`
	To               AirportSummary `json:"to"`
	DirectDistanceKm float64        `json:"direct_distance_km"`
	Items            []Itinerary    `json:"items"`
}

// Itinerary is one path from `from` to `to`.
type Itinerary struct {
	Stops           int     `json:"stops"`
	TotalDistanceKm float64 `json:"total_distance_km"`
	DetourFactor    float64 `json:"detour_factor"`
	Legs            []Leg   `json:"legs"`
}

// Leg is one hop of an itinerary, with the airlines that fly it.
type Leg struct {
	Src        AirportSummary `json:"src"`
	Dst        AirportSummary `json:"dst"`
	DistanceKm float64        `json:"distance_km"`
	Airlines   []LegAirline   `json:"airlines"`
}

// LegAirline is one route row on a leg.
type LegAirline struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	IATA      *string `json:"iata"`
	Codeshare bool    `json:"codeshare"`
	Stops     int16   `json:"stops"`
}

// TopAirports is the response of /stats/airports/top.
type TopAirports struct {
	By    string       `json:"by"`
	Items []TopAirport `json:"items"`
}

// TopAirport is one ranked airport.
type TopAirport struct {
	Airport      AirportSummary `json:"airport"`
	Routes       int64          `json:"routes"`
	Destinations int64          `json:"destinations"`
	Airlines     int64          `json:"airlines"`
}

// DistanceHistogram is the response of /stats/routes/distance-histogram.
type DistanceHistogram struct {
	BucketKm int              `json:"bucket_km"`
	Summary  DistanceSummary  `json:"summary"`
	Items    []DistanceBucket `json:"items"`
}

// DistanceSummary describes all route distances. The distances are null
// when there are no routes.
type DistanceSummary struct {
	Routes   int64    `json:"routes"`
	MedianKm *float64 `json:"median_km"`
	P90Km    *float64 `json:"p90_km"`
	MaxKm    *float64 `json:"max_km"`
}

// DistanceBucket counts the routes in [FromKm, ToKm).
type DistanceBucket struct {
	FromKm int64 `json:"from_km"`
	ToKm   int64 `json:"to_km"`
	Routes int64 `json:"routes"`
}

// CountryStatsList is the response of /stats/countries.
type CountryStatsList struct {
	By    string         `json:"by"`
	Items []CountryStats `json:"items"`
}

// CountryStats are the counts for one country.
type CountryStats struct {
	Country  Country `json:"country"`
	Airports int64   `json:"airports"`
	Routes   int64   `json:"routes"`
	Airlines int64   `json:"airlines"`
}

// NetworkAirport is one point of the globe overview (/stats/network).
type NetworkAirport struct {
	Airport      AirportSummary `json:"airport"`
	Routes       int64          `json:"routes"`
	Destinations int64          `json:"destinations"`
}
