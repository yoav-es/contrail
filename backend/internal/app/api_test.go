package app_test

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/yoav-es/contrail/backend/internal/app"
	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestAPI runs every integration test against ONE PostGIS container with
// the static_small fixture. testdb.Start registers the container's removal
// with t.Cleanup, which runs when TestAPI ends, i.e. after all subtests
// (parallel ones included). The tests only read, so they share safely.
//
// Every fixture example in docs/specs/api-static.md has a subtest here.
func TestAPI(t *testing.T) {
	pool := testdb.Start(t, testdb.WithFixture("static_small"))
	a := api{h: app.NewHandler(pool, discardLogger())}

	t.Run("health", func(t *testing.T) { testHealth(t, a) })
	t.Run("countries", func(t *testing.T) { testCountries(t, a) })
	t.Run("airports", func(t *testing.T) { testAirports(t, a) })
	t.Run("nearby", func(t *testing.T) { testNearby(t, a) })
	t.Run("airport", func(t *testing.T) { testAirportDetail(t, a) })
	t.Run("airport_routes", func(t *testing.T) { testAirportRoutes(t, a) })
	t.Run("airlines", func(t *testing.T) { testAirlines(t, a) })
	t.Run("airline", func(t *testing.T) { testAirlineDetail(t, a) })
	t.Run("airline_routes", func(t *testing.T) { testAirlineRoutes(t, a) })
	t.Run("pagination", func(t *testing.T) { testPagination(t, a) })
	t.Run("errors", func(t *testing.T) { testErrors(t, a) })
}

func testHealth(t *testing.T, a api) {
	if got := getJSON[map[string]string](t, a, "/healthz"); got["status"] != "ok" {
		t.Errorf("healthz = %v", got)
	}
	if got := getJSON[map[string]string](t, a, "/readyz"); got["status"] != "ready" {
		t.Errorf("readyz = %v", got)
	}
}

func testCountries(t *testing.T, a api) {
	got := getJSON[model.List[model.Country]](t, a, "/countries")
	var names []string
	for _, c := range got.Items {
		names = append(names, c.Name)
	}
	want := []string{"France", "Germany", "Israel", "Turkey", "United Arab Emirates", "United Kingdom", "United States"}
	if !equal(names, want) {
		t.Errorf("countries = %v, want %v", names, want)
	}
	if il := got.Items[2]; il != (model.Country{Code: "IL", Name: "Israel", Continent: "AS"}) {
		t.Errorf("Israel = %+v", il)
	}
}

