// Package app wires the API together: database queries, services and the
// HTTP handler. cmd/api and the integration tests both call NewHandler, so
// the tests exercise exactly the wiring that production runs.
package app

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/airlines"
	"github.com/yoav-es/contrail/backend/internal/airports"
	"github.com/yoav-es/contrail/backend/internal/countries"
	"github.com/yoav-es/contrail/backend/internal/httpapi"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// NewHandler returns the complete API handler backed by pool.
func NewHandler(pool *pgxpool.Pool, log *slog.Logger) http.Handler {
	q := store.New(pool) // *store.Queries satisfies every service's Store interface
	return httpapi.NewHandler(pool, httpapi.Services{
		Countries: countries.NewService(q),
		Airports:  airports.NewService(q),
		Airlines:  airlines.NewService(q),
	}, log)
}
