package e2e

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestConnections checks GET /connections (docs/specs/connections.md) with
// both engines against the static_small fixture. One database, one api
// process per engine.
func TestConnections(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	engines := map[string]*api{}
	for _, engine := range []string{"memory", "sql"} {
		a := newAPI(startAPIEnv(t, dsn, "CONNECTIONS_ENGINE="+engine))
		waitReady(t, a)
		engines[engine] = a
	}
	for _, engine := range []string{"memory", "sql"} {
		a := engines[engine]
		t.Run(engine+"/max_stops=2", func(t *testing.T) { testConnMaxStops2(t, a, pool) })
		t.Run(engine+"/default", func(t *testing.T) { testConnDefault(t, a, pool) })
		t.Run(engine+"/max_stops=0", func(t *testing.T) { testConnDirect(t, a, pool) })
		t.Run(engine+"/max_detour=3", func(t *testing.T) { testConnDetour3(t, a, pool) })
		t.Run(engine+"/max_detour=1", func(t *testing.T) { testConnDetour1(t, a, pool) })
		t.Run(engine+"/leg_airlines", func(t *testing.T) { testConnLegAirlines(t, a) })
		t.Run(engine+"/same_airline", func(t *testing.T) { testConnSameAirline(t, a, pool) })
		t.Run(engine+"/limit", func(t *testing.T) { testConnLimit(t, a) })
		t.Run(engine+"/codes", func(t *testing.T) { testConnCodes(t, a) })
		t.Run(engine+"/no_path", func(t *testing.T) { testConnNoPath(t, a) })
		t.Run(engine+"/errors", func(t *testing.T) { testConnErrors(t, a) })
	}
	t.Run("engines_agree", func(t *testing.T) { testConnEnginesAgree(t, engines["memory"], engines["sql"]) })
}

const tlvJfkDirectKm = 9136.9

// connRow is one row of the spec's TLV->JFK table.
type connRow struct {
	path   string
	total  float64
	detour float64
	stops  int
}

// tlvJfkRows is the table in connections.md ("max_stops=2"), plus the 9th
// itinerary that only max_detour=3 lets through.
var tlvJfkRows = []connRow{
	{"TLV-JFK", 9136.9, 1.000, 0},
	{"TLV-LHR-JFK", 9147.7, 1.001, 1},
	{"TLV-FRA-JFK", 9161.5, 1.003, 1},
	{"TLV-FRA-LHR-JFK", 9166.6, 1.003, 2},
	{"TLV-IST-JFK", 9211.5, 1.008, 1},
	{"TLV-FRA-IST-JFK", 12843.3, 1.406, 2},
	{"TLV-DXB-JFK", 13155.3, 1.440, 1},
	{"TLV-DXB-LHR-JFK", 13192.7, 1.444, 2},
	{"TLV-LHR-DXB-JFK", 20119.7, 2.202, 2},
}

func rows(idx ...int) []connRow {
	out := make([]connRow, len(idx))
	for i, n := range idx {
		out[i] = tlvJfkRows[n-1]
	}
	return out
}

// getConn GETs a /connections query, validates it against the schema and
// checks the invariants every answer must satisfy.
func getConn(t *testing.T, a *api, query string, maxDetour float64) connections {
	t.Helper()
	var c connections
	a.ok(t, "/connections", "/connections?"+query, &c)
	checkConnInvariants(t, query, c, maxDetour)
	return c
}

