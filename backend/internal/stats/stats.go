// Package stats implements the /stats/* aggregates (docs/specs/stats-cache.md).
//
// There are two ways to answer: Querier runs the SQL on every call, and
// Snapshot holds results precomputed by Build (the data cache keeps one per
// data version). Build calls the Querier with the maximum limits, and a
// Snapshot only slices those lists, so both give the same answers.
package stats

import (
	"context"
	"fmt"

	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// The allowed parameter values and limits, from api/openapi.yaml.
var (
	AirportMeasures = []string{"routes", "destinations", "airlines"}
	CountryMeasures = []string{"routes", "airports", "airlines"}
	BucketSizes     = []int{250, 500, 1000, 2000}
)

// Maximum limits per endpoint.
const (
	MaxTopAirports = 100
	MaxCountries   = 250
	MaxNetwork     = 2000
)

// Store is the subset of *store.Queries this package uses.
type Store interface {
	ListTopAirports(ctx context.Context, arg store.ListTopAirportsParams) ([]store.ListTopAirportsRow, error)
	ListDistanceBuckets(ctx context.Context, bucketKm float64) ([]store.ListDistanceBucketsRow, error)
	GetDistanceSummary(ctx context.Context) (store.GetDistanceSummaryRow, error)
	ListCountryStats(ctx context.Context, arg store.ListCountryStatsParams) ([]store.ListCountryStatsRow, error)
	ListNetworkAirports(ctx context.Context, rowLimit int32) ([]store.ListNetworkAirportsRow, error)
}

// Querier answers every call with SQL.
type Querier struct{ db Store }

// NewQuerier returns a Querier reading from db.
func NewQuerier(db Store) *Querier { return &Querier{db: db} }

// TopAirports ranks airports by a measure (one of AirportMeasures).
func (q *Querier) TopAirports(ctx context.Context, by string, limit int) (model.TopAirports, error) {
	rows, err := q.db.ListTopAirports(ctx, store.ListTopAirportsParams{By: by, RowLimit: int32(limit)})
	if err != nil {
		return model.TopAirports{}, fmt.Errorf("top airports: %w", err)
	}
	items := make([]model.TopAirport, 0, len(rows))
	for _, r := range rows {
		items = append(items, model.TopAirport{
			Airport: model.SummaryFields{
				Ident: r.Ident, IATA: r.Iata, Name: r.Name, Type: r.Type,
				Municipality: r.Municipality, CountryCode: r.CountryCode, Lat: r.Lat, Lon: r.Lon,
			}.Summary(),
			Routes:       r.Routes,
			Destinations: r.Destinations,
			Airlines:     r.Airlines,
		})
	}
	return model.TopAirports{By: by, Items: items}, nil
}

// Histogram counts route rows per distance band of bucketKm.
func (q *Querier) Histogram(ctx context.Context, bucketKm int) (model.DistanceHistogram, error) {
	sum, err := q.db.GetDistanceSummary(ctx)
	if err != nil {
		return model.DistanceHistogram{}, fmt.Errorf("distance summary: %w", err)
	}
	rows, err := q.db.ListDistanceBuckets(ctx, float64(bucketKm))
	if err != nil {
		return model.DistanceHistogram{}, fmt.Errorf("distance buckets: %w", err)
	}

	h := model.DistanceHistogram{
		BucketKm: bucketKm,
		Summary:  model.DistanceSummary{Routes: sum.Routes},
		Items:    []model.DistanceBucket{},
	}
	if sum.Routes == 0 {
		return h, nil // distances stay nil, encoded as null
	}
	h.Summary.MedianKm = ptr(model.Km(sum.MedianKm))
	h.Summary.P90Km = ptr(model.Km(sum.P90Km))
	h.Summary.MaxKm = ptr(model.Km(sum.MaxKm))

	// The query returns only non-empty buckets, in order. Emit every bucket
	// from 0 to the last one, filling the gaps with zeros.
	last := rows[len(rows)-1].Bucket
	h.Items = make([]model.DistanceBucket, 0, last+1)
	next := 0
	for i := int64(0); i <= last; i++ {
		b := model.DistanceBucket{FromKm: i * int64(bucketKm), ToKm: (i + 1) * int64(bucketKm)}
		if next < len(rows) && rows[next].Bucket == i {
			b.Routes = rows[next].Routes
			next++
		}
		h.Items = append(h.Items, b)
	}
	return h, nil
}

// Countries ranks countries by a measure (one of CountryMeasures).
func (q *Querier) Countries(ctx context.Context, by string, limit int) (model.CountryStatsList, error) {
	rows, err := q.db.ListCountryStats(ctx, store.ListCountryStatsParams{By: by, RowLimit: int32(limit)})
	if err != nil {
		return model.CountryStatsList{}, fmt.Errorf("country stats: %w", err)
	}
	items := make([]model.CountryStats, 0, len(rows))
	for _, r := range rows {
		items = append(items, model.CountryStats{
			Country:  model.Country{Code: r.Code, Name: r.Name, Continent: r.Continent},
			Airports: r.Airports,
			Routes:   r.Routes,
			Airlines: r.Airlines,
		})
	}
	return model.CountryStatsList{By: by, Items: items}, nil
}

// Network lists the airports with routes, busiest first.
func (q *Querier) Network(ctx context.Context, limit int) (model.List[model.NetworkAirport], error) {
	rows, err := q.db.ListNetworkAirports(ctx, int32(limit))
	if err != nil {
		return model.List[model.NetworkAirport]{}, fmt.Errorf("network: %w", err)
	}
	items := make([]model.NetworkAirport, 0, len(rows))
	for _, r := range rows {
		items = append(items, model.NetworkAirport{
			Airport: model.SummaryFields{
				Ident: r.Ident, IATA: r.Iata, Name: r.Name, Type: r.Type,
				Municipality: r.Municipality, CountryCode: r.CountryCode, Lat: r.Lat, Lon: r.Lon,
			}.Summary(),
			Routes:       r.Routes,
			Destinations: r.Destinations,
		})
	}
	return model.List[model.NetworkAirport]{Items: items}, nil
}

func ptr[T any](v T) *T { return &v }