func testAirports(t *testing.T, a api) {
	tests := []struct {
		name  string
		query string
		want  []string // exact codes in order; nil to skip
		first string   // expected first item; "" to skip
	}{
		// Spec fixture examples.
		{"q=tlv first TLV", "q=tlv", nil, "TLV"},
		{"q=london by municipality", "q=london", []string{"LHR", "LGW"}, ""},
		{"q=gurion", "q=gurion", nil, "TLV"},
		// More of the spec.
		{"q exact ICAO, any case", "q=llbg", nil, "TLV"},
		{"q exact ident without IATA", "q=LLHZ", nil, "LLHZ"},
		{"q is trimmed", "q=" + url.QueryEscape("  tlv  "), nil, "TLV"},
		{"q fuzzy typo", "q=" + url.QueryEscape("Herzliyya"), nil, "LLHZ"},
		{"q no match", "q=zzzzqqq", []string{}, ""},
		{"q LIKE wildcards are literal", "q=" + url.QueryEscape("%_%"), []string{}, ""},
		{"browse: type rank, then name", "",
			[]string{"TLV", "CDG", "DXB", "FRA", "IST", "JFK", "LGW", "LHR", "ETM", "LLHZ"}, ""},
		{"country", "country=IL", []string{"TLV", "ETM", "LLHZ"}, ""},
		{"type single", "type=small_airport", []string{"LLHZ"}, ""},
		{"type repeated is any-of", "type=medium_airport&type=small_airport", []string{"ETM", "LLHZ"}, ""},
		{"type seaplane none", "type=seaplane_base", []string{}, ""},
		{"has_routes=false", "has_routes=false", []string{"LLHZ"}, ""},
		{"has_routes=true", "has_routes=true&country=IL", []string{"TLV", "ETM"}, ""},
		{"q with filters", "q=london&type=large_airport&country=GB", []string{"LHR", "LGW"}, ""},
		{"q with excluding filter", "q=london&country=IL", []string{}, ""},
		{"unknown params ignored", "foo=bar&country=IL", []string{"TLV", "ETM", "LLHZ"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getJSON[model.Page[model.AirportSummary]](t, a, "/airports?"+tt.query)
			c := codes(got.Items)
			if tt.want != nil && !equal(c, tt.want) {
				t.Errorf("codes = %v, want %v", c, tt.want)
			}
			if tt.first != "" && (len(c) == 0 || c[0] != tt.first) {
				t.Errorf("codes = %v, want %s first", c, tt.first)
			}
			if got.NextCursor != nil {
				t.Errorf("next_cursor = %q, want null (everything fits one page)", *got.NextCursor)
			}
		})
	}

	t.Run("summary shape", func(t *testing.T) {
		got := getJSON[model.Page[model.AirportSummary]](t, a, "/airports?q=TLV")
		tlv := got.Items[0]
		if tlv.Ident != "LLBG" || tlv.Name != "Ben Gurion International Airport" ||
			tlv.Type != "large_airport" || *tlv.Municipality != "Tel Aviv" || tlv.CountryCode != "IL" ||
			tlv.Location != (model.Location{Lat: 32.0114, Lon: 34.8867}) {
			t.Errorf("TLV = %+v", tlv)
		}
	})

	t.Run("empty result is items [] and next_cursor null", func(t *testing.T) {
		raw := getRaw(t, a, "/airports?q=zzzzqqq")
		items, ok := raw["items"].([]any)
		if !ok || len(items) != 0 || !hasNull(raw, "next_cursor") {
			t.Errorf("body = %v", raw)
		}
	})

	t.Run("nullable fields present as null", func(t *testing.T) {
		raw := getRaw(t, a, "/airports?type=small_airport")
		llhz := raw["items"].([]any)[0].(map[string]any)
		if !hasNull(llhz, "iata") {
			t.Errorf("LLHZ iata should be null: %v", llhz)
		}
	})
}

func testNearby(t *testing.T, a api) {
	t.Run("spec example", func(t *testing.T) {
		got := getJSON[model.List[model.NearbyAirport]](t, a, "/airports/nearby?lat=32.0&lon=34.85&radius_km=50")
		if len(got.Items) != 2 {
			t.Fatalf("items = %+v, want TLV and LLHZ", got.Items)
		}
		for i, want := range []struct {
			code string
			km   float64
		}{{"TLV", 3.7}, {"LLHZ", 20.1}} {
			it := got.Items[i]
			if code(it.AirportSummary) != want.code || it.DistanceKm != want.km {
				t.Errorf("item %d = %s %.3f km, want %s %.1f km", i, code(it.AirportSummary), it.DistanceKm, want.code, want.km)
			}
		}
	})

	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{"default radius 100 km", "lat=32.0&lon=34.85", []string{"TLV", "LLHZ"}},
		{"bigger radius reaches Eilat", "lat=32.0&lon=34.85&radius_km=300", []string{"TLV", "LLHZ", "ETM"}},
		{"limit", "lat=32.0&lon=34.85&limit=1", []string{"TLV"}},
		{"type filter", "lat=32.0&lon=34.85&type=small_airport", []string{"LLHZ"}},
		{"nothing nearby", "lat=-60&lon=-120", []string{}},
		{"London, any type", "lat=51.5&lon=-0.12&radius_km=60", []string{"LHR", "LGW"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getJSON[model.List[model.NearbyAirport]](t, a, "/airports/nearby?"+tt.query)
			var c []string
			for _, it := range got.Items {
				c = append(c, code(it.AirportSummary))
			}
			if c == nil {
				c = []string{}
			}
			if !equal(c, tt.want) {
				t.Errorf("codes = %v, want %v", c, tt.want)
			}
		})
	}

	t.Run("empty list is []", func(t *testing.T) {
		raw := getRaw(t, a, "/airports/nearby?lat=-60&lon=-120")
		if items, ok := raw["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("body = %v", raw)
		}
	})
}