func checkConnInvariants(t *testing.T, query string, c connections, maxDetour float64) {
	t.Helper()
	if !roundedTo(c.DirectDistanceKm, 1) {
		t.Errorf("%s: direct_distance_km %v not rounded to 1 decimal", query, c.DirectDistanceKm)
	}
	prev := -1.0
	for i, it := range c.Items {
		p := it.path()
		if len(it.Legs) == 0 {
			t.Errorf("%s: item %d has no legs", query, i)
			continue
		}
		if it.Stops != len(it.Legs)-1 {
			t.Errorf("%s %s: stops %d, legs %d; spec: stops = legs - 1", query, p, it.Stops, len(it.Legs))
		}
		if it.Legs[0].Src.Ident != c.From.Ident || it.Legs[len(it.Legs)-1].Dst.Ident != c.To.Ident {
			t.Errorf("%s %s: does not start at from (%s) and end at to (%s)", query, p, c.From.Ident, c.To.Ident)
		}
		seen := map[string]bool{it.Legs[0].Src.Ident: true}
		sum := 0.0
		for j, l := range it.Legs {
			if j > 0 && it.Legs[j-1].Dst.Ident != l.Src.Ident {
				t.Errorf("%s %s: leg %d does not chain (prev dst %s, src %s)", query, p, j, it.Legs[j-1].Dst.Ident, l.Src.Ident)
			}
			if seen[l.Dst.Ident] {
				t.Errorf("%s %s: airport %s appears twice; spec: simple paths only", query, p, l.Dst.Ident)
			}
			seen[l.Dst.Ident] = true
			if !roundedTo(l.DistanceKm, 1) {
				t.Errorf("%s %s: leg distance %v not rounded to 1 decimal", query, p, l.DistanceKm)
			}
			sum += l.DistanceKm
			names := make([]string, len(l.Airlines))
			for k, al := range l.Airlines {
				names[k] = al.Name
			}
			for k := 1; k < len(names); k++ {
				if names[k-1] > names[k] {
					t.Errorf("%s %s: leg %d airlines %v; spec: ordered by name", query, p, j, names)
				}
			}
		}
		if !roundedTo(it.TotalDistanceKm, 1) {
			t.Errorf("%s %s: total_distance_km %v not rounded to 1 decimal", query, p, it.TotalDistanceKm)
		}
		if !roundedTo(it.DetourFactor, 3) {
			t.Errorf("%s %s: detour_factor %v not rounded to 3 decimals", query, p, it.DetourFactor)
		}
		if math.Abs(it.TotalDistanceKm-sum) > 0.05*float64(len(it.Legs))+1e-9 {
			t.Errorf("%s %s: total %v, sum of legs %v; spec: total is the sum of the legs", query, p, it.TotalDistanceKm, sum)
		}
		if c.DirectDistanceKm > 0 && math.Abs(it.DetourFactor-it.TotalDistanceKm/c.DirectDistanceKm) > 0.0011 {
			t.Errorf("%s %s: detour_factor %v, total/direct %v", query, p, it.DetourFactor, it.TotalDistanceKm/c.DirectDistanceKm)
		}
		if it.DetourFactor > maxDetour+0.0005 {
			t.Errorf("%s %s: detour_factor %v over max_detour %v", query, p, it.DetourFactor, maxDetour)
		}
		if it.TotalDistanceKm < prev {
			t.Errorf("%s: item %d (%s) shorter than the one before; spec: total_distance_km ascending", query, i, p)
		}
		prev = it.TotalDistanceKm
	}
}

