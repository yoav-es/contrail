package e2e

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestStats checks the four /stats/* endpoints (docs/specs/stats-cache.md)
// against the static_small fixture, with the cache on (default) and off:
// the answers must be the same.
func TestStats(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	for _, mode := range []struct{ name, env string }{
		{"cache_on", "CACHE_ENABLED=true"},
		{"cache_off", "CACHE_ENABLED=false"},
	} {
		a := newAPI(startAPIEnv(t, dsn, mode.env))
		waitReady(t, a)
		t.Run(mode.name+"/airports_top", func(t *testing.T) { testStatsTopAirports(t, a) })
		t.Run(mode.name+"/histogram", func(t *testing.T) { testStatsHistogram(t, a, pool) })
		t.Run(mode.name+"/countries", func(t *testing.T) { testStatsCountries(t, a) })
		t.Run(mode.name+"/network", func(t *testing.T) { testStatsNetwork(t, a) })
		t.Run(mode.name+"/errors", func(t *testing.T) { testStatsErrors(t, a) })
	}
}

// TestStatsEmpty checks the stats on a database with no data at all.
func TestStatsEmpty(t *testing.T) {
	_, dsn := startDB(t)
	a := newAPI(startAPI(t, dsn))
	waitReady(t, a)

	var h histogram
	a.ok(t, "/stats/routes/distance-histogram", "/stats/routes/distance-histogram", &h)
	if h.Summary.Routes != 0 || h.Summary.MedianKm != nil || h.Summary.P90Km != nil || h.Summary.MaxKm != nil {
		t.Errorf("empty histogram summary %+v; spec: routes 0 and the three distances null", h.Summary)
	}
	m := a.raw(t, "/stats/routes/distance-histogram", "/stats/routes/distance-histogram")
	if items, ok := m["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("empty histogram items %v, want []", m["items"])
	}
	for _, p := range []string{"/stats/airports/top", "/stats/countries", "/stats/network"} {
		m := a.raw(t, p, p)
		if items, ok := m["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("GET %s on an empty database: items %v, want []", p, m["items"])
		}
	}
}

// Fixture airport stats: routes out, destinations, airlines (stats-cache.md).
var topAirportStats = map[string][3]int{
	"LLBG": {10, 7, 5},
	"EGLL": {5, 4, 2},
	"EDDF": {4, 4, 1},
	"OMDB": {3, 3, 1},
	"KJFK": {2, 2, 2},
	"EGKK": {1, 1, 1},
	"LFPG": {1, 1, 1},
	"LLER": {1, 1, 1},
	"LTFM": {1, 1, 1},
}

func testStatsTopAirports(t *testing.T, a *api) {
	for _, tc := range []struct {
		query string
		by    string
		want  []string
	}{
		{"", "routes", []string{"LLBG", "EGLL", "EDDF", "OMDB", "KJFK", "EGKK", "LFPG", "LLER", "LTFM"}},
		{"?by=routes", "routes", []string{"LLBG", "EGLL", "EDDF", "OMDB", "KJFK", "EGKK", "LFPG", "LLER", "LTFM"}},
		{"?by=airlines", "airlines", []string{"LLBG", "EGLL", "KJFK", "EDDF", "EGKK", "LFPG", "LLER", "LTFM", "OMDB"}},
		{"?by=destinations", "destinations", []string{"LLBG", "EDDF", "EGLL", "OMDB", "KJFK", "EGKK", "LFPG", "LLER", "LTFM"}},
		{"?limit=3&by=routes", "routes", []string{"LLBG", "EGLL", "EDDF"}},
		{"?by=airlines&limit=2", "airlines", []string{"LLBG", "EGLL"}},
		{"?limit=1", "routes", []string{"LLBG"}},
		{"?limit=100", "routes", []string{"LLBG", "EGLL", "EDDF", "OMDB", "KJFK", "EGKK", "LFPG", "LLER", "LTFM"}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			var r struct {
				By    string       `json:"by"`
				Items []topAirport `json:"items"`
			}
			a.ok(t, "/stats/airports/top", "/stats/airports/top"+tc.query, &r)
			if r.By != tc.by {
				t.Errorf("by %q, want %q", r.By, tc.by)
			}
			got := make([]string, len(r.Items))
			for i, it := range r.Items {
				got[i] = it.Airport.Ident
				w := topAirportStats[it.Airport.Ident]
				if it.Routes != w[0] || it.Destinations != w[1] || it.Airlines != w[2] {
					t.Errorf("%s: routes/destinations/airlines %d/%d/%d, want %d/%d/%d",
						it.Airport.Ident, it.Routes, it.Destinations, it.Airlines, w[0], w[1], w[2])
				}
			}
			if !equalStrings(got, tc.want) {
				t.Errorf("order\n got  %v\n want %v", got, tc.want)
			}
		})
	}
}

func testStatsHistogram(t *testing.T, a *api, pool *pgxpool.Pool) {
	// The spec's example, bucket_km=500 (also the default).
	nonZero := map[int]int{0: 4, 500: 1, 1000: 1, 1500: 1, 2000: 2, 2500: 3, 3000: 2, 3500: 5,
		5500: 4, 6000: 1, 8000: 1, 9000: 2, 11000: 1}
	for _, q := range []string{"", "?bucket_km=500"} {
		t.Run("500"+q, func(t *testing.T) {
			var h histogram
			a.ok(t, "/stats/routes/distance-histogram", "/stats/routes/distance-histogram"+q, &h)
			if h.BucketKm != 500 {
				t.Errorf("bucket_km %d, want 500", h.BucketKm)
			}
			if len(h.Items) != 23 {
				t.Fatalf("%d buckets, want 23 ([0,500) to [11000,11500))", len(h.Items))
			}
			for i, b := range h.Items {
				if b.FromKm != i*500 || b.ToKm != (i+1)*500 {
					t.Errorf("bucket %d: [%d, %d), want [%d, %d)", i, b.FromKm, b.ToKm, i*500, (i+1)*500)
				}
				if b.Routes != nonZero[b.FromKm] {
					t.Errorf("bucket [%d, %d): %d routes, want %d", b.FromKm, b.ToKm, b.Routes, nonZero[b.FromKm])
				}
			}
			s := h.Summary
			if s.Routes != 28 || s.MedianKm == nil || s.P90Km == nil || s.MaxKm == nil ||
				!approx(*s.MedianKm, 3425.0) || !approx(*s.P90Km, 8374.0) || !approx(*s.MaxKm, 11021.8) {
				t.Errorf("summary routes=%d median=%s p90=%s max=%s; want 28, 3425.0, 8374.0, 11021.8",
					s.Routes, fp(s.MedianKm), fp(s.P90Km), fp(s.MaxKm))
			}
		})
	}

	// The other widths: expected buckets from the fixture's route rows.
	dists := pgRouteDistances(t, pool)
	var median, p90, maxKm float64
	if err := pool.QueryRow(context.Background(), `
		SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY distance_km),
		       percentile_cont(0.9) WITHIN GROUP (ORDER BY distance_km),
		       max(distance_km) FROM routes`).Scan(&median, &p90, &maxKm); err != nil {
		t.Fatalf("fixture percentiles: %v", err)
	}
	for _, width := range []int{250, 1000, 2000} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			want := map[int]int{}
			top := 0
			for _, d := range dists {
				i := int(d) / width
				want[i]++
				if i > top {
					top = i
				}
			}
			var h histogram
			a.ok(t, "/stats/routes/distance-histogram", fmt.Sprintf("/stats/routes/distance-histogram?bucket_km=%d", width), &h)
			if h.BucketKm != width {
				t.Errorf("bucket_km %d, want %d", h.BucketKm, width)
			}
			if len(h.Items) != top+1 {
				t.Fatalf("%d buckets, want %d (contiguous from 0 to the longest route)", len(h.Items), top+1)
			}
			total := 0
			for i, b := range h.Items {
				if b.FromKm != i*width || b.ToKm != (i+1)*width || b.Routes != want[i] {
					t.Errorf("bucket %d: [%d, %d) %d routes, want [%d, %d) %d",
						i, b.FromKm, b.ToKm, b.Routes, i*width, (i+1)*width, want[i])
				}
				total += b.Routes
			}
			if total != 28 || h.Summary.Routes != 28 {
				t.Errorf("bucket total %d, summary.routes %d, want 28 (route rows)", total, h.Summary.Routes)
			}
			s := h.Summary
			if s.MedianKm == nil || s.P90Km == nil || s.MaxKm == nil ||
				!approx(*s.MedianKm, round1(median)) || !approx(*s.P90Km, round1(p90)) || !approx(*s.MaxKm, round1(maxKm)) {
				t.Errorf("summary median=%s p90=%s max=%s, want %.1f %.1f %.1f (independent of bucket_km)",
					fp(s.MedianKm), fp(s.P90Km), fp(s.MaxKm), median, p90, maxKm)
			}
		})
	}
}

func fp(p *float64) string {
	if p == nil {
		return "null"
	}
	return fmt.Sprint(*p)
}

func pgRouteDistances(t *testing.T, pool *pgxpool.Pool) []float64 {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT distance_km FROM routes`)
	if err != nil {
		t.Fatalf("route distances: %v", err)
	}
	defer rows.Close()
	var out []float64
	for rows.Next() {
		var d float64
		if err := rows.Scan(&d); err != nil {
			t.Fatalf("route distances: %v", err)
		}
		out = append(out, d)
	}
	return out
}

// Fixture country stats: airports, routes, airlines.
var countryStatsWant = map[string][3]int{
	"IL": {3, 11, 2},
	"GB": {2, 6, 1},
	"DE": {1, 4, 1},
	"AE": {1, 3, 1},
	"US": {1, 2, 0},
	"FR": {1, 1, 0},
	"TR": {1, 1, 0},
}

func testStatsCountries(t *testing.T, a *api) {
	names := map[string]string{"IL": "Israel", "GB": "United Kingdom", "DE": "Germany",
		"AE": "United Arab Emirates", "US": "United States", "FR": "France", "TR": "Turkey"}
	for _, tc := range []struct {
		query, by string
		want      []string
	}{
		{"", "routes", []string{"IL", "GB", "DE", "AE", "US", "FR", "TR"}},
		{"?by=routes", "routes", []string{"IL", "GB", "DE", "AE", "US", "FR", "TR"}},
		{"?by=airports", "airports", []string{"IL", "GB", "AE", "DE", "FR", "TR", "US"}},
		{"?by=airlines", "airlines", []string{"IL", "AE", "DE", "GB"}},
		{"?by=routes&limit=2", "routes", []string{"IL", "GB"}},
		{"?limit=250", "routes", []string{"IL", "GB", "DE", "AE", "US", "FR", "TR"}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			var r struct {
				By    string         `json:"by"`
				Items []countryStats `json:"items"`
			}
			a.ok(t, "/stats/countries", "/stats/countries"+tc.query, &r)
			if r.By != tc.by {
				t.Errorf("by %q, want %q", r.By, tc.by)
			}
			got := make([]string, len(r.Items))
			for i, it := range r.Items {
				got[i] = it.Country.Code
				w := countryStatsWant[it.Country.Code]
				if it.Airports != w[0] || it.Routes != w[1] || it.Airlines != w[2] {
					t.Errorf("%s: airports/routes/airlines %d/%d/%d, want %d/%d/%d",
						it.Country.Code, it.Airports, it.Routes, it.Airlines, w[0], w[1], w[2])
				}
				if it.Country.Name != names[it.Country.Code] {
					t.Errorf("%s: name %q, want %q", it.Country.Code, it.Country.Name, names[it.Country.Code])
				}
			}
			if !equalStrings(got, tc.want) {
				t.Errorf("order\n got  %v\n want %v", got, tc.want)
			}
		})
	}
}

func testStatsNetwork(t *testing.T, a *api) {
	want := []struct {
		ident        string
		routes, dest int
	}{
		{"LLBG", 18, 7}, {"EGLL", 10, 4}, {"KJFK", 7, 2}, {"EDDF", 6, 4}, {"OMDB", 5, 3},
		{"LFPG", 3, 1}, {"LLER", 3, 1}, {"LTFM", 3, 1}, {"EGKK", 1, 1},
	}
	for _, tc := range []struct {
		query string
		n     int
	}{{"", 9}, {"?limit=2000", 9}, {"?limit=2", 2}, {"?limit=1", 1}} {
		t.Run(tc.query, func(t *testing.T) {
			var r struct{ Items []networkAirport }
			a.ok(t, "/stats/network", "/stats/network"+tc.query, &r)
			if len(r.Items) != tc.n {
				t.Fatalf("%d airports, want %d", len(r.Items), tc.n)
			}
			for i, it := range r.Items {
				w := want[i]
				if it.Airport.Ident != w.ident || it.Routes != w.routes || it.Destinations != w.dest {
					t.Errorf("item %d: %s routes %d destinations %d, want %s %d %d",
						i, it.Airport.Ident, it.Routes, it.Destinations, w.ident, w.routes, w.dest)
				}
			}
		})
	}
}

func testStatsErrors(t *testing.T, a *api) {
	for _, tc := range []struct{ path, rule string }{
		{"/stats/airports/top?by=foo", "an unknown by gives 400"},
		{"/stats/airports/top?by=airports", "airports is not a ranking for top airports"},
		{"/stats/airports/top?limit=0", "limit out of range"},
		{"/stats/airports/top?limit=101", "limit out of range (max 100)"},
		{"/stats/airports/top?limit=abc", "limit is an integer"},
		{"/stats/routes/distance-histogram?bucket_km=300", "bucket_km outside the enum"},
		{"/stats/routes/distance-histogram?bucket_km=0", "bucket_km outside the enum"},
		{"/stats/routes/distance-histogram?bucket_km=abc", "bucket_km outside the enum"},
		{"/stats/countries?by=destinations", "an unknown by gives 400"},
		{"/stats/countries?limit=0", "limit out of range"},
		{"/stats/countries?limit=251", "limit out of range (max 250)"},
		{"/stats/network?limit=0", "limit out of range"},
		{"/stats/network?limit=2001", "limit out of range (max 2000)"},
		{"/stats/network?limit=abc", "limit is an integer"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			a.problem(t, tc.path, http.StatusBadRequest, tc.rule)
		})
	}
}