func testAirportDetail(t *testing.T, a api) {
	t.Run("TLV stats and detail", func(t *testing.T) {
		got := getJSON[model.Airport](t, a, "/airports/TLV")
		wantStats := model.AirportStats{RoutesOut: 10, RoutesIn: 8, Destinations: 7, Airlines: 5}
		if got.Stats != wantStats {
			t.Errorf("stats = %+v, want %+v", got.Stats, wantStats)
		}
		if got.Country != (model.Country{Code: "IL", Name: "Israel", Continent: "AS"}) {
			t.Errorf("country = %+v", got.Country)
		}
		if got.Ident != "LLBG" || *got.ICAO != "LLBG" || *got.RegionCode != "IL-M" ||
			*got.ElevationFt != 135 || !got.ScheduledService ||
			got.Location != (model.Location{Lat: 32.0114, Lon: 34.8867}) {
			t.Errorf("TLV = %+v", got)
		}
	})

	for _, c := range []string{"tlv", "Tlv", "TLV", "LLBG", "llbg"} {
		t.Run("code "+c+" is TLV", func(t *testing.T) {
			if got := getJSON[model.Airport](t, a, "/airports/"+c); got.Ident != "LLBG" {
				t.Errorf("ident = %q", got.Ident)
			}
		})
	}

	t.Run("LLHZ without IATA", func(t *testing.T) {
		raw := getRaw(t, a, "/airports/LLHZ")
		if !hasNull(raw, "iata") || raw["ident"] != "LLHZ" || raw["scheduled_service"] != false {
			t.Errorf("LLHZ = %v", raw)
		}
		if s := field(raw, "stats", "routes_out"); s != float64(0) {
			t.Errorf("stats.routes_out = %v, want 0", s)
		}
		if c := field(raw, "country", "code"); c != "IL" {
			t.Errorf("country.code = %v", c)
		}
	})

	t.Run("unknown codes are 404", func(t *testing.T) {
		wantProblem(t, a, "/airports/XYZ", http.StatusNotFound, `airport "XYZ" not found`)
		wantProblem(t, a, "/airports/ZZZZ", http.StatusNotFound, "not found")
		wantProblem(t, a, "/airports/ab", http.StatusNotFound, "not found")              // too short to be a code
		wantProblem(t, a, "/airports/"+url.PathEscape("a b c"), http.StatusNotFound, "") // not a code pattern
	})
}

