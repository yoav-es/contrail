package stats

import (
	"context"

	"github.com/yoav-es/contrail/backend/internal/model"
)

// Service answers the stats endpoints from the current snapshot, or with
// SQL on every request when the cache is off (CACHE_ENABLED=false).
type Service struct {
	sql *Querier
	// snapshot returns the current snapshot, or nil before the first one is
	// built. It is a function rather than a *Snapshot field because the
	// snapshot is replaced while the service lives.
	snapshot func() *Snapshot // nil when the cache is off
}

// NewService returns a Service. Pass snapshot=nil to run SQL per request.
func NewService(sql *Querier, snapshot func() *Snapshot) *Service {
	return &Service{sql: sql, snapshot: snapshot}
}

// cached returns the snapshot to answer from. ok=false means "use SQL";
// err is model.ErrUnavailable while the first snapshot is being built.
func (s *Service) cached() (snap *Snapshot, ok bool, err error) {
	if s.snapshot == nil {
		return nil, false, nil
	}
	if snap = s.snapshot(); snap == nil {
		return nil, false, model.ErrUnavailable
	}
	return snap, true, nil
}

// TopAirports: see Querier.TopAirports.
func (s *Service) TopAirports(ctx context.Context, by string, limit int) (model.TopAirports, error) {
	snap, ok, err := s.cached()
	switch {
	case err != nil:
		return model.TopAirports{}, err
	case !ok:
		return s.sql.TopAirports(ctx, by, limit)
	}
	return snap.TopAirports(by, limit), nil
}

// Histogram: see Querier.Histogram.
func (s *Service) Histogram(ctx context.Context, bucketKm int) (model.DistanceHistogram, error) {
	snap, ok, err := s.cached()
	switch {
	case err != nil:
		return model.DistanceHistogram{}, err
	case !ok:
		return s.sql.Histogram(ctx, bucketKm)
	}
	return snap.Histogram(bucketKm), nil
}

// Countries: see Querier.Countries.
func (s *Service) Countries(ctx context.Context, by string, limit int) (model.CountryStatsList, error) {
	snap, ok, err := s.cached()
	switch {
	case err != nil:
		return model.CountryStatsList{}, err
	case !ok:
		return s.sql.Countries(ctx, by, limit)
	}
	return snap.Countries(by, limit), nil
}

// Network: see Querier.Network.
func (s *Service) Network(ctx context.Context, limit int) (model.List[model.NetworkAirport], error) {
	snap, ok, err := s.cached()
	switch {
	case err != nil:
		return model.List[model.NetworkAirport]{}, err
	case !ok:
		return s.sql.Network(ctx, limit)
	}
	return snap.Network(limit), nil
}
