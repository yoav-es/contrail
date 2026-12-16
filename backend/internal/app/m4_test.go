package app_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/app"
	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestM4 checks every fixture example of docs/specs/connections.md and
// docs/specs/stats-cache.md against three wirings: the default (memory
// engine, stats cache on), the sql engine, and the cache switched off.
// They must all give the same bodies.
func TestM4(t *testing.T) {
	pool := testdb.Start(t, testdb.WithFixture("static_small"))
	wirings := map[string]api{
		"memory+cache": {h: app.NewHandler(pool, discardLogger())},
		"sql+cache":    {h: app.NewHandler(pool, discardLogger(), app.WithEngine("sql"))},
		"memory+nocache": {h: app.NewHandler(pool, discardLogger(),
			app.WithCache(false), app.WithBuildID("b1"))},
	}
	for name, a := range wirings {
		t.Run(name, func(t *testing.T) {
			t.Run("connections", func(t *testing.T) { testConnections(t, a) })
			t.Run("connections_errors", func(t *testing.T) { testConnectionErrors(t, a) })
			t.Run("stats_top", func(t *testing.T) { testStatsTop(t, a) })
			t.Run("stats_histogram", func(t *testing.T) { testStatsHistogram(t, a) })
			t.Run("stats_countries", func(t *testing.T) { testStatsCountries(t, a) })
			t.Run("stats_network", func(t *testing.T) { testStatsNetwork(t, a) })
			t.Run("stats_errors", func(t *testing.T) { testStatsErrors(t, a) })
			t.Run("etag", func(t *testing.T) { testETag(t, a) })
		})
	}

	t.Run("wirings agree", func(t *testing.T) {
		for _, path := range []string{
			"/connections?from=TLV&to=JFK&max_stops=2&max_detour=3",
			"/connections?from=TLV&to=JFK&max_stops=2&same_airline=true",
			"/connections?from=ETM&to=JFK&max_stops=2",
			"/stats/airports/top?by=destinations&limit=100",
			"/stats/routes/distance-histogram?bucket_km=250",
			"/stats/countries?by=airlines",
			"/stats/network",
		} {
			want := wirings["memory+cache"].get(t, path).Body.String()
			for name, a := range wirings {
				if got := a.get(t, path).Body.String(); got != want {
					t.Errorf("%s %s differs from memory+cache:\n%s\nvs\n%s", name, path, got, want)
				}
			}
		}
	})
}

// pathOf is an itinerary as "TLV-LHR-JFK".
func pathOf(it model.Itinerary) string {
	parts := []string{code(it.Legs[0].Src)}
	for _, l := range it.Legs {
		parts = append(parts, code(l.Dst))
	}
	return strings.Join(parts, "-")
}

type row struct {
	path   string
	total  float64
	detour float64
	stops  int
}

func rowsOf(c model.Connections) []row {
	out := make([]row, 0, len(c.Items))
	for _, it := range c.Items {
		out = append(out, row{pathOf(it), it.TotalDistanceKm, it.DetourFactor, it.Stops})
	}
	return out
}