func testAirportRoutes(t *testing.T, a api) {
	t.Run("TLV out, spec example", func(t *testing.T) {
		got := getJSON[model.AirportRoutes](t, a, "/airports/TLV/routes")
		if got.Airport.Ident != "LLBG" {
			t.Errorf("airport = %+v", got.Airport)
		}
		var order []string
		for _, d := range got.Items {
			order = append(order, code(d.Airport))
		}
		if want := []string{"ETM", "FRA", "LHR", "IST", "DXB", "CDG", "JFK"}; !equal(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}

		type al struct {
			name      string
			codeshare bool
		}
		wantAirlines := map[string][]al{
			"ETM": {{"El Al Israel Airlines", false}, {"Unknown Charter", false}},
			"FRA": {{"El Al Israel Airlines", true}, {"Lufthansa", false}},
			"LHR": {{"British Airways", false}, {"El Al Israel Airlines", false}},
			"IST": {{"El Al Israel Airlines", false}},
		}
		wantKm := map[string]float64{"ETM": 253.9, "FRA": 2955.4, "LHR": 3593.1}
		for _, d := range got.Items {
			c := code(d.Airport)
			if want, ok := wantAirlines[c]; ok {
				var gotAl []al
				for _, x := range d.Airlines {
					gotAl = append(gotAl, al{x.Name, x.Codeshare})
				}
				if !equal(gotAl, want) {
					t.Errorf("%s airlines = %v, want %v", c, gotAl, want)
				}
			}
			if km, ok := wantKm[c]; ok && d.DistanceKm != km {
				t.Errorf("%s distance = %v, want %v", c, d.DistanceKm, km)
			}
		}
	})

	t.Run("equipment is [] and iata null for Unknown Charter", func(t *testing.T) {
		raw := getRaw(t, a, "/airports/TLV/routes?direction=out")
		etm := raw["items"].([]any)[0].(map[string]any)
		charter := etm["airlines"].([]any)[1].(map[string]any)
		eq, ok := charter["equipment"].([]any)
		if charter["name"] != "Unknown Charter" || !ok || len(eq) != 0 || !hasNull(charter, "iata") {
			t.Errorf("charter = %v", charter)
		}
	})

	t.Run("TLV in", func(t *testing.T) {
		got := getJSON[model.AirportRoutes](t, a, "/airports/tlv/routes?direction=in")
		total := 0
		for _, d := range got.Items {
			total += len(d.Airlines)
		}
		// routes_in = 8 from 7 origins; LHR (El Al + BA) is the only pair with 2.
		if len(got.Items) != 7 || total != 8 || code(got.Items[0].Airport) != "LHR" {
			t.Errorf("in: %d items, %d routes, first %s", len(got.Items), total, code(got.Items[0].Airport))
		}
	})

	t.Run("IST in: one-way route shows only inbound side", func(t *testing.T) {
		got := getJSON[model.AirportRoutes](t, a, "/airports/IST/routes?direction=in")
		var order []string
		for _, d := range got.Items {
			order = append(order, code(d.Airport))
		}
		if !equal(order, []string{"TLV", "FRA"}) { // one airline each: nearest first
			t.Errorf("IST in = %v", order)
		}
	})

	t.Run("no routes is items []", func(t *testing.T) {
		raw := getRaw(t, a, "/airports/LLHZ/routes")
		if items, ok := raw["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("body = %v", raw)
		}
		if field(raw, "airport", "ident") != "LLHZ" {
			t.Errorf("airport = %v", raw["airport"])
		}
	})

	t.Run("errors", func(t *testing.T) {
		wantProblem(t, a, "/airports/TLV/routes?direction=sideways", http.StatusBadRequest, "direction")
		wantProblem(t, a, "/airports/XYZ/routes", http.StatusNotFound, `airport "XYZ" not found`)
	})
}

func testAirlines(t *testing.T, a api) {
	tests := []struct {
		name  string
		query string
		want  []string
		first string
	}{
		{"browse order by routes", "", []string{
			"El Al Israel Airlines", "British Airways", "Lufthansa", "Emirates",
			"Unknown Charter", "Sun d'Or International Airlines"}, ""},
		{"q=ly El Al first", "q=ly", nil, "El Al Israel Airlines"},
		{"q exact ICAO", "q=baw", nil, "British Airways"},
		{"q fuzzy name", "q=lufthansa", nil, "Lufthansa"},
		{"q substring", "q=charter", []string{"Unknown Charter"}, ""},
		{"active=false", "active=false", []string{"Sun d'Or International Airlines"}, ""},
		{"active=true", "active=true", []string{
			"El Al Israel Airlines", "British Airways", "Lufthansa", "Emirates", "Unknown Charter"}, ""},
		{"country", "country=IL", []string{"El Al Israel Airlines", "Sun d'Or International Airlines"}, ""},
		{"country and active", "country=IL&active=true", []string{"El Al Israel Airlines"}, ""},
		{"q no match", "q=zzzzqqq", []string{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getJSON[model.Page[model.AirlineSummary]](t, a, "/airlines?"+tt.query)
			n := airlineNames(got.Items)
			if tt.want != nil && !equal(n, tt.want) {
				t.Errorf("names = %v, want %v", n, tt.want)
			}
			if tt.first != "" && (len(n) == 0 || n[0] != tt.first) {
				t.Errorf("names = %v, want %s first", n, tt.first)
			}
		})
	}

	t.Run("summary nulls", func(t *testing.T) {
		raw := getRaw(t, a, "/airlines?q=charter")
		c := raw["items"].([]any)[0].(map[string]any)
		for _, k := range []string{"iata", "icao", "country_code"} {
			if !hasNull(c, k) {
				t.Errorf("%s should be null: %v", k, c)
			}
		}
	})
}

