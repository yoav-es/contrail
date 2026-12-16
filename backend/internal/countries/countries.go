// Package countries serves the country reference list.
package countries

import (
	"context"
	"fmt"

	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// Store is the subset of *store.Queries this package uses. Declaring it here
// (at the consumer) keeps the dependency small and lets tests pass a fake.
type Store interface {
	ListCountriesWithAirports(ctx context.Context) ([]store.Country, error)
}

// Service lists countries.
type Service struct{ db Store }

// NewService returns a Service reading from db.
func NewService(db Store) *Service { return &Service{db: db} }

// List returns every country with at least one airport, by name.
func (s *Service) List(ctx context.Context) (model.List[model.Country], error) {
	rows, err := s.db.ListCountriesWithAirports(ctx)
	if err != nil {
		return model.List[model.Country]{}, fmt.Errorf("list countries: %w", err)
	}
	items := make([]model.Country, 0, len(rows))
	for _, r := range rows {
		items = append(items, model.Country{Code: r.Code, Name: r.Name, Continent: r.Continent})
	}
	return model.List[model.Country]{Items: items}, nil
}
