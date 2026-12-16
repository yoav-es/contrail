// Package httpapi holds the HTTP layer: routing, parameter validation,
// error mapping and middleware. Data comes from services (internal/airports,
// internal/airlines, internal/countries) through small interfaces.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// Pinger is the one thing the health check needs from the database.
// The interface is defined here, where it is used, not in the db package.
// *pgxpool.Pool satisfies it automatically (Go interfaces are implicit),
// and tests can pass a tiny fake instead of a real database.
type Pinger interface {
	Ping(ctx context.Context) error
}

// NewHandler wires all routes and middleware into one http.Handler.
func NewHandler(db Pinger, svc Services, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()

	// Go 1.22+ patterns: method and path in one string. When two patterns
	// match, the more specific wins, so /airports/nearby beats
	// /airports/{code}, and "GET /" only catches what nothing else does.
	mux.HandleFunc("GET /api/v1/healthz", handleHealthz)
	mux.HandleFunc("GET /api/v1/readyz", handleReadyz(db, log))

	mux.HandleFunc("GET /api/v1/countries", serve(log, listCountries(svc.Countries)))
	mux.HandleFunc("GET /api/v1/airports", serve(log, listAirports(svc.Airports)))
	mux.HandleFunc("GET /api/v1/airports/nearby", serve(log, listAirportsNearby(svc.Airports)))
	mux.HandleFunc("GET /api/v1/airports/{code}", serve(log, getAirport(svc.Airports)))
	mux.HandleFunc("GET /api/v1/airports/{code}/routes", serve(log, listAirportRoutes(svc.Airports)))
	mux.HandleFunc("GET /api/v1/airlines", serve(log, listAirlines(svc.Airlines)))
	mux.HandleFunc("GET /api/v1/airlines/{id}", serve(log, getAirline(svc.Airlines)))
	mux.HandleFunc("GET /api/v1/airlines/{id}/routes", serve(log, listAirlineRoutes(svc.Airlines)))

	// Unknown paths: problem+json 404 instead of the mux's plain-text one.
	// It is "GET /", not "/", so a POST to a known path still gets 405.
	mux.HandleFunc("GET /", serve(log, notFound))

	return recoverPanics(log, logRequests(log, mux))
}

// healthz: the process is up. Never touches the database.
func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz: the process can serve real traffic (database reachable).
// Returns a handler (a closure) so it can capture db and log.
func handleReadyz(db Pinger, log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Derive a context with a deadline from the request's context:
		// if the client disconnects or 2s pass, the ping is cancelled.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		if err := db.Ping(ctx); err != nil {
			log.WarnContext(ctx, "readiness check failed", "err", err)
			writeProblem(w, http.StatusServiceUnavailable, "database unreachable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}
}