func testAirlineDetail(t *testing.T, a api) {
	t.Run("El Al stats", func(t *testing.T) {
		got := getJSON[model.Airline](t, a, "/airlines/1")
		if got.Stats != (model.AirlineStats{Routes: 10, Airports: 7, Countries: 6}) {
			t.Errorf("stats = %+v", got.Stats)
		}
		if got.Country == nil || *got.Country != (model.Country{Code: "IL", Name: "Israel", Continent: "AS"}) {
			t.Errorf("country = %+v", got.Country)
		}
		if *got.IATA != "LY" || *got.ICAO != "ELY" || *got.Callsign != "ELAL" || got.Alias != nil || !got.Active {
			t.Errorf("El Al = %+v", got)
		}
	})

	t.Run("airline 6 without country", func(t *testing.T) {
		raw := getRaw(t, a, "/airlines/6")
		for _, k := range []string{"country", "country_code", "iata", "icao", "alias", "callsign"} {
			if !hasNull(raw, k) {
				t.Errorf("%s should be null: %v", k, raw)
			}
		}
		if field(raw, "stats", "routes") != float64(1) {
			t.Errorf("stats = %v", raw["stats"])
		}
	})

	t.Run("inactive airline 5", func(t *testing.T) {
		got := getJSON[model.Airline](t, a, "/airlines/5")
		if got.Active || got.Stats != (model.AirlineStats{}) {
			t.Errorf("airline 5 = %+v", got)
		}
	})

	t.Run("errors", func(t *testing.T) {
		wantProblem(t, a, "/airlines/999", http.StatusNotFound, "airline 999 not found")
		for _, id := range []string{"abc", "0", "-1", "1.5", "99999999999999999999"} {
			wantProblem(t, a, "/airlines/"+id, http.StatusBadRequest, "id")
		}
	})
}

func testAirlineRoutes(t *testing.T, a api) {
	t.Run("El Al network order", func(t *testing.T) {
		got := getJSON[model.AirlineRoutes](t, a, "/airlines/1/routes")
		if got.Airline.ID != 1 || got.Airline.Name != "El Al Israel Airlines" {
			t.Errorf("airline = %+v", got.Airline)
		}
		var pairs []string
		for _, r := range got.Items {
			pairs = append(pairs, code(r.Src)+"-"+code(r.Dst))
		}
		want := []string{"CDG-TLV", "ETM-TLV", "JFK-TLV", "LHR-TLV",
			"TLV-CDG", "TLV-ETM", "TLV-FRA", "TLV-IST", "TLV-JFK", "TLV-LHR"}
		if !equal(pairs, want) {
			t.Errorf("routes = %v, want %v", pairs, want)
		}
		for _, r := range got.Items {
			if code(r.Src) == "TLV" && code(r.Dst) == "FRA" && !r.Codeshare {
				t.Error("TLV-FRA should be a codeshare")
			}
			if code(r.Src) == "TLV" && code(r.Dst) == "JFK" && !equal(r.Equipment, []string{"789", "77W"}) {
				t.Errorf("TLV-JFK equipment = %v", r.Equipment)
			}
			if r.DistanceKm != math.Round(r.DistanceKm*10)/10 {
				t.Errorf("distance %v not rounded to 1 decimal", r.DistanceKm)
			}
		}
	})

	t.Run("one-stop route", func(t *testing.T) {
		got := getJSON[model.AirlineRoutes](t, a, "/airlines/3/routes")
		stops := map[string]int16{}
		for _, r := range got.Items {
			stops[code(r.Src)+"-"+code(r.Dst)] = r.Stops
		}
		if stops["IST-JFK"] != 1 || stops["FRA-TLV"] != 0 {
			t.Errorf("stops = %v", stops)
		}
	})

	t.Run("inactive airline without routes is items []", func(t *testing.T) {
		raw := getRaw(t, a, "/airlines/5/routes")
		if items, ok := raw["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("body = %v", raw)
		}
		if field(raw, "airline", "active") != false {
			t.Errorf("airline = %v", raw["airline"])
		}
	})

	t.Run("errors", func(t *testing.T) {
		wantProblem(t, a, "/airlines/999/routes", http.StatusNotFound, "not found")
		wantProblem(t, a, "/airlines/x/routes", http.StatusBadRequest, "id")
	})
}

