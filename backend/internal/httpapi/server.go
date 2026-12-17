// Package httpapi holds the HTTP layer: routing, parameter validation,
// error mapping and middleware. Data comes from services (internal/airports,
// internal/airlines, internal/countries) through small interfaces.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/yoav-es/contrail/backend/internal/httpcache"
	"github.com/yoav-es/contrail/backend/internal/metrics"
)

// Pinger is the one thing the health check needs from the database.
// The interface is defined here, where it is used, not in the db package.
// *pgxpool.Pool satisfies it automatically (Go interfaces are implicit),
// and tests can pass a tiny fake instead of a real database.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Option configures NewHandler. This is the "functional options" pattern:
// each Option is a function that sets one field of the private options
// struct, so NewHandler(db, svc, log) keeps working and callers add only
// what they need, e.g. NewHandler(db, svc, log, WithMetrics(m)).
type Option func(*options)

type options struct {
	ready   func(ctx context.Context) error
	etag    func() (string, bool)
	metrics *metrics.Metrics
}

// WithReadiness makes /readyz also wait for ready (for example the first
// data snapshot). ready should return when it is satisfied or ctx ends.
func WithReadiness(ready func(ctx context.Context) error) Option {
	return func(o *options) { o.ready = ready }
}

// WithETag turns on ETag / Cache-Control / 304 handling on every data
// endpoint. current returns the ETag, ok=false while there is none yet.
func WithETag(current func() (etag string, ok bool)) Option {
	return func(o *options) { o.etag = current }
}

// WithMetrics records Prometheus metrics for every request.
func WithMetrics(m *metrics.Metrics) Option {
	return func(o *options) { o.metrics = m }
}

// NewHandler wires all routes and middleware into one http.Handler.
func NewHandler(db Pinger, svc Services, log *slog.Logger, opts ...Option) http.Handler {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	mux := http.NewServeMux()

	// Data endpoints are conditional: ETag on 200, 304 on a match. The
	// health probes and the catch-all 404 are not.
	conditional := func(h http.Handler) http.Handler { return h }
	if o.etag != nil {
		conditional = httpcache.Middleware(o.etag, o.metrics.NotModified)
	}
	data := func(pattern string, h endpoint) {
		mux.Handle(pattern, conditional(serve(log, h)))
	}

	// Go 1.22+ patterns: method and path in one string. When two patterns
	// match, the more specific wins, so /airports/nearby beats
	// /airports/{code}, and "GET /" only catches what nothing else does.
	mux.HandleFunc("GET /api/v1/healthz", handleHealthz)
	mux.HandleFunc("GET /api/v1/readyz", handleReadyz(db, o.ready, log))

	data("GET /api/v1/countries", listCountries(svc.Countries))
	data("GET /api/v1/airports", listAirports(svc.Airports))
	data("GET /api/v1/airports/nearby", listAirportsNearby(svc.Airports))
	data("GET /api/v1/airports/{code}", getAirport(svc.Airports))
	data("GET /api/v1/airports/{code}/routes", listAirportRoutes(svc.Airports))
	data("GET /api/v1/airlines", listAirlines(svc.Airlines))
	data("GET /api/v1/airlines/{id}", getAirline(svc.Airlines))
	data("GET /api/v1/airlines/{id}/routes", listAirlineRoutes(svc.Airlines))
	data("GET /api/v1/connections", listConnections(svc.Connections))
	data("GET /api/v1/stats/airports/top", listTopAirports(svc.Stats))
	data("GET /api/v1/stats/routes/distance-histogram", getDistanceHistogram(svc.Stats))
	data("GET /api/v1/stats/countries", listCountryStats(svc.Stats))
	data("GET /api/v1/stats/network", getNetwork(svc.Stats))

	// Live endpoints: never conditional, never cached. They still pass
	// through the metrics middleware below like every route.
	if svc.Live != nil {
		mux.Handle("GET /api/v1/live/status", noStore(serve(log, getLiveStatus(svc.Live))))
		mux.Handle("GET /api/v1/live/aircraft", noStore(serve(log, listLiveAircraft(svc.Live))))
		mux.Handle("GET /api/v1/live/aircraft/{icao24}/track", noStore(serve(log, getLiveTrack(svc.Live))))
		mux.Handle("GET /api/v1/live/history", noStore(serve(log, getLiveHistory(svc.Live))))
	}
	if svc.Stream != nil {
		mux.Handle("GET /api/v1/live/snapshot", noStore(serve(log, getLiveSnapshot(svc.Stream))))
		mux.Handle("GET "+metrics.StreamRoute, noStore(streamLive(svc.Stream, log, o.metrics)))
	}

	// Unknown paths: problem+json 404 instead of the mux's plain-text one.
	// It is "GET /", not "/", so a POST to a known path still gets 405.
	mux.HandleFunc("GET /", serve(log, notFound))

	// The metrics middleware is outermost so it sees every request, and
	// reads the pattern the mux matched after the request is done.
	return o.metrics.Middleware(recoverPanics(log, logRequests(log, mux)))
}

// healthz: the process is up. Never touches the database.
func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz: the process can serve real traffic (database reachable and, with
// WithReadiness, the first data snapshot built).
// Returns a handler (a closure) so it can capture db and log.
func handleReadyz(db Pinger, ready func(context.Context) error, log *slog.Logger) http.HandlerFunc {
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
		// Waiting (up to the 2s deadline) instead of failing at once means a
		// probe sent just after startup gets 200 as soon as the snapshot is
		// published, not a 503 a few milliseconds too early.
		if ready != nil {
			if err := ready(ctx); err != nil {
				writeProblem(w, http.StatusServiceUnavailable, "data snapshot not built yet")
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}
}