func testConnections(t *testing.T, a api) {
	all := []row{
		{"TLV-JFK", 9136.9, 1.000, 0},
		{"TLV-LHR-JFK", 9147.7, 1.001, 1},
		{"TLV-FRA-JFK", 9161.5, 1.003, 1},
		{"TLV-FRA-LHR-JFK", 9166.6, 1.003, 2},
		{"TLV-IST-JFK", 9211.5, 1.008, 1},
		{"TLV-FRA-IST-JFK", 12843.3, 1.406, 2},
		{"TLV-DXB-JFK", 13155.3, 1.440, 1},
		{"TLV-DXB-LHR-JFK", 13192.7, 1.444, 2},
	}

	c := getJSON[model.Connections](t, a, "/connections?from=TLV&to=JFK&max_stops=2")
	if c.DirectDistanceKm != 9136.9 {
		t.Errorf("direct_distance_km = %v, want 9136.9", c.DirectDistanceKm)
	}
	if c.From.Ident != "LLBG" || c.To.Ident != "KJFK" {
		t.Errorf("from/to = %s/%s", c.From.Ident, c.To.Ident)
	}
	if got := rowsOf(c); !reflect.DeepEqual(got, all) {
		t.Errorf("max_stops=2:\n got %v\nwant %v", got, all)
	}

	// Default max_stops=1: rows 1, 2, 3, 5, 7.
	c = getJSON[model.Connections](t, a, "/connections?from=TLV&to=JFK")
	if got, want := rowsOf(c), []row{all[0], all[1], all[2], all[4], all[6]}; !reflect.DeepEqual(got, want) {
		t.Errorf("default:\n got %v\nwant %v", got, want)
	}

	// max_stops=0: the direct route, flown by El Al.
	c = getJSON[model.Connections](t, a, "/connections?from=tlv&to=kjfk&max_stops=0")
	if got := rowsOf(c); !reflect.DeepEqual(got, all[:1]) {
		t.Errorf("max_stops=0: %v", got)
	} else if al := c.Items[0].Legs[0].Airlines; len(al) != 1 || al[0].IATA == nil || *al[0].IATA != "LY" {
		t.Errorf("direct leg airlines = %+v", al)
	}

	// The direct route survives max_detour=1.
	c = getJSON[model.Connections](t, a, "/connections?from=TLV&to=JFK&max_detour=1")
	if got := rowsOf(c); !reflect.DeepEqual(got, all[:1]) {
		t.Errorf("max_detour=1: %v", got)
	}

	// max_detour=3: a 9th, TLV-LHR-DXB-JFK.
	c = getJSON[model.Connections](t, a, "/connections?from=TLV&to=JFK&max_stops=2&max_detour=3")
	if got, want := rowsOf(c), append(append([]row{}, all...), row{"TLV-LHR-DXB-JFK", 20119.7, 2.202, 2}); !reflect.DeepEqual(got, want) {
		t.Errorf("max_detour=3:\n got %v\nwant %v", got, want)
	}

	// limit applies after sorting.
	c = getJSON[model.Connections](t, a, "/connections?from=TLV&to=JFK&max_stops=2&limit=3")
	if got := rowsOf(c); !reflect.DeepEqual(got, all[:3]) {
		t.Errorf("limit=3: %v", got)
	}

	// The TLV->FRA leg: El Al (codeshare) then Lufthansa, by name.
	c = getJSON[model.Connections](t, a, "/connections?from=TLV&to=JFK")
	fra := c.Items[2].Legs[0]
	if len(fra.Airlines) != 2 ||
		fra.Airlines[0].Name != "El Al Israel Airlines" || !fra.Airlines[0].Codeshare ||
		fra.Airlines[1].Name != "Lufthansa" || fra.Airlines[1].Codeshare {
		t.Errorf("TLV-FRA airlines = %+v", fra.Airlines)
	}
	if fra.DistanceKm <= 0 || fra.Src.Ident != "LLBG" || fra.Dst.Ident != "EDDF" {
		t.Errorf("TLV-FRA leg = %+v", fra)
	}

	// same_airline=true&max_stops=2: 5 itineraries, one airline each.
	c = getJSON[model.Connections](t, a, "/connections?from=TLV&to=JFK&max_stops=2&same_airline=true")
	wantSame := []struct{ path, airline string }{
		{"TLV-JFK", "El Al Israel Airlines"},
		{"TLV-LHR-JFK", "British Airways"},
		{"TLV-FRA-JFK", "Lufthansa"},
		{"TLV-FRA-IST-JFK", "Lufthansa"},
		{"TLV-DXB-JFK", "Emirates"},
	}
	if len(c.Items) != len(wantSame) {
		t.Fatalf("same_airline: %d itineraries, want 5: %v", len(c.Items), rowsOf(c))
	}
	for i, w := range wantSame {
		it := c.Items[i]
		if pathOf(it) != w.path {
			t.Errorf("same_airline #%d = %s, want %s", i+1, pathOf(it), w.path)
		}
		for _, l := range it.Legs {
			if len(l.Airlines) != 1 || l.Airlines[0].Name != w.airline {
				t.Errorf("same_airline %s leg %s-%s airlines %+v, want only %s",
					w.path, code(l.Src), code(l.Dst), l.Airlines, w.airline)
			}
		}
	}
	if ist := c.Items[3].Legs[2]; ist.Airlines[0].Stops != 1 {
		t.Errorf("IST->JFK stops = %d, want 1", ist.Airlines[0].Stops)
	}

	// No path is not an error.
	raw := getRaw(t, a, "/connections?from=LLHZ&to=JFK")
	if items, ok := raw["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("LLHZ->JFK items = %v, want []", raw["items"])
	}

	// ETM -> JFK only connects via TLV (fixture note).
	c = getJSON[model.Connections](t, a, "/connections?from=ETM&to=JFK")
	if len(c.Items) != 1 || pathOf(c.Items[0]) != "ETM-TLV-JFK" {
		t.Errorf("ETM->JFK = %v", rowsOf(c))
	}
}

