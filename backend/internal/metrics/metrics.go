// Package metrics defines the API's Prometheus metrics
// (docs/specs/observability.md) and serves them on their own listener.
//
// Every metric lives in a registry owned by a *Metrics value, not in the
// client library's global default registry. Tests can then create fresh,
// independent sets, and nothing registers itself by import side effect.
//
// All methods work on a nil *Metrics and do nothing. In Go a method can be
// called on a nil pointer receiver; checking for nil inside lets callers
// skip "if m != nil" everywhere (tests simply pass nil).
package metrics

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Unmatched is the route label for requests no API pattern matched.
const Unmatched = "unmatched"

// Metrics holds the registry and the collectors the API updates.
type Metrics struct {
	reg             *prometheus.Registry
	requests        *prometheus.CounterVec
	duration        *prometheus.HistogramVec
	inFlight        prometheus.Gauge
	notModified     *prometheus.CounterVec
	rebuilds        *prometheus.CounterVec
	rebuildDuration prometheus.Histogram
	searchDuration  *prometheus.HistogramVec
}

// latencyBuckets: 1 ms to 5 s, from the spec.
var latencyBuckets = []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5}

// New creates the metrics in a new registry, including the Go runtime and
// process collectors.
func New() *Metrics {
	m := &Metrics{
		reg: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "contrail_http_requests_total",
			Help: "HTTP requests handled, by route pattern, method and status code.",
		}, []string{"route", "method", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "contrail_http_request_duration_seconds",
			Help:    "HTTP request latency by route pattern and method.",
			Buckets: latencyBuckets,
		}, []string{"route", "method"}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "contrail_http_requests_in_flight",
			Help: "HTTP requests being handled now.",
		}),
		notModified: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "contrail_http_not_modified_total",
			Help: "304 Not Modified responses (ETag hits) by route pattern.",
		}, []string{"route"}),
		rebuilds: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "contrail_cache_rebuilds_total",
			Help: "Data snapshot builds, by result (ok, error).",
		}, []string{"result"}),
		rebuildDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "contrail_cache_rebuild_duration_seconds",
			Help:    "Time to build a data snapshot.",
			Buckets: []float64{.01, .05, .1, .25, .5, 1, 2.5, 5, 10, 30},
		}),
		searchDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "contrail_connections_search_duration_seconds",
			Help:    "Time inside the connections search, by engine.",
			Buckets: latencyBuckets,
		}, []string{"engine"}),
	}
	m.reg.MustRegister(
		m.requests, m.duration, m.inFlight, m.notModified,
		m.rebuilds, m.rebuildDuration, m.searchDuration,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	// Start the result series at 0, so a dashboard shows "0 errors"
	// rather than "no data" before the first failure.
	m.rebuilds.WithLabelValues("ok")
	m.rebuilds.WithLabelValues("error")
	return m
}

// Handler serves the registry in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{Registry: m.reg})
}

// Registry exposes the registry, for tests and extra collectors.
func (m *Metrics) Registry() *prometheus.Registry { return m.reg }

// RouteLabel turns a ServeMux pattern into the route label: the path part
// only ("GET /api/v1/airports/{code}" -> "/api/v1/airports/{code}"; the
// method has its own label). No pattern, or the catch-all "GET /", is
// "unmatched". Raw paths never become labels: each distinct label value is
// a new time series, and clients choose paths freely.
func RouteLabel(pattern string) string {
	if _, path, ok := strings.Cut(pattern, " "); ok {
		pattern = path
	}
	if pattern == "" || pattern == "/" {
		return Unmatched
	}
	return pattern
}

// Middleware counts and times every request. It must wrap the ServeMux:
// the mux records the matched pattern in r.Pattern (Go 1.23+) on the same
// *http.Request, so it can be read after next has run.
func (m *Metrics) Middleware(next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.inFlight.Inc()
		defer m.inFlight.Dec()
		start := time.Now()
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		route := RouteLabel(r.Pattern)
		method := methodLabel(r.Method)
		m.requests.WithLabelValues(route, method, strconv.Itoa(rec.status)).Inc()
		m.duration.WithLabelValues(route, method).Observe(time.Since(start).Seconds())
	})
}

// methodLabel keeps the method label bounded too: clients can send any
// token as a method.
func methodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	}
	return "other"
}

// NotModified counts a 304 for the request's route.
func (m *Metrics) NotModified(r *http.Request) {
	if m == nil {
		return
	}
	m.notModified.WithLabelValues(RouteLabel(r.Pattern)).Inc()
}

// CacheRebuild records one snapshot build.
func (m *Metrics) CacheRebuild(err error, d time.Duration) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	m.rebuilds.WithLabelValues(result).Inc()
	m.rebuildDuration.Observe(d.Seconds())
}

// ConnectionsSearch records the time spent in a connections engine.
func (m *Metrics) ConnectionsSearch(engine string, d time.Duration) {
	if m == nil {
		return
	}
	m.searchDuration.WithLabelValues(engine).Observe(d.Seconds())
}

// RegisterCache adds the snapshot gauges. They are GaugeFuncs: Prometheus
// calls the functions at scrape time, so the values are never stale.
func (m *Metrics) RegisterCache(version func() float64, age func() float64) {
	if m == nil {
		return
	}
	m.reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "contrail_cache_data_version",
			Help: "Data version of the current snapshot.",
		}, version),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "contrail_cache_snapshot_age_seconds",
			Help: "Seconds since the current snapshot was built.",
		}, age),
	)
}

// RegisterPool adds the database pool collector.
func (m *Metrics) RegisterPool(pool *pgxpool.Pool) {
	if m == nil {
		return
	}
	m.reg.MustRegister(newPoolCollector(pool.Stat))
}

// statusWriter remembers the status code for the requests counter.
type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (s *statusWriter) WriteHeader(code int) {
	if !s.wroteHeader {
		s.wroteHeader = true
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
