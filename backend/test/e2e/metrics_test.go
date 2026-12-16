package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestMetrics checks the Prometheus endpoint (docs/specs/observability.md,
// "Metrics endpoint" and "Metrics").
func TestMetrics(t *testing.T) {
	_, dsn := startDB(t, testdb.WithFixture("static_small"))
	metricsAddr := freeAddr(t)
	a := newAPI(startAPIEnv(t, dsn, "METRICS_ADDR="+metricsAddr))
	waitReady(t, a)

	t.Run("not_on_api_port", func(t *testing.T) {
		for _, p := range []string{"/metrics", "/api/v1/metrics"} {
			resp, err := a.client.Get(a.base + p)
			if err != nil {
				t.Fatalf("GET %s: %v", p, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("GET %s on the API port: status %d, want 404 (metrics live on METRICS_ADDR only)", p, resp.StatusCode)
			}
		}
	})

	t.Run("route_label_is_the_pattern", func(t *testing.T) {
		for i := 0; i < 3; i++ {
			if r := a.get(t, "/airports/TLV"); r.status != http.StatusOK {
				t.Fatalf("GET /airports/TLV: %d", r.status)
			}
		}
		a.get(t, "/airports/LHR")
		want := map[string]string{"route": "/api/v1/airports/{code}", "method": "GET", "code": "200"}
		var samples []sample
		pollUntil(t, 5*time.Second, "contrail_http_requests_total for /api/v1/airports/{code}", func() bool {
			samples = scrape(t, metricsAddr)
			got := find(samples, "contrail_http_requests_total", want)
			return len(got) == 1 && got[0].value >= 4
		}, func() string { return dumpSeries(samples, "contrail_http_requests_total") })

		for _, s := range samples {
			if !strings.HasPrefix(s.name, "contrail_") {
				continue
			}
			if r, ok := s.labels["route"]; ok && (strings.Contains(r, "TLV") || strings.Contains(r, "LHR") || strings.Contains(r, "?")) {
				t.Errorf("%s has route=%q: a raw path, never allowed as a label", s.name, r)
			}
		}
		// The latency histogram uses the same route label.
		if got := find(samples, "contrail_http_request_duration_seconds_count",
			map[string]string{"route": "/api/v1/airports/{code}", "method": "GET"}); len(got) != 1 || got[0].value < 4 {
			t.Errorf("contrail_http_request_duration_seconds_count for /api/v1/airports/{code}: %v", got)
		}
	})

	t.Run("unmatched", func(t *testing.T) {
		for _, p := range []string{"/no/such/path", "/api/v1/nope-" + fmt.Sprint(time.Now().UnixNano())} {
			resp, err := a.client.Get(a.base + p)
			if err != nil {
				t.Fatalf("GET %s: %v", p, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("GET %s: status %d, want 404", p, resp.StatusCode)
			}
		}
		var samples []sample
		pollUntil(t, 5*time.Second, `contrail_http_requests_total{route="unmatched"}`, func() bool {
			samples = scrape(t, metricsAddr)
			n := 0.0
			for _, s := range find(samples, "contrail_http_requests_total", map[string]string{"route": "unmatched"}) {
				n += s.value
			}
			return n >= 2
		}, func() string { return dumpSeries(samples, "contrail_http_requests_total") })
		for _, s := range find(samples, "contrail_http_requests_total", nil) {
			if strings.Contains(s.labels["route"], "nope") || strings.Contains(s.labels["route"], "no/such") {
				t.Errorf("unmatched path leaked into a label: %v", s.labels)
			}
		}
	})

	t.Run("cache_data_version", func(t *testing.T) {
		got := find(scrape(t, metricsAddr), "contrail_cache_data_version", nil)
		if len(got) != 1 {
			t.Fatalf("contrail_cache_data_version: %d series, want 1", len(got))
		}
		if got[0].value != 0 {
			t.Errorf("contrail_cache_data_version = %v, want 0 (no import_runs in the fixture)", got[0].value)
		}
	})
}

func dumpSeries(samples []sample, name string) string {
	var b strings.Builder
	for _, s := range find(samples, name, nil) {
		fmt.Fprintf(&b, "%s%v %v\n", s.name, s.labels, s.value)
	}
	if b.Len() == 0 {
		return "no " + name + " series"
	}
	return b.String()
}