// testPagination follows next_cursor to the end for many page sizes and
// checks that the pages together equal the single-page result: every row
// exactly once, in the same order.
func testPagination(t *testing.T, a api) {
	airportQueries := []string{"", "q=airport", "q=london", "q=international&type=large_airport", "country=IL", "has_routes=true"}
	for _, q := range airportQueries {
		all := getJSON[model.Page[model.AirportSummary]](t, a, "/airports?limit=200&"+q)
		want := codes(all.Items)
		for _, limit := range []int{1, 2, 3, 7, len(want), len(want) + 1} {
			if limit < 1 {
				continue
			}
			t.Run(fmt.Sprintf("airports %q limit %d", q, limit), func(t *testing.T) {
				got := collect(t, a, "/airports", q, limit, func(p model.Page[model.AirportSummary]) []string {
					return codes(p.Items)
				})
				if !equal(got, want) {
					t.Errorf("paged = %v, want %v", got, want)
				}
			})
		}
	}

	airlineQueries := []string{"", "q=air", "active=true", "country=IL"}
	for _, q := range airlineQueries {
		all := getJSON[model.Page[model.AirlineSummary]](t, a, "/airlines?limit=200&"+q)
		want := airlineNames(all.Items)
		for _, limit := range []int{1, 2, 4, len(want)} {
			if limit < 1 {
				continue
			}
			t.Run(fmt.Sprintf("airlines %q limit %d", q, limit), func(t *testing.T) {
				got := collect(t, a, "/airlines", q, limit, func(p model.Page[model.AirlineSummary]) []string {
					return airlineNames(p.Items)
				})
				if !equal(got, want) {
					t.Errorf("paged = %v, want %v", got, want)
				}
			})
		}
	}

	t.Run("default limit is 50", func(t *testing.T) {
		// The fixture has 10 airports, so one page and no cursor.
		got := getJSON[model.Page[model.AirportSummary]](t, a, "/airports")
		if len(got.Items) != 10 || got.NextCursor != nil {
			t.Errorf("%d items, cursor %v", len(got.Items), got.NextCursor)
		}
	})
}

// collect pages through path?query with the given limit and returns the
// names of all items in order. It fails on duplicates and on a full page
// count that would mean a cursor loop.
func collect[T any](t *testing.T, a api, path, query string, limit int, names func(model.Page[T]) []string) []string {
	t.Helper()
	all := []string{}
	seen := map[string]bool{}
	cursor := ""
	for range 100 {
		u := fmt.Sprintf("%s?limit=%d&%s", path, limit, query)
		if cursor != "" {
			u += "&cursor=" + url.QueryEscape(cursor)
		}
		page := getJSON[model.Page[T]](t, a, u)
		n := names(page)
		if len(n) > limit {
			t.Fatalf("page has %d items, limit %d", len(n), limit)
		}
		for _, x := range n {
			if seen[x] {
				t.Fatalf("%s returned twice", x)
			}
			seen[x] = true
		}
		all = append(all, n...)
		if page.NextCursor == nil {
			return all
		}
		if len(n) != limit {
			t.Fatalf("short page (%d of %d) but next_cursor set", len(n), limit)
		}
		cursor = *page.NextCursor
	}
	t.Fatal("more than 100 pages: cursor loop?")
	return nil
}