func testConnectionErrors(t *testing.T, a api) {
	for _, tc := range []struct {
		path   string
		status int
		detail string
	}{
		{"/connections?from=TLV&to=LLBG", http.StatusBadRequest, "same airport"},
		{"/connections?from=XXX&to=JFK", http.StatusNotFound, "XXX"},
		{"/connections?from=TLV&to=XXX", http.StatusNotFound, "XXX"},
		{"/connections?from=TLV&to=JFK&max_stops=3", http.StatusBadRequest, "max_stops"},
		{"/connections?from=TLV&to=JFK&max_stops=-1", http.StatusBadRequest, "max_stops"},
		{"/connections?from=TLV&to=JFK&max_detour=0.9", http.StatusBadRequest, "max_detour"},
		{"/connections?from=TLV&to=JFK&max_detour=3.1", http.StatusBadRequest, "max_detour"},
		{"/connections?from=TLV&to=JFK&limit=51", http.StatusBadRequest, "limit"},
		{"/connections?from=TLV&to=JFK&limit=0", http.StatusBadRequest, "limit"},
		{"/connections?from=TLV&to=JFK&same_airline=yes", http.StatusBadRequest, "same_airline"},
		{"/connections?from=TLV&to=JFK&same_airline=1", http.StatusBadRequest, "same_airline"},
		{"/connections?to=JFK", http.StatusBadRequest, "from"},
		{"/connections?from=TLV", http.StatusBadRequest, "to"},
		{"/connections?from=T!V&to=JFK", http.StatusBadRequest, "from"},
		{"/connections?from=TL&to=JFK", http.StatusBadRequest, "from"},
	} {
		wantProblem(t, a, tc.path, tc.status, tc.detail)
	}
}

func testStatsTop(t *testing.T, a api) {
	idents := func(path string) []string {
		got := getJSON[model.TopAirports](t, a, path)
		out := []string{}
		for _, it := range got.Items {
			out = append(out, fmt.Sprintf("%s:%d/%d/%d", code(it.Airport), it.Routes, it.Destinations, it.Airlines))
		}
		return out
	}
	byRoutes := []string{"TLV:10/7/5", "LHR:5/4/2", "FRA:4/4/1", "DXB:3/3/1", "JFK:2/2/2",
		"LGW:1/1/1", "CDG:1/1/1", "ETM:1/1/1", "IST:1/1/1"}
	if got := idents("/stats/airports/top"); !equal(got, byRoutes) {
		t.Errorf("by=routes (default) = %v\nwant %v", got, byRoutes)
	}
	if got := idents("/stats/airports/top?by=routes&limit=3"); !equal(got, byRoutes[:3]) {
		t.Errorf("limit=3 = %v", got)
	}
	byAirlines := []string{"TLV:10/7/5", "LHR:5/4/2", "JFK:2/2/2", "FRA:4/4/1", "LGW:1/1/1",
		"CDG:1/1/1", "ETM:1/1/1", "IST:1/1/1", "DXB:3/3/1"}
	if got := idents("/stats/airports/top?by=airlines"); !equal(got, byAirlines) {
		t.Errorf("by=airlines = %v\nwant %v", got, byAirlines)
	}
	byDest := []string{"TLV:10/7/5", "FRA:4/4/1", "LHR:5/4/2", "DXB:3/3/1", "JFK:2/2/2",
		"LGW:1/1/1", "CDG:1/1/1", "ETM:1/1/1", "IST:1/1/1"}
	if got := idents("/stats/airports/top?by=destinations"); !equal(got, byDest) {
		t.Errorf("by=destinations = %v\nwant %v", got, byDest)
	}
	if by := getJSON[model.TopAirports](t, a, "/stats/airports/top?by=airlines").By; by != "airlines" {
		t.Errorf("by echoed as %q", by)
	}
}

