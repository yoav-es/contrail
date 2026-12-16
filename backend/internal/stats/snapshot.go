package stats

import (
	"context"

	"github.com/yoav-es/contrail/backend/internal/model"
)

// Snapshot holds every stats answer for one data version, stored at the
// maximum limit. It is immutable once built: many requests read it at the
// same time without locks, which is only safe because nobody writes to it.
type Snapshot struct {
	top       map[string]model.TopAirports
	histogram map[int]model.DistanceHistogram
	countries map[string]model.CountryStatsList
	network   model.List[model.NetworkAirport]
}

// Build runs every stats query once, at the maximum limits.
func Build(ctx context.Context, q *Querier) (*Snapshot, error) {
	s := &Snapshot{
		top:       make(map[string]model.TopAirports, len(AirportMeasures)),
		histogram: make(map[int]model.DistanceHistogram, len(BucketSizes)),
		countries: make(map[string]model.CountryStatsList, len(CountryMeasures)),
	}
	var err error
	for _, by := range AirportMeasures {
		if s.top[by], err = q.TopAirports(ctx, by, MaxTopAirports); err != nil {
			return nil, err
		}
	}
	for _, b := range BucketSizes {
		if s.histogram[b], err = q.Histogram(ctx, b); err != nil {
			return nil, err
		}
	}
	for _, by := range CountryMeasures {
		if s.countries[by], err = q.Countries(ctx, by, MaxCountries); err != nil {
			return nil, err
		}
	}
	if s.network, err = q.Network(ctx, MaxNetwork); err != nil {
		return nil, err
	}
	return s, nil
}

// The getters below return sub-slices of the stored lists. s[:n] shares
// the backing array instead of copying; that is fine because the result is
// only read (encoded to JSON), never modified.

// TopAirports returns the first limit airports ranked by `by`.
func (s *Snapshot) TopAirports(by string, limit int) model.TopAirports {
	t := s.top[by]
	t.Items = t.Items[:min(limit, len(t.Items))]
	return t
}

// Histogram returns the histogram for bucketKm (one of BucketSizes).
func (s *Snapshot) Histogram(bucketKm int) model.DistanceHistogram {
	return s.histogram[bucketKm]
}

// Countries returns the first limit countries ranked by `by`.
func (s *Snapshot) Countries(by string, limit int) model.CountryStatsList {
	c := s.countries[by]
	c.Items = c.Items[:min(limit, len(c.Items))]
	return c
}

// Network returns the first limit airports of the network overview.
func (s *Snapshot) Network(limit int) model.List[model.NetworkAirport] {
	n := s.network
	n.Items = n.Items[:min(limit, len(n.Items))]
	return n
}
