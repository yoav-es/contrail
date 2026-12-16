package metrics

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestRouteLabel(t *testing.T) {
	tests := map[string]string{
		"GET /api/v1/airports/{code}": "/api/v1/airports/{code}",
		"/api/v1/healthz":             "/api/v1/healthz",
		"GET /":                       Unmatched,
		"":                            Unmatched,
	}
	for in, want := range tests {
		if got := RouteLabel(in); got != want {
			t.Errorf("RouteLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

// The cardinality rule: labels come from the mux pattern, so many raw
// paths collapse into one series, and anything unmatched is "unmatched".
func TestMiddlewareLabels(t *testing.T) {
	m := New()
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	mux.HandleFunc("GET /api/v1/airports/{code}", ok)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	h := m.Middleware(mux)

	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/airports/TLV"},
		{http.MethodGet, "/api/v1/airports/LHR"},
		{http.MethodGet, "/api/v1/airports/zzz-unknown"},
		{http.MethodGet, "/no/such/path?x=1"},            // caught by "GET /"
		{http.MethodPost, "/api/v1/airports/TLV"},        // 405 from the mux, no pattern
		{"BREW", "/api/v1/airports/TLV"},                 // odd method
		{http.MethodGet, "/" + strings.Repeat("a", 100)}, // caught by "GET /"
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(req.method, req.path, nil))
	}

	if got := testutil.ToFloat64(m.requests.WithLabelValues("/api/v1/airports/{code}", "GET", "200")); got != 3 {
		t.Errorf("airport route count = %v, want 3", got)
	}
	if got := testutil.ToFloat64(m.requests.WithLabelValues(Unmatched, "GET", "404")); got != 2 {
		t.Errorf("unmatched GET count = %v, want 2", got)
	}
	if got := testutil.ToFloat64(m.requests.WithLabelValues(Unmatched, "POST", "405")); got != 1 {
		t.Errorf("unmatched POST count = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.requests.WithLabelValues(Unmatched, "other", "405")); got != 1 {
		t.Errorf("odd method count = %v, want 1", got)
	}
	// Exactly the four series above, whatever the raw paths were.
	if n := testutil.CollectAndCount(m.requests); n != 4 {
		t.Errorf("requests_total has %d series, want 4", n)
	}
	if got := testutil.ToFloat64(m.inFlight); got != 0 {
		t.Errorf("in flight = %v after all requests", got)
	}
}

func TestNilMetricsIsNoop(t *testing.T) {
	var m *Metrics
	m.CacheRebuild(errors.New("x"), time.Second)
	m.ConnectionsSearch("memory", time.Second)
	m.NotModified(httptest.NewRequest(http.MethodGet, "/", nil))
	h := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusTeapot {
		t.Errorf("status %d", rec.Code)
	}
}

func TestHandlerExposesNames(t *testing.T) {
	m := New()
	m.RegisterCache(func() float64 { return 7 }, func() float64 { return 1.5 })
	m.CacheRebuild(nil, 10*time.Millisecond)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, name := range []string{
		"contrail_cache_data_version 7",
		"contrail_cache_snapshot_age_seconds 1.5",
		`contrail_cache_rebuilds_total{result="ok"} 1`,
		`contrail_cache_rebuilds_total{result="error"} 0`,
		"go_goroutines",
	} {
		if !strings.Contains(body, name) {
			t.Errorf("metrics output lacks %q", name)
		}
	}
}