func testStatsHistogram(t *testing.T, a api) {
	h := getJSON[model.DistanceHistogram](t, a, "/stats/routes/distance-histogram?bucket_km=500")
	nonZero := map[int64]int64{0: 4, 500: 1, 1000: 1, 1500: 1, 2000: 2, 2500: 3, 3000: 2, 3500: 5,
		5500: 4, 6000: 1, 8000: 1, 9000: 2, 11000: 1}
	if h.BucketKm != 500 || len(h.Items) != 23 {
		t.Fatalf("bucket_km %d, %d buckets, want 500 and 23", h.BucketKm, len(h.Items))
	}
	for i, b := range h.Items {
		if b.FromKm != int64(i)*500 || b.ToKm != int64(i+1)*500 || b.Routes != nonZero[b.FromKm] {
			t.Errorf("bucket %d = %+v, want routes %d", i, b, nonZero[b.FromKm])
		}
	}
	s := h.Summary
	if s.Routes != 28 || s.MedianKm == nil || *s.MedianKm != 3425.0 ||
		s.P90Km == nil || *s.P90Km != 8374.0 || s.MaxKm == nil || *s.MaxKm != 11021.8 {
		t.Errorf("summary = %+v (median %v, p90 %v, max %v)", s, deref(s.MedianKm), deref(s.P90Km), deref(s.MaxKm))
	}
	if d := getJSON[model.DistanceHistogram](t, a, "/stats/routes/distance-histogram"); d.BucketKm != 500 {
		t.Errorf("default bucket_km = %d", d.BucketKm)
	}
	if d := getJSON[model.DistanceHistogram](t, a, "/stats/routes/distance-histogram?bucket_km=2000"); len(d.Items) != 6 {
		t.Errorf("bucket_km=2000: %d buckets, want 6", len(d.Items))
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func testStatsCountries(t *testing.T, a api) {
	list := func(path string, measure func(model.CountryStats) int64) []string {
		got := getJSON[model.CountryStatsList](t, a, path)
		out := []string{}
		for _, it := range got.Items {
			out = append(out, fmt.Sprintf("%s %d", it.Country.Code, measure(it)))
		}
		return out
	}
	routes := func(c model.CountryStats) int64 { return c.Routes }
	airports := func(c model.CountryStats) int64 { return c.Airports }
	airlines := func(c model.CountryStats) int64 { return c.Airlines }
	for _, tc := range []struct {
		path    string
		measure func(model.CountryStats) int64
		want    []string
	}{
		{"/stats/countries", routes, []string{"IL 11", "GB 6", "DE 4", "AE 3", "US 2", "FR 1", "TR 1"}},
		{"/stats/countries?by=airports", airports, []string{"IL 3", "GB 2", "AE 1", "DE 1", "FR 1", "TR 1", "US 1"}},
		{"/stats/countries?by=airlines", airlines, []string{"IL 2", "AE 1", "DE 1", "GB 1"}},
		{"/stats/countries?by=routes&limit=2", routes, []string{"IL 11", "GB 6"}},
	} {
		if got := list(tc.path, tc.measure); !equal(got, tc.want) {
			t.Errorf("%s = %v, want %v", tc.path, got, tc.want)
		}
	}
	il := getJSON[model.CountryStatsList](t, a, "/stats/countries").Items[0]
	if il.Country != (model.Country{Code: "IL", Name: "Israel", Continent: "AS"}) || il.Airports != 3 || il.Airlines != 2 {
		t.Errorf("IL = %+v", il)
	}
}

func testStatsNetwork(t *testing.T, a api) {
	got := getJSON[model.List[model.NetworkAirport]](t, a, "/stats/network")
	var out []string
	for _, it := range got.Items {
		out = append(out, fmt.Sprintf("%s %d", code(it.Airport), it.Routes))
	}
	want := []string{"TLV 18", "LHR 10", "JFK 7", "FRA 6", "DXB 5", "CDG 3", "ETM 3", "IST 3", "LGW 1"}
	if !equal(out, want) {
		t.Errorf("network = %v, want %v", out, want)
	}
	if got.Items[0].Destinations != 7 {
		t.Errorf("TLV destinations = %d, want 7", got.Items[0].Destinations)
	}
	if n := len(getJSON[model.List[model.NetworkAirport]](t, a, "/stats/network?limit=2").Items); n != 2 {
		t.Errorf("limit=2 gave %d", n)
	}
}

func testStatsErrors(t *testing.T, a api) {
	for _, p := range []string{
		"/stats/airports/top?by=name",
		"/stats/airports/top?limit=0",
		"/stats/airports/top?limit=101",
		"/stats/routes/distance-histogram?bucket_km=300",
		"/stats/routes/distance-histogram?bucket_km=abc",
		"/stats/countries?by=destinations",
		"/stats/countries?limit=251",
		"/stats/network?limit=2001",
		"/stats/network?limit=0",
	} {
		wantProblem(t, a, p, http.StatusBadRequest, "")
	}
}

func testETag(t *testing.T, a api) {
	for _, path := range []string{"/countries", "/airports/TLV", "/stats/network", "/connections?from=TLV&to=JFK"} {
		rec := a.get(t, path)
		etag := rec.Header().Get("ETag")
		if rec.Code != http.StatusOK || !strings.HasPrefix(etag, `"d0-`) || !strings.HasSuffix(etag, `"`) {
			t.Errorf("GET %s: status %d, ETag %q (fixture has no import run: version 0)", path, rec.Code, etag)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=300" {
			t.Errorf("GET %s: Cache-Control %q", path, cc)
		}

		for _, inm := range []string{etag, "*"} {
			rec := a.getWith(t, path, inm)
			if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 || rec.Header().Get("ETag") != etag {
				t.Errorf("GET %s If-None-Match %s: status %d, ETag %q, body %q", path, inm, rec.Code, rec.Header().Get("ETag"), rec.Body)
			}
		}
		if rec := a.getWith(t, path, `"d999-old"`); rec.Code != http.StatusOK {
			t.Errorf("GET %s stale tag: status %d", path, rec.Code)
		}
	}
	// Errors carry no ETag; health probes neither.
	for _, path := range []string{"/airports/XXX", "/connections?from=TLV", "/healthz", "/readyz", "/nope"} {
		if etag := a.get(t, path).Header().Get("ETag"); etag != "" {
			t.Errorf("GET %s has ETag %q", path, etag)
		}
	}
	if rec := a.getWith(t, "/healthz", "*"); rec.Code != http.StatusOK {
		t.Errorf("healthz with If-None-Match: %d", rec.Code)
	}
}

func (a api) getWith(t *testing.T, path, ifNoneMatch string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil)
	req.Header.Set("If-None-Match", ifNoneMatch)
	a.h.ServeHTTP(rec, req)
	return rec
}

// TestCacheRefresh is the spec's observable test: a new succeeded import
// run plus extra routes show up in /stats/network within the refresh
// interval, and the ETag changes. It has its own database because it
// writes to it.
func TestCacheRefresh(t *testing.T) {
	pool := testdb.Start(t, testdb.WithFixture("static_small"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a, err := app.New(pool, discardLogger(), app.WithBuildID("t1"))
	if err != nil {
		t.Fatal(err)
	}
	a.Start(ctx, discardLogger(), 100*time.Millisecond)
	h := api{h: a.Handler()}

	before := h.get(t, "/stats/network")
	if tag := before.Header().Get("ETag"); tag != `"d0-t1"` {
		t.Fatalf("initial ETag %q, want \"d0-t1\"", tag)
	}

	// A skipped run must not change the version.
	mustExec(t, pool, `INSERT INTO import_runs (source, checksum, status) VALUES ('x', 'x', 'skipped')`)
	time.Sleep(300 * time.Millisecond)
	if tag := h.get(t, "/stats/network").Header().Get("ETag"); tag != `"d0-t1"` {
		t.Errorf("after a skipped run ETag %q, want unchanged", tag)
	}

	// New data: LGW -> JFK and LGW -> DXB by British Airways (LGW already
	// flies to TLV, so it then has 3 routes to 3 destinations).
	mustExec(t, pool, `
		INSERT INTO routes (airline_id, src_airport_id, dst_airport_id, codeshare, stops, equipment, distance_km)
		SELECT 2, s.id, d.id, false, 0, '{}', ST_Distance(s.location, d.location) / 1000.0
		FROM airports s, airports d
		WHERE s.iata = 'LGW' AND d.iata IN ('JFK', 'DXB')`)
	mustExec(t, pool, `INSERT INTO import_runs (source, checksum, status) VALUES ('y', 'y', 'succeeded')`)
	var version int64
	if err := pool.QueryRow(ctx, `SELECT max(id) FROM import_runs WHERE status = 'succeeded'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	wantTag := fmt.Sprintf(`"d%d-t1"`, version)

	deadline := time.Now().Add(5 * time.Second)
	for {
		rec := h.get(t, "/stats/network")
		if rec.Header().Get("ETag") == wantTag {
			body := rec.Body.String()
			if !strings.Contains(body, `"ident":"EGKK"`) {
				t.Fatalf("no LGW in %s", body)
			}
			got := getJSON[model.List[model.NetworkAirport]](t, h, "/stats/network")
			for _, it := range got.Items {
				if it.Airport.Ident == "EGKK" && (it.Routes != 3 || it.Destinations != 3) {
					t.Errorf("LGW after refresh = %d routes, %d destinations; want 3, 3", it.Routes, it.Destinations)
				}
			}
			// The memory engine's graph was rebuilt too.
			c := getJSON[model.Connections](t, h, "/connections?from=LGW&to=JFK&max_stops=0")
			if len(c.Items) != 1 {
				t.Errorf("LGW->JFK after refresh: %v", rowsOf(c))
			}
			// The old ETag no longer gets a 304.
			if rec := h.getWith(t, "/stats/network", `"d0-t1"`); rec.Code != http.StatusOK {
				t.Errorf("old ETag: status %d, want 200", rec.Code)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ETag still %q after 5s, want %s", rec.Header().Get("ETag"), wantTag)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestReadyzWaitsForSnapshot: before the first snapshot /readyz is 503 and
// /healthz is 200; data endpoints that need the snapshot say 503 too.
func TestReadyzWaitsForSnapshot(t *testing.T) {
	pool := testdb.Start(t, testdb.WithFixture("static_small"))
	a, err := app.New(pool, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	h := api{h: a.Handler()}
	if rec := h.get(t, "/healthz"); rec.Code != http.StatusOK {
		t.Errorf("healthz %d", rec.Code)
	}
	if rec := h.get(t, "/readyz"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("readyz before snapshot %d, want 503", rec.Code)
	}
	if rec := h.get(t, "/stats/network"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("stats before snapshot %d, want 503", rec.Code)
	}
	if err := a.Cache().Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec := h.get(t, "/readyz"); rec.Code != http.StatusOK {
		t.Errorf("readyz after snapshot %d", rec.Code)
	}
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql); err != nil {
		t.Fatalf("exec: %v", err)
	}
}