// checkRows compares the itineraries against the spec rows and, for every
// leg, the distance and airlines against the fixture.
func checkRows(t *testing.T, pool *pgxpool.Pool, query string, c connections, want []connRow) {
	t.Helper()
	if c.From.Ident != "LLBG" || c.To.Ident != "KJFK" {
		t.Errorf("%s: from %s to %s, want LLBG and KJFK", query, c.From.Ident, c.To.Ident)
	}
	if !approx(c.DirectDistanceKm, tlvJfkDirectKm) {
		t.Errorf("%s: direct_distance_km %v, want %v", query, c.DirectDistanceKm, tlvJfkDirectKm)
	}
	wantPaths := make([]string, len(want))
	for i, w := range want {
		wantPaths[i] = w.path
	}
	if got := paths(c); !equalStrings(got, wantPaths) {
		t.Fatalf("%s: paths\n got  %v\n want %v", query, got, wantPaths)
	}
	for i, w := range want {
		it := c.Items[i]
		if !approx(it.TotalDistanceKm, w.total) || !approx(it.DetourFactor, w.detour) || it.Stops != w.stops {
			t.Errorf("%s %s: total %v detour %v stops %d, want %v %v %d",
				query, w.path, it.TotalDistanceKm, it.DetourFactor, it.Stops, w.total, w.detour, w.stops)
		}
		for _, l := range it.Legs {
			if want := round1(pgRouteKm(t, pool, l.Src.Ident, l.Dst.Ident)); !approx(l.DistanceKm, want) {
				t.Errorf("%s %s: leg %s-%s distance %v, want %v (the routes' distance_km)", query, w.path, l.Src.Ident, l.Dst.Ident, l.DistanceKm, want)
			}
		}
	}
}

// checkAllAirlines requires every leg to list every airline that has a
// route row for the pair, with that row's codeshare and stops.
func checkAllAirlines(t *testing.T, pool *pgxpool.Pool, query string, c connections) {
	t.Helper()
	for _, it := range c.Items {
		for _, l := range it.Legs {
			want := pgLegAirlines(t, pool, l.Src.Ident, l.Dst.Ident)
			if !reflect.DeepEqual(normAirlines(l.Airlines), normAirlines(want)) {
				t.Errorf("%s %s: leg %s-%s airlines\n got  %+v\n want %+v", query, it.path(), l.Src.Ident, l.Dst.Ident, l.Airlines, want)
			}
		}
	}
}

func normAirlines(as []legAirline) []legAirline {
	if as == nil {
		return []legAirline{}
	}
	return as
}