func testErrors(t *testing.T, a api) {
	browse := getJSON[model.Page[model.AirportSummary]](t, a, "/airports?limit=1").NextCursor
	search := getJSON[model.Page[model.AirportSummary]](t, a, "/airports?limit=1&q=airport").NextCursor
	airline := getJSON[model.Page[model.AirlineSummary]](t, a, "/airlines?limit=1").NextCursor
	if browse == nil || search == nil || airline == nil {
		t.Fatal("expected cursors for limit=1")
	}
	tampered := []byte(*browse)
	tampered[len(tampered)/2] ^= 0x01 // flip one character
	if string(tampered) == *browse {
		t.Fatal("tamper did nothing")
	}

	tests := []struct {
		path   string
		detail string
	}{
		{"/airports?limit=0", "limit"},
		{"/airports?limit=201", "limit"},
		{"/airports?limit=abc", "limit"},
		{"/airports?limit=", "limit"},
		{"/airports?country=isr", "country"},
		{"/airports?country=il", "country"},
		{"/airports?type=heliport", "type"},
		{"/airports?type=large_airport&type=closed", "type"},
		{"/airports?has_routes=yes", "has_routes"},
		{"/airports?q=", "q"},
		{"/airports?q=%20%20", "q"},
		{"/airports?q=" + strings.Repeat("a", 101), "q"},
		{"/airports?cursor=not-a-cursor", "cursor"},
		{"/airports?cursor=" + url.QueryEscape(string(tampered)), "cursor"},
		{"/airports?q=airport&cursor=" + url.QueryEscape(*browse), "cursor"}, // browse cursor in search mode
		{"/airports?cursor=" + url.QueryEscape(*search), "cursor"},           // search cursor in browse mode
		{"/airports?cursor=" + url.QueryEscape(*airline), "cursor"},          // another list's cursor
		{"/airlines?cursor=" + url.QueryEscape(*browse), "cursor"},
		{"/airlines?limit=0", "limit"},
		{"/airlines?active=maybe", "active"},
		{"/airlines?country=isr", "country"},
		{"/airlines?q=", "q"},
		{"/airports/nearby?lat=91&lon=0", "lat"},
		{"/airports/nearby?lat=-91&lon=0", "lat"},
		{"/airports/nearby?lon=0", "lat"},
		{"/airports/nearby?lat=0", "lon"},
		{"/airports/nearby?lat=0&lon=181", "lon"},
		{"/airports/nearby?lat=NaN&lon=0", "lat"},
		{"/airports/nearby?lat=0&lon=0&radius_km=0", "radius_km"},
		{"/airports/nearby?lat=0&lon=0&radius_km=-5", "radius_km"},
		{"/airports/nearby?lat=0&lon=0&radius_km=1001", "radius_km"},
		{"/airports/nearby?lat=0&lon=0&radius_km=abc", "radius_km"},
		{"/airports/nearby?lat=0&lon=0&limit=201", "limit"},
		{"/airports/nearby?lat=0&lon=0&type=castle", "type"},
	}
	for _, tt := range tests {
		t.Run("400 "+tt.path, func(t *testing.T) {
			wantProblem(t, a, tt.path, http.StatusBadRequest, tt.detail)
		})
	}

	t.Run("boundaries are valid", func(t *testing.T) {
		for _, p := range []string{
			"/airports?limit=1", "/airports?limit=200", "/airports?q=" + strings.Repeat("a", 100),
			"/airports/nearby?lat=90&lon=180&radius_km=1000", "/airports/nearby?lat=-90&lon=-180&radius_km=0.001",
		} {
			getJSON[map[string]any](t, a, p)
		}
	})

	t.Run("unknown path is a problem 404", func(t *testing.T) {
		wantProblem(t, a, "/nope", http.StatusNotFound, "not found")
	})
}