// pgLegAirlines returns the fixture's airlines for a directed pair, by name.
func pgLegAirlines(t *testing.T, pool *pgxpool.Pool, src, dst string) []legAirline {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT al.id, al.name, al.iata, r.codeshare, r.stops FROM routes r
		JOIN airlines al ON al.id = r.airline_id
		JOIN airports s ON s.id = r.src_airport_id
		JOIN airports d ON d.id = r.dst_airport_id
		WHERE s.ident = $1 AND d.ident = $2
		ORDER BY al.name`, src, dst)
	if err != nil {
		t.Fatalf("leg airlines %s-%s: %v", src, dst, err)
	}
	defer rows.Close()
	var out []legAirline
	for rows.Next() {
		var al legAirline
		var stops int16
		if err := rows.Scan(&al.ID, &al.Name, &al.IATA, &al.Codeshare, &stops); err != nil {
			t.Fatalf("leg airlines %s-%s: %v", src, dst, err)
		}
		al.Stops = int(stops)
		out = append(out, al)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("leg airlines %s-%s: %v", src, dst, err)
	}
	return out
}

func testConnMaxStops2(t *testing.T, a *api, pool *pgxpool.Pool) {
	q := "from=TLV&to=JFK&max_stops=2"
	c := getConn(t, a, q, 1.5)
	checkRows(t, pool, q, c, rows(1, 2, 3, 4, 5, 6, 7, 8))
	checkAllAirlines(t, pool, q, c)
}

func testConnDefault(t *testing.T, a *api, pool *pgxpool.Pool) {
	q := "from=TLV&to=JFK"
	c := getConn(t, a, q, 1.5)
	checkRows(t, pool, q, c, rows(1, 2, 3, 5, 7))
	checkAllAirlines(t, pool, q, c)
	// The explicit defaults give the same answer.
	var d connections
	a.ok(t, "/connections", "/connections?from=TLV&to=JFK&max_stops=1&max_detour=1.5&same_airline=false&limit=20", &d)
	if !equalStrings(paths(d), paths(c)) {
		t.Errorf("explicit defaults: %v, implicit: %v", paths(d), paths(c))
	}
}

func testConnDirect(t *testing.T, a *api, pool *pgxpool.Pool) {
	q := "from=TLV&to=JFK&max_stops=0"
	c := getConn(t, a, q, 1.5)
	checkRows(t, pool, q, c, rows(1))
	if len(c.Items) != 1 || len(c.Items[0].Legs) != 1 {
		return
	}
	als := c.Items[0].Legs[0].Airlines
	if len(als) != 1 || str(als[0].IATA) != "LY" || als[0].ID != 1 || als[0].Name != "El Al Israel Airlines" {
		t.Errorf("%s: direct leg airlines %+v, want only El Al (LY)", q, als)
	}
}

func testConnDetour3(t *testing.T, a *api, pool *pgxpool.Pool) {
	q := "from=TLV&to=JFK&max_stops=2&max_detour=3"
	c := getConn(t, a, q, 3)
	checkRows(t, pool, q, c, rows(1, 2, 3, 4, 5, 6, 7, 8, 9))
}

// max_detour=1 keeps only itineraries with total <= direct: the direct
// route (whose distance_km is the same great-circle distance).
func testConnDetour1(t *testing.T, a *api, pool *pgxpool.Pool) {
	q := "from=TLV&to=JFK&max_stops=2&max_detour=1"
	c := getConn(t, a, q, 1)
	checkRows(t, pool, q, c, rows(1))
}

func testConnLegAirlines(t *testing.T, a *api) {
	q := "from=TLV&to=JFK"
	c := getConn(t, a, q, 1.5)
	for _, it := range c.Items {
		if it.path() != "TLV-FRA-JFK" {
			continue
		}
		als := it.Legs[0].Airlines
		if len(als) != 2 {
			t.Fatalf("TLV->FRA leg airlines %+v, want El Al and Lufthansa", als)
		}
		if als[0].Name != "El Al Israel Airlines" || !als[0].Codeshare || als[0].Stops != 0 {
			t.Errorf("TLV->FRA first airline %+v, want El Al with codeshare: true (ordered by name)", als[0])
		}
		if als[1].Name != "Lufthansa" || als[1].Codeshare || str(als[1].IATA) != "LH" {
			t.Errorf("TLV->FRA second airline %+v, want Lufthansa with codeshare: false", als[1])
		}
		return
	}
	t.Fatalf("%s: no TLV-FRA-JFK itinerary in %v", q, paths(c))
}

func testConnSameAirline(t *testing.T, a *api, pool *pgxpool.Pool) {
	q := "from=TLV&to=JFK&same_airline=true&max_stops=2"
	c := getConn(t, a, q, 1.5)
	checkRows(t, pool, q, c, rows(1, 2, 3, 6, 7))
	wantAirline := map[string]string{
		"TLV-JFK":         "El Al Israel Airlines",
		"TLV-LHR-JFK":     "British Airways",
		"TLV-FRA-JFK":     "Lufthansa",
		"TLV-FRA-IST-JFK": "Lufthansa",
		"TLV-DXB-JFK":     "Emirates",
	}
	for _, it := range c.Items {
		name := wantAirline[it.path()]
		for _, l := range it.Legs {
			if len(l.Airlines) != 1 || l.Airlines[0].Name != name {
				t.Errorf("%s %s: leg %s-%s airlines %+v, want only %s", q, it.path(), l.Src.Ident, l.Dst.Ident, l.Airlines, name)
				continue
			}
			wantStops := 0
			if l.Src.Ident == "LTFM" && l.Dst.Ident == "KJFK" {
				wantStops = 1
			}
			if l.Airlines[0].Stops != wantStops {
				t.Errorf("%s %s: leg %s-%s airline stops %d, want %d", q, it.path(), l.Src.Ident, l.Dst.Ident, l.Airlines[0].Stops, wantStops)
			}
		}
	}
}

func testConnLimit(t *testing.T, a *api) {
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"from=TLV&to=JFK&max_stops=2&limit=3", []string{"TLV-JFK", "TLV-LHR-JFK", "TLV-FRA-JFK"}},
		{"from=TLV&to=JFK&max_stops=2&limit=1", []string{"TLV-JFK"}},
		{"from=TLV&to=JFK&max_stops=2&max_detour=3&limit=50", nil},
	} {
		c := getConn(t, a, tc.q, 3)
		if tc.want == nil {
			if len(c.Items) != 9 {
				t.Errorf("%s: %d items, want 9", tc.q, len(c.Items))
			}
			continue
		}
		if got := paths(c); !equalStrings(got, tc.want) {
			t.Errorf("%s: %v, want %v (limit applied after sorting)", tc.q, got, tc.want)
		}
	}
}

// from/to resolve like /airports/{code}: IATA or ident, case-insensitive.
func testConnCodes(t *testing.T, a *api) {
	want := paths(getConn(t, a, "from=TLV&to=JFK", 1.5))
	for _, q := range []string{"from=LLBG&to=KJFK", "from=tlv&to=jfk", "from=llbg&to=JFK"} {
		c := getConn(t, a, q, 1.5)
		if got := paths(c); !equalStrings(got, want) {
			t.Errorf("%s: %v, want %v", q, got, want)
		}
		if c.From.Ident != "LLBG" || c.To.Ident != "KJFK" {
			t.Errorf("%s: from %s to %s", q, c.From.Ident, c.To.Ident)
		}
	}
	// ETM->JFK has no direct route but connects via TLV (fixture note).
	c := getConn(t, a, "from=ETM&to=JFK", 1.5)
	if len(c.Items) == 0 || c.Items[0].path() != "ETM-TLV-JFK" {
		t.Errorf("ETM->JFK: %v, want ETM-TLV-JFK first", paths(c))
	}
	for _, it := range c.Items {
		if it.Stops == 0 {
			t.Errorf("ETM->JFK: a direct itinerary %s, but there is no direct route", it.path())
		}
	}
}

func testConnNoPath(t *testing.T, a *api) {
	q := "/connections?from=LLHZ&to=JFK"
	m := a.raw(t, "/connections", q)
	items, ok := m["items"].([]any)
	if !ok || len(items) != 0 {
		t.Errorf("GET %s: items %v, want [] (no path is not an error)", q, m["items"])
	}
	var c connections
	a.ok(t, "/connections", q, &c)
	if c.From.Ident != "LLHZ" || c.To.Ident != "KJFK" || c.DirectDistanceKm <= 0 {
		t.Errorf("GET %s: from %s to %s direct %v", q, c.From.Ident, c.To.Ident, c.DirectDistanceKm)
	}
	// Edges are directed: TLV->IST exists, IST->TLV doesn't.
	var d connections
	a.ok(t, "/connections", "/connections?from=IST&to=TLV&max_stops=0", &d)
	if len(d.Items) != 0 {
		t.Errorf("IST->TLV max_stops=0: %v, want none (edges are directed)", paths(d))
	}
}

func testConnErrors(t *testing.T, a *api) {
	for _, tc := range []struct{ q, rule string }{
		{"to=JFK", "from is required"},
		{"from=TLV", "to is required"},
		{"", "from and to are required"},
		{"from=T!V&to=JFK", "from must match ^[A-Za-z0-9-]+$"},
		{"from=TL&to=JFK", "from minLength is 3"},
		{"from=TLV&to=ABCDEFGHIJK", "to maxLength is 10"},
		{"from=TLV&to=LLBG", "from and to resolve to the same airport"},
		{"from=TLV&to=TLV", "from and to are the same airport"},
		{"from=tlv&to=TLV", "from and to are the same airport (case-insensitive)"},
		{"from=TLV&to=JFK&max_stops=3", "max_stops not in 0-2"},
		{"from=TLV&to=JFK&max_stops=-1", "max_stops not in 0-2"},
		{"from=TLV&to=JFK&max_stops=abc", "max_stops is an integer"},
		{"from=TLV&to=JFK&max_stops=1.5", "max_stops is an integer"},
		{"from=TLV&to=JFK&max_detour=0.9", "max_detour not in 1-3"},
		{"from=TLV&to=JFK&max_detour=3.1", "max_detour not in 1-3"},
		{"from=TLV&to=JFK&max_detour=abc", "max_detour is a number"},
		{"from=TLV&to=JFK&limit=0", "limit not in 1-50"},
		{"from=TLV&to=JFK&limit=51", "limit not in 1-50"},
		{"from=TLV&to=JFK&limit=abc", "limit is an integer"},
		{"from=TLV&to=JFK&same_airline=maybe", "same_airline not a boolean"},
		{"from=TLV&to=JFK&same_airline=1", "booleans accept only true and false (M2 rule)"},
	} {
		t.Run("400/"+tc.q, func(t *testing.T) {
			a.problem(t, "/connections?"+tc.q, http.StatusBadRequest, tc.rule)
		})
	}
	for _, tc := range []struct{ q, code string }{
		{"from=XXX&to=JFK", "XXX"},
		{"from=TLV&to=XXX", "XXX"},
		{"from=JFK&to=ZZZZ", "ZZZZ"},
	} {
		t.Run("404/"+tc.q, func(t *testing.T) {
			detail := a.problemDetail(t, "/connections?"+tc.q, http.StatusNotFound, "an unknown airport gives 404")
			if !strings.Contains(strings.ToUpper(detail), tc.code) {
				t.Errorf("404 detail %q; spec: detail names the code %s", detail, tc.code)
			}
		})
	}
	// Valid boundaries.
	for _, q := range []string{
		"from=TLV&to=JFK&max_stops=0", "from=TLV&to=JFK&max_stops=2",
		"from=TLV&to=JFK&max_detour=1", "from=TLV&to=JFK&max_detour=3", "from=TLV&to=JFK&max_detour=2.5",
		"from=TLV&to=JFK&limit=1", "from=TLV&to=JFK&limit=50",
		"from=TLV&to=JFK&same_airline=false", "from=TLV&to=JFK&same_airline=true",
	} {
		t.Run("200/"+q, func(t *testing.T) { a.ok(t, "/connections", "/connections?"+q, nil) })
	}
}

// testConnEnginesAgree is the spec's "both must return identical results"
// check: every ordered airport pair, several parameter sets.
func testConnEnginesAgree(t *testing.T, mem, sql *api) {
	codes := []string{"LLBG", "LLER", "LLHZ", "EGLL", "EGKK", "LFPG", "EDDF", "KJFK", "OMDB", "LTFM"}
	params := []string{"", "&max_stops=2&max_detour=3", "&max_stops=2&same_airline=true", "&max_stops=0", "&max_stops=2&max_detour=3&same_airline=true"}
	for _, from := range codes {
		for _, to := range codes {
			if from == to {
				continue
			}
			for _, p := range params {
				q := "/connections?from=" + from + "&to=" + to + p
				rm, rs := mem.get(t, q), sql.get(t, q)
				if rm.status != http.StatusOK || rs.status != http.StatusOK {
					t.Fatalf("GET %s: memory %d, sql %d, want 200", q, rm.status, rs.status)
				}
				var vm, vs any
				if err := json.Unmarshal(rm.body, &vm); err != nil {
					t.Fatalf("memory %s: %v", q, err)
				}
				if err := json.Unmarshal(rs.body, &vs); err != nil {
					t.Fatalf("sql %s: %v", q, err)
				}
				if !reflect.DeepEqual(vm, vs) {
					t.Errorf("GET %s: engines differ\n memory %s\n sql    %s", q, rm.body, rs.body)
				}
			}
		}
	}
}
