package e2e

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestAPI runs the api binary once against the static_small fixture and
// checks every endpoint and every rule of docs/specs/api-static.md. The
// fixture is read-only, so all subtests share one database and one process.
func TestAPI(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	a := newAPI(startAPI(t, dsn))

	t.Run("health", func(t *testing.T) { testHealth(t, a) })
	t.Run("errors/400", func(t *testing.T) { testBadRequests(t, a) })
	t.Run("errors/404", func(t *testing.T) { testNotFound(t, a) })
	t.Run("boundaries", func(t *testing.T) { testValidBoundaries(t, a) })
	t.Run("unknown_params", func(t *testing.T) { testUnknownParams(t, a) })
	t.Run("countries", func(t *testing.T) { testCountries(t, a) })
	t.Run("airports/list", func(t *testing.T) { testAirportsList(t, a) })
	t.Run("airports/filters", func(t *testing.T) { testAirportsFilters(t, a) })
	t.Run("airports/search", func(t *testing.T) { testAirportsSearch(t, a) })
	t.Run("airports/pagination", func(t *testing.T) { testAirportsPagination(t, a) })
	t.Run("airports/nearby", func(t *testing.T) { testNearby(t, a, pool) })
	t.Run("airports/detail", func(t *testing.T) { testAirportDetail(t, a) })
	t.Run("airports/codes", func(t *testing.T) { testAirportCodes(t, a) })
	t.Run("airports/routes", func(t *testing.T) { testAirportRoutes(t, a, pool) })
	t.Run("airlines/list", func(t *testing.T) { testAirlinesList(t, a) })
	t.Run("airlines/search", func(t *testing.T) { testAirlinesSearch(t, a) })
	t.Run("airlines/pagination", func(t *testing.T) { testAirlinesPagination(t, a) })
	t.Run("airlines/detail", func(t *testing.T) { testAirlineDetail(t, a) })
	t.Run("airlines/routes", func(t *testing.T) { testAirlineRoutes(t, a, pool) })
	t.Run("cursor/tampered", func(t *testing.T) { testTamperedCursor(t, a) })
	t.Run("format", func(t *testing.T) { testFormat(t, a) })
}

// Fixture constants (static_small.sql).
var (
	// GET /airports without q: type rank, then name, then id.
	allAirportsOrdered = []string{
		"LLBG", // Ben Gurion International Airport
		"LFPG", // Charles de Gaulle International Airport
		"OMDB", // Dubai International Airport
		"EDDF", // Frankfurt am Main Airport
		"LTFM", // Istanbul Airport
		"KJFK", // John F Kennedy International Airport
		"EGKK", // London Gatwick Airport
		"EGLL", // London Heathrow Airport
		"LLER", // medium: Ramon
		"LLHZ", // small: Herzliya
	}
	// GET /airlines without q: routes desc, then name, then id.
	allAirlinesOrdered = []int64{1, 2, 3, 4, 6, 5}
)

func testHealth(t *testing.T, a *api) {
	for _, tc := range []struct{ path, want string }{
		{"/healthz", "ok"},
		{"/readyz", "ready"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var s struct{ Status string }
			a.ok(t, tc.path, tc.path, &s)
			if s.Status != tc.want {
				t.Errorf("GET %s: status %q, want %q", tc.path, s.Status, tc.want)
			}
		})
	}
}

func testBadRequests(t *testing.T, a *api) {
	long := strings.Repeat("a", 101)
	cases := []struct{ path, rule string }{
		// Spec examples, one by one.
		{"/airports?limit=0", "limit=0 gives 400"},
		{"/airports?limit=201", "limit=201 gives 400 (max 200)"},
		{"/airports?limit=abc", "limit=abc gives 400"},
		{"/airlines?limit=0", "limit=0 gives 400"},
		{"/airlines?limit=201", "limit=201 gives 400 (max 200)"},
		{"/airlines?limit=abc", "limit=abc gives 400"},
		{"/airports/nearby?lat=91&lon=0", "lat=91 gives 400"},
		{"/airports/nearby?lat=32&lon=34.85&radius_km=0", "radius_km=0 gives 400"},
		{"/airports/nearby?lat=32&lon=34.85&radius_km=1001", "radius_km=1001 gives 400"},
		{"/airports?type=heliport", "an unknown type value gives 400"},
		{"/airports?type=large_airport&type=heliport", "an unknown type value gives 400 (repeated type)"},
		{"/airports/nearby?lat=32&lon=34.85&type=heliport", "an unknown type value gives 400"},
		{"/airports?country=isr", "country=isr gives 400 (must match ^[A-Z]{2}$)"},
		{"/airlines?country=isr", "country=isr gives 400 (must match ^[A-Z]{2}$)"},
		{"/airports?country=il", "country must match ^[A-Z]{2}$ (lowercase fails)"},
		{"/airports?cursor=%21%21%21not-a-cursor", "a malformed cursor gives 400"},
		{"/airlines?cursor=%21%21%21not-a-cursor", "a malformed cursor gives 400"},
		{"/airports/TLV/routes?direction=sideways", "direction=sideways gives 400"},
		{"/airlines/abc", "a non-numeric airline id gives 400"},
		{"/airlines/0", "an airline id <= 0 gives 400"},
		{"/airlines/-1", "an airline id <= 0 gives 400"},
		{"/airlines/abc/routes", "a non-numeric airline id gives 400"},
		{"/airlines/0/routes", "an airline id <= 0 gives 400"},
		// Further invalid values (OpenAPI constraints; "invalid query values give 400").
		{"/airports?limit=-1", "limit minimum is 1"},
		{"/airports?limit=1.5", "limit is an integer"},
		{"/airports/nearby?lat=-91&lon=0", "lat minimum is -90"},
		{"/airports/nearby?lat=0&lon=181", "lon maximum is 180"},
		{"/airports/nearby?lat=0&lon=-181", "lon minimum is -180"},
		{"/airports/nearby?lat=abc&lon=0", "lat is a number"},
		{"/airports/nearby?lon=0", "lat is required"},
		{"/airports/nearby?lat=0", "lon is required"},
		{"/airports/nearby?lat=32&lon=34.85&radius_km=-5", "radius_km must be > 0"},
		{"/airports/nearby?lat=32&lon=34.85&limit=0", "nearby limit minimum is 1"},
		{"/airports/nearby?lat=32&lon=34.85&limit=201", "nearby limit maximum is 200"},
		{"/airports?has_routes=maybe", "has_routes is a boolean"},
		{"/airlines?active=maybe", "active is true or false"},
		{"/airports?q=" + long, "q is 1-100 characters"},
		{"/airlines?q=" + long, "q is 1-100 characters"},
		// Clarifications decided in M2 integration (docs/specs/api-static.md).
		{"/airports?q=", "an empty q gives 400"},
		{"/airports?q=%20%20", "a q of only spaces gives 400"},
		{"/airlines?q=", "an empty q gives 400"},
		{"/airports?has_routes=1", "booleans accept only true and false"},
		{"/airports/ab/routes?direction=sideways", "direction is validated before the airport lookup"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			a.problem(t, tc.path, http.StatusBadRequest, tc.rule)
		})
	}
}

func testNotFound(t *testing.T, a *api) {
	for _, path := range []string{
		"/airports/XYZ",
		"/airports/xyz",
		"/airports/ZZZZ",
		"/airports/LLB",
		"/airports/XYZ/routes",
		"/airports/ZZZZ/routes?direction=in",
		"/airlines/999",
		"/airlines/999/routes",
		// Clarification: a malformed airport code is simply not found.
		"/airports/ab",
		"/airports/a%20b%20c",
		"/airports/ab/routes",
		"/no-such-endpoint",
	} {
		t.Run(path, func(t *testing.T) {
			a.problem(t, path, http.StatusNotFound, "an unknown airport code or airline id gives 404")
		})
	}
}

// Values on the edge of the allowed ranges are valid.
func testValidBoundaries(t *testing.T, a *api) {
	for _, tc := range []struct{ tmpl, path string }{
		{"/airports", "/airports?limit=1"},
		{"/airports", "/airports?limit=200"},
		{"/airlines", "/airlines?limit=1"},
		{"/airlines", "/airlines?limit=200"},
		{"/airports/nearby", "/airports/nearby?lat=90&lon=180&radius_km=1000"},
		{"/airports/nearby", "/airports/nearby?lat=-90&lon=-180&radius_km=0.5"},
		{"/airports/nearby", "/airports/nearby?lat=32&lon=34.85&limit=200"},
		{"/airports", "/airports?q=" + strings.Repeat("a", 100)},
		{"/airports/{code}/routes", "/airports/TLV/routes?direction=out"},
		{"/airports/{code}/routes", "/airports/TLV/routes?direction=in"},
		{"/airlines", "/airlines?active=true"},
		{"/airlines", "/airlines?active=false"},
		{"/airports", "/airports?has_routes=true"},
		{"/airports", "/airports?has_routes=false"},
	} {
		t.Run(tc.path, func(t *testing.T) { a.ok(t, tc.tmpl, tc.path, nil) })
	}
}

func testUnknownParams(t *testing.T, a *api) {
	var plain, extra page[airportSummary]
	a.ok(t, "/airports", "/airports", &plain)
	a.ok(t, "/airports", "/airports?foo=bar&sort=desc", &extra)
	if !equalStrings(idents(plain.Items), idents(extra.Items)) {
		t.Errorf("spec: \"Unknown query parameters are ignored\"; got %v, want %v",
			idents(extra.Items), idents(plain.Items))
	}
	var al page[airlineSummary]
	a.ok(t, "/airlines", "/airlines?foo=bar", &al)
	if len(al.Items) != 6 {
		t.Errorf("/airlines?foo=bar: %d items, want 6 (unknown parameters are ignored)", len(al.Items))
	}
	var c struct{ Items []country }
	a.ok(t, "/countries", "/countries?foo=bar", &c)
	if len(c.Items) != 7 {
		t.Errorf("/countries?foo=bar: %d items, want 7", len(c.Items))
	}
}

func testCountries(t *testing.T, a *api) {
	var got struct{ Items []country }
	a.ok(t, "/countries", "/countries", &got)
	want := []country{
		{"FR", "France", "EU"},
		{"DE", "Germany", "EU"},
		{"IL", "Israel", "AS"},
		{"TR", "Turkey", "AS"},
		{"AE", "United Arab Emirates", "AS"},
		{"GB", "United Kingdom", "EU"},
		{"US", "United States", "NA"},
	}
	if len(got.Items) != len(want) {
		t.Fatalf("spec: \"With the fixture: 7 countries\"; got %d: %+v", len(got.Items), got.Items)
	}
	for i := range want {
		if got.Items[i] != want[i] {
			t.Errorf("countries[%d] = %+v, want %+v (spec: ordered by name)", i, got.Items[i], want[i])
		}
	}
}

func testAirportsList(t *testing.T, a *api) {
	var pg page[airportSummary]
	a.ok(t, "/airports", "/airports", &pg)
	if got := idents(pg.Items); !equalStrings(got, allAirportsOrdered) {
		t.Errorf("spec: \"Without q: ordered by type rank (large, medium, small, seaplane), then name, then id\"\n got  %v\n want %v",
			got, allAirportsOrdered)
	}
	if pg.NextCursor != nil {
		t.Errorf("10 airports with default limit 50: next_cursor = %q, want null (last page)", *pg.NextCursor)
	}

	// Field values of one summary.
	var tlv *airportSummary
	for i := range pg.Items {
		if pg.Items[i].Ident == "LLBG" {
			tlv = &pg.Items[i]
		}
	}
	if tlv == nil {
		t.Fatal("LLBG missing from /airports")
	}
	want := airportSummary{
		Ident: "LLBG", IATA: ptr("TLV"), Name: "Ben Gurion International Airport",
		Type: "large_airport", Municipality: ptr("Tel Aviv"), CountryCode: "IL",
		Location: location{Lat: 32.0114, Lon: 34.8867},
	}
	checkSummary(t, "LLBG in /airports", *tlv, want)
}

func testAirportsFilters(t *testing.T, a *api) {
	cases := []struct {
		path, rule string
		want       []string
	}{
		{"/airports?country=IL", "country: exact match", []string{"LLBG", "LLER", "LLHZ"}},
		{"/airports?country=GB", "country: exact match", []string{"EGKK", "EGLL"}},
		{"/airports?country=ZZ", "country with no airports gives []", []string{}},
		{"/airports?type=small_airport", "type filter", []string{"LLHZ"}},
		{"/airports?type=seaplane_base", "type filter with no match gives []", []string{}},
		{"/airports?type=medium_airport&type=small_airport", "type: repeatable, any-of", []string{"LLER", "LLHZ"}},
		{"/airports?has_routes=false", "has_routes=false: only airports with no route", []string{"LLHZ"}},
		{"/airports?has_routes=true", "has_routes=true: airports with a route in either direction", allAirportsOrdered[:9]},
		{"/airports?country=IL&has_routes=true", "filters combine", []string{"LLBG", "LLER"}},
		{"/airports?country=IL&type=large_airport&type=small_airport", "filters combine", []string{"LLBG", "LLHZ"}},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			var pg page[airportSummary]
			a.ok(t, "/airports", tc.path, &pg)
			if got := idents(pg.Items); !equalStrings(got, tc.want) {
				t.Errorf("spec: %s\n got  %v\n want %v", tc.rule, got, tc.want)
			}
			if pg.NextCursor != nil {
				t.Errorf("result fits one page: next_cursor = %q, want null", *pg.NextCursor)
			}
		})
	}

	t.Run("empty result shape", func(t *testing.T) {
		m := a.raw(t, "/airports", "/airports?country=ZZ")
		items, ok := m["items"].([]any)
		if !ok || len(items) != 0 {
			t.Errorf("spec: an empty result is {\"items\": [], \"next_cursor\": null}; items = %#v", m["items"])
		}
		if v, present := m["next_cursor"]; !present || v != nil {
			t.Errorf("spec: an empty result has next_cursor: null; got present=%v value=%#v", present, v)
		}
	})
}

func testAirportsSearch(t *testing.T, a *api) {
	first := []struct{ q, want, rule string }{
		{"tlv", "LLBG", "q=tlv: first item TLV (exact IATA, case-insensitive)"},
		{"TLV", "LLBG", "exact IATA match first"},
		{"Tlv", "LLBG", "exact match is case-insensitive"},
		{"llbg", "LLBG", "exact ICAO/ident match first"},
		{"llhz", "LLHZ", "exact ident/ICAO match first, airport without IATA"},
		{"egkk", "EGKK", "exact ICAO match first"},
		{"lhr", "EGLL", "exact IATA match first"},
		{"  tlv  ", "LLBG", "q is trimmed"},
	}
	for _, tc := range first {
		t.Run("q="+tc.q, func(t *testing.T) {
			var pg page[airportSummary]
			a.ok(t, "/airports", "/airports?q="+url.QueryEscape(tc.q), &pg)
			if len(pg.Items) == 0 || pg.Items[0].Ident != tc.want {
				t.Errorf("spec: %s; got %v", tc.rule, idents(pg.Items))
			}
		})
	}

	exact := []struct {
		q    string
		want []string
		rule string
	}{
		// Both match by municipality "London" (similarity 1.0); the tie goes to id (LHR=4, LGW=5).
		{"london", []string{"EGLL", "EGKK"}, "q=london: LHR and LGW, both matched by municipality; ties ordered by id"},
		{"gurion", []string{"LLBG"}, "q=gurion: TLV (name contains q)"},
		{"GURION", []string{"LLBG"}, "contains q case-insensitively"},
		{"zzzzzz", []string{}, "no match gives []"},
	}
	for _, tc := range exact {
		t.Run("q="+tc.q, func(t *testing.T) {
			var pg page[airportSummary]
			a.ok(t, "/airports", "/airports?q="+url.QueryEscape(tc.q), &pg)
			if got := idents(pg.Items); !equalStrings(got, tc.want) {
				t.Errorf("spec: %s\n got  %v\n want %v", tc.rule, got, tc.want)
			}
		})
	}

	t.Run("q with filter", func(t *testing.T) {
		var pg page[airportSummary]
		a.ok(t, "/airports", "/airports?q=london&country=IL", &pg)
		if len(pg.Items) != 0 {
			t.Errorf("q=london&country=IL: filters apply with q; got %v, want []", idents(pg.Items))
		}
	})
}

func testAirportsPagination(t *testing.T, a *api) {
	cases := []struct {
		path  string
		limit int
		want  []string
	}{
		{"/airports?", 1, allAirportsOrdered},
		{"/airports?", 3, allAirportsOrdered},
		{"/airports?", 5, allAirportsOrdered},
		{"/airports?country=IL", 1, []string{"LLBG", "LLER", "LLHZ"}},
		{"/airports?has_routes=true", 2, allAirportsOrdered[:9]},
		{"/airports?q=london", 1, []string{"EGLL", "EGKK"}},
	}
	for _, tc := range cases {
		t.Run(tc.path+"&limit="+itoa(tc.limit), func(t *testing.T) {
			got := idents(collectPages[airportSummary](t, a, "/airports", tc.path, tc.limit))
			if !equalStrings(got, tc.want) {
				t.Errorf("spec: \"following next_cursor to the end returns every matching row exactly once\", in order\n got  %v\n want %v",
					got, tc.want)
			}
		})
	}

	t.Run("limit=1 has a cursor", func(t *testing.T) {
		var pg page[airportSummary]
		a.ok(t, "/airports", "/airports?limit=1", &pg)
		if len(pg.Items) != 1 || pg.NextCursor == nil {
			t.Errorf("limit=1 of 10: want 1 item and a next_cursor; got %d items, cursor=%v", len(pg.Items), pg.NextCursor)
		}
	})
}

func testNearby(t *testing.T, a *api, pool *pgxpool.Pool) {
	t.Run("spec example", func(t *testing.T) {
		var got struct{ Items []nearbyAirport }
		a.ok(t, "/airports/nearby", "/airports/nearby?lat=32.0&lon=34.85&radius_km=50", &got)
		want := []struct {
			ident string
			km    float64
		}{{"LLBG", 3.7}, {"LLHZ", 20.1}}
		if len(got.Items) != len(want) {
			t.Fatalf("spec: lat=32.0&lon=34.85&radius_km=50 returns exactly TLV (3.7 km) and LLHZ (20.1 km); got %+v", got.Items)
		}
		for i, w := range want {
			if got.Items[i].Ident != w.ident || got.Items[i].DistanceKm != w.km {
				t.Errorf("nearby[%d] = %s %.4f km, want %s %.1f km (spec example, ordered by distance)",
					i, got.Items[i].Ident, got.Items[i].DistanceKm, w.ident, w.km)
			}
		}
	})

	// 30.55,35.0114 is ~91.6 km north of ETM and ~162 km from TLV: inside
	// the default 100 km, outside a 90 km radius.
	t.Run("radius_km defaults to 100", func(t *testing.T) {
		km := pgDistanceKm(t, pool, 30.55, 35.0114, "LLER")
		if km < 90 || km > 100 {
			t.Fatalf("test setup: expected ETM 90-100 km away, PostGIS says %.1f", km)
		}
		var def, small struct{ Items []nearbyAirport }
		a.ok(t, "/airports/nearby", "/airports/nearby?lat=30.55&lon=35.0114", &def)
		a.ok(t, "/airports/nearby", "/airports/nearby?lat=30.55&lon=35.0114&radius_km=90", &small)
		if len(def.Items) != 1 || def.Items[0].Ident != "LLER" {
			t.Errorf("spec: radius_km defaults to 100; ETM is %.1f km away, got %+v", km, def.Items)
		} else if def.Items[0].DistanceKm != round1(km) {
			t.Errorf("distance_km = %v, want %v (PostGIS, measured from the given point, 1 decimal)", def.Items[0].DistanceKm, round1(km))
		}
		if len(small.Items) != 0 {
			t.Errorf("radius_km=90: want [], got %+v", small.Items)
		}
	})

	t.Run("ordered by distance, distances from PostGIS", func(t *testing.T) {
		var got struct{ Items []nearbyAirport }
		a.ok(t, "/airports/nearby", "/airports/nearby?lat=50&lon=5&radius_km=1000", &got)
		// Within 1000 km of (50, 5): CDG, FRA, LHR, LGW.
		if len(got.Items) != 4 {
			t.Fatalf("lat=50&lon=5&radius_km=1000: want CDG, FRA, LHR, LGW; got %+v", got.Items)
		}
		prev := -1.0
		for _, it := range got.Items {
			want := round1(pgDistanceKm(t, pool, 50, 5, it.Ident))
			if it.DistanceKm != want {
				t.Errorf("%s: distance_km %v, want %v (ST_Distance from the given point, 1 decimal)", it.Ident, it.DistanceKm, want)
			}
			if it.DistanceKm < prev {
				t.Errorf("spec: ordered by distance ascending; %s (%v) after %v", it.Ident, it.DistanceKm, prev)
			}
			prev = it.DistanceKm
		}
	})

	t.Run("type filter", func(t *testing.T) {
		var got struct{ Items []nearbyAirport }
		a.ok(t, "/airports/nearby", "/airports/nearby?lat=32.0&lon=34.85&radius_km=50&type=small_airport", &got)
		if len(got.Items) != 1 || got.Items[0].Ident != "LLHZ" {
			t.Errorf("type=small_airport: want only LLHZ, got %+v", got.Items)
		}
	})

	t.Run("limit", func(t *testing.T) {
		var got struct{ Items []nearbyAirport }
		a.ok(t, "/airports/nearby", "/airports/nearby?lat=32.0&lon=34.85&radius_km=50&limit=1", &got)
		if len(got.Items) != 1 || got.Items[0].Ident != "LLBG" {
			t.Errorf("limit=1: want only the nearest (LLBG), got %+v", got.Items)
		}
		// Default limit 20 is above the fixture's 10 airports: all within 1000 km
		// of a point between the hubs are returned.
		a.ok(t, "/airports/nearby", "/airports/nearby?lat=48&lon=10&radius_km=1000", &got)
		if len(got.Items) > 20 {
			t.Errorf("default limit is 20; got %d items", len(got.Items))
		}
	})

	t.Run("no match is []", func(t *testing.T) {
		m := a.raw(t, "/airports/nearby", "/airports/nearby?lat=0&lon=0&radius_km=10")
		if items, ok := m["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("spec: \"Empty lists are [], never null\"; items = %#v", m["items"])
		}
	})
}

func pgDistanceKm(t *testing.T, pool *pgxpool.Pool, lat, lon float64, ident string) float64 {
	t.Helper()
	var km float64
	err := pool.QueryRow(context.Background(), `
		SELECT ST_Distance(location, ST_SetSRID(ST_MakePoint($1, $2), 4326)::geography) / 1000.0
		FROM airports WHERE ident = $3`, lon, lat, ident).Scan(&km)
	if err != nil {
		t.Fatalf("PostGIS distance to %s: %v", ident, err)
	}
	return km
}

func testAirportDetail(t *testing.T, a *api) {
	t.Run("TLV", func(t *testing.T) {
		var d airportDetail
		a.ok(t, "/airports/{code}", "/airports/TLV", &d)
		checkSummary(t, "TLV", d.airportSummary, airportSummary{
			Ident: "LLBG", IATA: ptr("TLV"), Name: "Ben Gurion International Airport",
			Type: "large_airport", Municipality: ptr("Tel Aviv"), CountryCode: "IL",
			Location: location{Lat: 32.0114, Lon: 34.8867},
		})
		if str(d.ICAO) != "LLBG" || str(d.RegionCode) != "IL-M" || d.ElevationFt == nil || *d.ElevationFt != 135 || !d.ScheduledService {
			t.Errorf("TLV detail fields: icao=%s region=%s elevation=%v scheduled=%v; want LLBG IL-M 135 true",
				str(d.ICAO), str(d.RegionCode), d.ElevationFt, d.ScheduledService)
		}
		if d.Country != (country{"IL", "Israel", "AS"}) {
			t.Errorf("spec: detail includes country (an object); got %+v", d.Country)
		}
		s := d.Stats
		if s.RoutesOut != 10 || s.Destinations != 7 || s.Airlines != 5 || s.RoutesIn != 8 {
			t.Errorf("spec: TLV stats routes_out=10 destinations=7 airlines=5 routes_in=8; got %+v", s)
		}
	})

	t.Run("LLHZ without IATA", func(t *testing.T) {
		m := a.raw(t, "/airports/{code}", "/airports/LLHZ")
		if v, present := m["iata"]; !present || v != nil {
			t.Errorf("spec: nullable fields are present with null; LLHZ iata present=%v value=%#v", present, v)
		}
		var d airportDetail
		a.ok(t, "/airports/{code}", "/airports/LLHZ", &d)
		if d.Ident != "LLHZ" || d.Type != "small_airport" || d.ScheduledService {
			t.Errorf("LLHZ: got ident=%s type=%s scheduled=%v", d.Ident, d.Type, d.ScheduledService)
		}
		if d.Stats.RoutesOut != 0 || d.Stats.RoutesIn != 0 || d.Stats.Destinations != 0 || d.Stats.Airlines != 0 {
			t.Errorf("LLHZ has no routes; stats = %+v, want all 0", d.Stats)
		}
	})

	t.Run("ETM stats", func(t *testing.T) {
		var d airportDetail
		a.ok(t, "/airports/{code}", "/airports/ETM", &d)
		// ETM -> TLV (El Al); in: TLV -> ETM (El Al, Unknown Charter).
		if d.Stats.RoutesOut != 1 || d.Stats.RoutesIn != 2 || d.Stats.Destinations != 1 || d.Stats.Airlines != 1 {
			t.Errorf("ETM stats: want routes_out=1 routes_in=2 destinations=1 airlines=1; got %+v", d.Stats)
		}
	})
}

func testAirportCodes(t *testing.T, a *api) {
	cases := []struct{ code, want, rule string }{
		{"TLV", "LLBG", "3 characters match iata"},
		{"tlv", "LLBG", "case-insensitive"},
		{"Tlv", "LLBG", "case-insensitive"},
		{"LLBG", "LLBG", "LLBG resolves to ident LLBG"},
		{"llbg", "LLBG", "case-insensitive ident"},
		{"LLHZ", "LLHZ", "LLHZ works although that airport has no IATA"},
		{"llhz", "LLHZ", "case-insensitive, no IATA"},
		{"EGKK", "EGKK", "ident/ICAO lookup"},
		{"ETM", "LLER", "3 characters match iata"},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			var d airportDetail
			a.ok(t, "/airports/{code}", "/airports/"+tc.code, &d)
			if d.Ident != tc.want {
				t.Errorf("GET /airports/%s: ident %s, want %s (spec: %s)", tc.code, d.Ident, tc.want, tc.rule)
			}
			var r struct {
				Airport airportSummary `json:"airport"`
			}
			a.ok(t, "/airports/{code}/routes", "/airports/"+tc.code+"/routes", &r)
			if r.Airport.Ident != tc.want {
				t.Errorf("GET /airports/%s/routes: airport %s, want %s (same lookup rules)", tc.code, r.Airport.Ident, tc.want)
			}
		})
	}
}

func testAirportRoutes(t *testing.T, a *api, pool *pgxpool.Pool) {
	type wantAirline struct {
		name      string
		codeshare bool
	}
	type wantDest struct {
		ident    string
		km       float64 // 0: check against PostGIS only
		airlines []wantAirline
	}
	check := func(t *testing.T, path string, wantAirport string, want []wantDest) []destination {
		t.Helper()
		var got struct {
			Airport airportSummary `json:"airport"`
			Items   []destination  `json:"items"`
		}
		a.ok(t, "/airports/{code}/routes", path, &got)
		if got.Airport.Ident != wantAirport {
			t.Errorf("%s: airport = %s, want %s", path, got.Airport.Ident, wantAirport)
		}
		var gotIdents, wantIdents []string
		for _, d := range got.Items {
			gotIdents = append(gotIdents, d.Airport.Ident)
		}
		for _, d := range want {
			wantIdents = append(wantIdents, d.ident)
		}
		if !equalStrings(gotIdents, wantIdents) {
			t.Fatalf("spec: one item per other airport, ordered by number of airlines desc, then distance_km asc, then ident\n got  %v\n want %v",
				gotIdents, wantIdents)
		}
		for i, w := range want {
			d := got.Items[i]
			if w.km != 0 && d.DistanceKm != w.km {
				t.Errorf("%s: distance_km %v, want %v (spec)", w.ident, d.DistanceKm, w.km)
			}
			var names []string
			for _, al := range d.Airlines {
				names = append(names, al.Name)
			}
			var wantNames []string
			for _, wa := range w.airlines {
				wantNames = append(wantNames, wa.name)
			}
			if !equalStrings(names, wantNames) {
				t.Errorf("%s: airlines %v, want %v (spec: one entry per route row, ordered by airline name)", w.ident, names, wantNames)
				continue
			}
			for j, wa := range w.airlines {
				if d.Airlines[j].Codeshare != wa.codeshare {
					t.Errorf("%s / %s: codeshare %v, want %v", w.ident, wa.name, d.Airlines[j].Codeshare, wa.codeshare)
				}
			}
		}
		return got.Items
	}

	elal := wantAirline{"El Al Israel Airlines", false}
	t.Run("TLV out (spec example)", func(t *testing.T) {
		items := check(t, "/airports/TLV/routes", "LLBG", []wantDest{
			{"LLER", 253.9, []wantAirline{elal, {"Unknown Charter", false}}},
			{"EDDF", 2955.4, []wantAirline{{"El Al Israel Airlines", true}, {"Lufthansa", false}}},
			{"EGLL", 3593.1, []wantAirline{{"British Airways", false}, elal}},
			{"LTFM", 0, []wantAirline{elal}},
			{"OMDB", 0, []wantAirline{{"Emirates", false}}},
			{"LFPG", 0, []wantAirline{elal}},
			{"KJFK", 0, []wantAirline{elal}},
		})
		for _, d := range items {
			want := round1(pgRouteKm(t, pool, "LLBG", d.Airport.Ident))
			if d.DistanceKm != want {
				t.Errorf("TLV-%s: distance_km %v, want %v (fixture distance, 1 decimal)", d.Airport.Ident, d.DistanceKm, want)
			}
		}
		// Airline entry fields: ETM's Unknown Charter has iata null and equipment [].
		if len(items) > 0 && len(items[0].Airlines) == 2 {
			uc := items[0].Airlines[1]
			if uc.ID != 6 || uc.IATA != nil || uc.Stops != 0 || uc.Equipment == nil || len(uc.Equipment) != 0 {
				t.Errorf("ETM / Unknown Charter: want id=6 iata=null stops=0 equipment=[]; got %+v", uc)
			}
			ly := items[0].Airlines[0]
			if ly.ID != 1 || str(ly.IATA) != "LY" || !equalStrings(ly.Equipment, []string{"738"}) {
				t.Errorf("ETM / El Al: want id=1 iata=LY equipment=[738]; got %+v", ly)
			}
		}
	})

	t.Run("TLV out is the default direction", func(t *testing.T) {
		var def, out struct{ Items []destination }
		a.ok(t, "/airports/{code}/routes", "/airports/TLV/routes", &def)
		a.ok(t, "/airports/{code}/routes", "/airports/TLV/routes?direction=out", &out)
		if len(def.Items) != len(out.Items) {
			t.Errorf("spec: direction=out is the default; %d items vs %d", len(def.Items), len(out.Items))
		}
	})

	t.Run("TLV in", func(t *testing.T) {
		// Origins into TLV: LHR (BA, El Al); one airline each: ETM, DXB, FRA,
		// CDG, LGW, JFK. One-airline items are ordered by distance; computed
		// here from the fixture.
		var got struct{ Items []destination }
		a.ok(t, "/airports/{code}/routes", "/airports/TLV/routes?direction=in", &got)
		if len(got.Items) != 7 {
			t.Fatalf("TLV in: want 7 origins (LHR, ETM, DXB, FRA, CDG, LGW, JFK), got %d", len(got.Items))
		}
		first := got.Items[0]
		if first.Airport.Ident != "EGLL" || len(first.Airlines) != 2 ||
			first.Airlines[0].Name != "British Airways" || first.Airlines[1].Name != "El Al Israel Airlines" {
			t.Errorf("TLV in: first item must be LHR with [British Airways, El Al] (2 airlines); got %+v", first)
		}
		seen := map[string]bool{}
		prev := 0.0
		for i, d := range got.Items {
			seen[d.Airport.Ident] = true
			want := round1(pgRouteKm(t, pool, d.Airport.Ident, "LLBG"))
			if d.DistanceKm != want {
				t.Errorf("%s-TLV: distance_km %v, want %v", d.Airport.Ident, d.DistanceKm, want)
			}
			if i > 0 {
				if len(d.Airlines) != 1 {
					t.Errorf("%s: %d airlines, want 1", d.Airport.Ident, len(d.Airlines))
				}
				if d.DistanceKm < prev {
					t.Errorf("spec: then distance_km ascending; %s (%v) after %v", d.Airport.Ident, d.DistanceKm, prev)
				}
				prev = d.DistanceKm
			}
		}
		for _, id := range []string{"EGLL", "LLER", "OMDB", "EDDF", "LFPG", "EGKK", "KJFK"} {
			if !seen[id] {
				t.Errorf("TLV in: origin %s missing; spec: with in it's the origin", id)
			}
		}
	})

	t.Run("IST one-way", func(t *testing.T) {
		// Out of IST: only IST->JFK (Lufthansa, 1 stop). Into IST: TLV (El Al,
		// one way) and FRA (Lufthansa).
		var out, in struct{ Items []destination }
		a.ok(t, "/airports/{code}/routes", "/airports/IST/routes", &out)
		a.ok(t, "/airports/{code}/routes", "/airports/IST/routes?direction=in", &in)
		if len(out.Items) != 1 || out.Items[0].Airport.Ident != "KJFK" ||
			len(out.Items[0].Airlines) != 1 || out.Items[0].Airlines[0].Stops != 1 {
			t.Errorf("IST out: want only JFK by Lufthansa with stops=1; got %+v", out.Items)
		}
		var origins []string
		for _, d := range in.Items {
			origins = append(origins, d.Airport.Ident)
		}
		// In: TLV (El Al), FRA (Lufthansa). Both 1 airline; FRA (~1860 km) is farther than TLV (~1130 km).
		if !equalStrings(origins, []string{"LLBG", "EDDF"}) {
			t.Errorf("IST in: want [LLBG EDDF] (1 airline each, nearest first); got %v", origins)
		}
	})

	t.Run("LLHZ has no routes", func(t *testing.T) {
		for _, dir := range []string{"out", "in"} {
			m := a.raw(t, "/airports/{code}/routes", "/airports/LLHZ/routes?direction="+dir)
			if items, ok := m["items"].([]any); !ok || len(items) != 0 {
				t.Errorf("spec: an airport with no routes, e.g. LLHZ, returns items: []; direction=%s items=%#v", dir, m["items"])
			}
		}
	})
}

// pgRouteKm returns the fixture's distance_km for any route between two idents.
func pgRouteKm(t *testing.T, pool *pgxpool.Pool, src, dst string) float64 {
	t.Helper()
	var km float64
	err := pool.QueryRow(context.Background(), `
		SELECT r.distance_km FROM routes r
		JOIN airports s ON s.id = r.src_airport_id
		JOIN airports d ON d.id = r.dst_airport_id
		WHERE s.ident = $1 AND d.ident = $2 LIMIT 1`, src, dst).Scan(&km)
	if err != nil {
		t.Fatalf("fixture route %s-%s: %v", src, dst, err)
	}
	return km
}

func airlineIDs(as []airlineSummary) []int64 {
	out := make([]int64, len(as))
	for i, a := range as {
		out[i] = a.ID
	}
	return out
}

func equalIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func testAirlinesList(t *testing.T, a *api) {
	cases := []struct {
		path, rule string
		want       []int64
	}{
		{"/airlines", "without q: routes desc, then name, then id: El Al (10), BA (7), LH (6), EK (4), Unknown Charter (1), Sun d'Or (0)", allAirlinesOrdered},
		{"/airlines?active=false", "active=false", []int64{5}},
		{"/airlines?active=true", "active=true", []int64{1, 2, 3, 4, 6}},
		{"/airlines?country=IL", "country: exact", []int64{1, 5}},
		{"/airlines?country=IL&active=true", "filters combine", []int64{1}},
		{"/airlines?country=ZZ", "no match gives []", []int64{}},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			var pg page[airlineSummary]
			a.ok(t, "/airlines", tc.path, &pg)
			if got := airlineIDs(pg.Items); !equalIDs(got, tc.want) {
				t.Errorf("spec: %s\n got  %v\n want %v", tc.rule, got, tc.want)
			}
			if pg.NextCursor != nil {
				t.Errorf("result fits one page: next_cursor = %q, want null", *pg.NextCursor)
			}
		})
	}

	t.Run("null fields present", func(t *testing.T) {
		m := a.raw(t, "/airlines", "/airlines?active=true")
		items, _ := m["items"].([]any)
		for _, it := range items {
			obj, _ := it.(map[string]any)
			if id, _ := obj["id"].(float64); id != 6 {
				continue
			}
			for _, k := range []string{"iata", "icao", "country_code"} {
				if v, present := obj[k]; !present || v != nil {
					t.Errorf("airline 6 %s: present=%v value=%#v; spec: nullable fields are present with null", k, present, v)
				}
			}
			return
		}
		t.Error("airline 6 not in /airlines?active=true")
	})
}

func testAirlinesSearch(t *testing.T, a *api) {
	for _, tc := range []struct {
		q    string
		want int64
		rule string
	}{
		{"ly", 1, "q=ly returns El Al first (exact iata, case-insensitive)"},
		{"LY", 1, "exact iata match first"},
		{"ely", 1, "exact icao match first (case-insensitive)"},
		{"baw", 2, "exact icao match first"},
		{"lufthansa", 3, "fuzzy name match"},
		{"emirat", 4, "name contains q"},
	} {
		t.Run("q="+tc.q, func(t *testing.T) {
			var pg page[airlineSummary]
			a.ok(t, "/airlines", "/airlines?q="+url.QueryEscape(tc.q), &pg)
			if len(pg.Items) == 0 || pg.Items[0].ID != tc.want {
				t.Errorf("spec: %s; got %v", tc.rule, airlineIDs(pg.Items))
			}
		})
	}
	t.Run("q with filter", func(t *testing.T) {
		var pg page[airlineSummary]
		a.ok(t, "/airlines", "/airlines?q=ly&active=false", &pg)
		for _, it := range pg.Items {
			if it.Active {
				t.Errorf("active=false with q: got active airline %d", it.ID)
			}
		}
	})
}

func testAirlinesPagination(t *testing.T, a *api) {
	for _, tc := range []struct {
		path  string
		limit int
		want  []int64
	}{
		{"/airlines?", 1, allAirlinesOrdered},
		{"/airlines?", 2, allAirlinesOrdered},
		{"/airlines?", 4, allAirlinesOrdered},
		{"/airlines?active=true", 2, []int64{1, 2, 3, 4, 6}},
	} {
		t.Run(tc.path+"&limit="+itoa(tc.limit), func(t *testing.T) {
			got := airlineIDs(collectPages[airlineSummary](t, a, "/airlines", tc.path, tc.limit))
			if !equalIDs(got, tc.want) {
				t.Errorf("spec: following next_cursor returns every row exactly once, in order\n got  %v\n want %v", got, tc.want)
			}
		})
	}
}

func testAirlineDetail(t *testing.T, a *api) {
	t.Run("El Al", func(t *testing.T) {
		var d airlineDetail
		a.ok(t, "/airlines/{id}", "/airlines/1", &d)
		if d.ID != 1 || d.Name != "El Al Israel Airlines" || str(d.IATA) != "LY" || str(d.ICAO) != "ELY" ||
			str(d.CountryCode) != "IL" || !d.Active || str(d.Callsign) != "ELAL" || d.Alias != nil {
			t.Errorf("airline 1 fields: %+v", d)
		}
		if d.Country == nil || *d.Country != (country{"IL", "Israel", "AS"}) {
			t.Errorf("spec: country is the full country object; got %+v", d.Country)
		}
		if d.Stats.Routes != 10 || d.Stats.Airports != 7 || d.Stats.Countries != 6 {
			t.Errorf("spec: El Al stats routes=10 airports=7 countries=6; got %+v", d.Stats)
		}
	})

	t.Run("airline 6 without country", func(t *testing.T) {
		m := a.raw(t, "/airlines/{id}", "/airlines/6")
		for _, k := range []string{"country", "country_code", "iata", "icao", "alias", "callsign"} {
			if v, present := m[k]; !present || v != nil {
				t.Errorf("airline 6 %s: present=%v value=%#v; spec: country: null, country_code: null; nullable fields present with null", k, present, v)
			}
		}
		var d airlineDetail
		a.ok(t, "/airlines/{id}", "/airlines/6", &d)
		// Unknown Charter: TLV -> ETM, both in IL.
		if d.Stats.Routes != 1 || d.Stats.Airports != 2 || d.Stats.Countries != 1 {
			t.Errorf("airline 6 stats: want routes=1 airports=2 countries=1; got %+v", d.Stats)
		}
	})

	t.Run("inactive airline 5", func(t *testing.T) {
		var d airlineDetail
		a.ok(t, "/airlines/{id}", "/airlines/5", &d)
		if d.Active || d.Stats.Routes != 0 || d.Stats.Airports != 0 || d.Stats.Countries != 0 {
			t.Errorf("airline 5: want active=false, stats all 0; got active=%v %+v", d.Active, d.Stats)
		}
	})

	t.Run("Lufthansa stats", func(t *testing.T) {
		var d airlineDetail
		a.ok(t, "/airlines/{id}", "/airlines/3", &d)
		// Routes FRA-TLV, TLV-FRA, FRA-JFK, FRA-LHR, FRA-IST, IST-JFK:
		// airports FRA TLV JFK LHR IST; countries DE IL US GB TR.
		if d.Stats.Routes != 6 || d.Stats.Airports != 5 || d.Stats.Countries != 5 {
			t.Errorf("airline 3 stats: want routes=6 airports=5 countries=5; got %+v", d.Stats)
		}
	})
}

func testAirlineRoutes(t *testing.T, a *api, pool *pgxpool.Pool) {
	type pair struct{ src, dst string }
	check := func(t *testing.T, id string, wantAirline int64, want []pair) []route {
		t.Helper()
		var got struct {
			Airline airlineSummary `json:"airline"`
			Items   []route        `json:"items"`
		}
		a.ok(t, "/airlines/{id}/routes", "/airlines/"+id+"/routes", &got)
		if got.Airline.ID != wantAirline {
			t.Errorf("airline = %d, want %d", got.Airline.ID, wantAirline)
		}
		var pairs []pair
		for _, r := range got.Items {
			pairs = append(pairs, pair{str(r.Src.IATA), str(r.Dst.IATA)})
		}
		ok := len(pairs) == len(want)
		for i := 0; ok && i < len(want); i++ {
			ok = pairs[i] == want[i]
		}
		if !ok {
			t.Fatalf("spec: every route row, ordered by origin IATA, then destination's, then id\n got  %v\n want %v", pairs, want)
		}
		for _, r := range got.Items {
			wantKm := round1(pgRouteKm(t, pool, r.Src.Ident, r.Dst.Ident))
			if r.DistanceKm != wantKm {
				t.Errorf("%s-%s: distance_km %v, want %v", r.Src.Ident, r.Dst.Ident, r.DistanceKm, wantKm)
			}
		}
		return got.Items
	}

	t.Run("El Al", func(t *testing.T) {
		items := check(t, "1", 1, []pair{
			{"CDG", "TLV"}, {"ETM", "TLV"}, {"JFK", "TLV"}, {"LHR", "TLV"},
			{"TLV", "CDG"}, {"TLV", "ETM"}, {"TLV", "FRA"}, {"TLV", "IST"}, {"TLV", "JFK"}, {"TLV", "LHR"},
		})
		for _, r := range items {
			switch str(r.Src.IATA) + "-" + str(r.Dst.IATA) {
			case "TLV-FRA":
				if !r.Codeshare {
					t.Error("El Al TLV-FRA: codeshare must be true (fixture)")
				}
			case "TLV-JFK":
				if !equalStrings(r.Equipment, []string{"789", "77W"}) {
					t.Errorf("El Al TLV-JFK: equipment %v, want [789 77W]", r.Equipment)
				}
			}
		}
	})

	t.Run("Lufthansa", func(t *testing.T) {
		items := check(t, "3", 3, []pair{
			{"FRA", "IST"}, {"FRA", "JFK"}, {"FRA", "LHR"}, {"FRA", "TLV"}, {"IST", "JFK"}, {"TLV", "FRA"},
		})
		for _, r := range items {
			if str(r.Src.IATA) == "IST" && r.Stops != 1 {
				t.Errorf("Lufthansa IST-JFK: stops %d, want 1", r.Stops)
			}
		}
	})

	t.Run("Unknown Charter equipment is []", func(t *testing.T) {
		check(t, "6", 6, []pair{{"TLV", "ETM"}})
		m := a.raw(t, "/airlines/{id}/routes", "/airlines/6/routes")
		items, _ := m["items"].([]any)
		if len(items) == 1 {
			r, _ := items[0].(map[string]any)
			if eq, ok := r["equipment"].([]any); !ok || len(eq) != 0 {
				t.Errorf("spec: \"Empty lists are [], never null\"; equipment = %#v", r["equipment"])
			}
		}
		if al, _ := m["airline"].(map[string]any); al != nil {
			if v, present := al["country_code"]; !present || v != nil {
				t.Errorf("airline summary country_code: present=%v value=%#v, want null", present, v)
			}
		}
	})

	t.Run("inactive airline 5 is []", func(t *testing.T) {
		m := a.raw(t, "/airlines/{id}/routes", "/airlines/5/routes")
		if items, ok := m["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("spec: an inactive airline with no routes (fixture id 5) returns items: []; got %#v", m["items"])
		}
	})
}

func testTamperedCursor(t *testing.T, a *api) {
	for _, ep := range []string{"/airports", "/airlines"} {
		t.Run(ep, func(t *testing.T) {
			var pg page[json0]
			a.ok(t, ep, ep+"?limit=1", &pg)
			if pg.NextCursor == nil || *pg.NextCursor == "" {
				t.Fatalf("%s?limit=1: no next_cursor to tamper with", ep)
			}
			c := *pg.NextCursor
			tampered := map[string]string{
				"truncated":       c[:len(c)/2],
				"reversed":        reverse(c),
				"garbage":         "%%%%",
				"base64 of {}":    base64.StdEncoding.EncodeToString([]byte("{}")),
				"base64 of [1,2]": base64.RawURLEncoding.EncodeToString([]byte("[1,2]")),
				"base64 of text":  base64.RawURLEncoding.EncodeToString([]byte("hello")),
			}
			for name, v := range tampered {
				if v == c {
					continue
				}
				t.Run(name, func(t *testing.T) {
					a.problem(t, ep+"?limit=1&cursor="+url.QueryEscape(v), http.StatusBadRequest,
						"a malformed or tampered cursor gives 400")
				})
			}
		})
	}
}

// json0 decodes any item; used where only the cursor matters.
type json0 = map[string]any

func reverse(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// testFormat checks the response-format rules across every airport and route.
func testFormat(t *testing.T, a *api) {
	var pg page[airportSummary]
	a.ok(t, "/airports", "/airports", &pg)
	for _, ap := range pg.Items {
		if !roundedTo(ap.Location.Lat, 6) || !roundedTo(ap.Location.Lon, 6) {
			t.Errorf("%s location %v: spec: coordinates are rounded to 6 decimals", ap.Ident, ap.Location)
		}
	}
	// Every airport's raw JSON carries the nullable keys.
	m := a.raw(t, "/airports", "/airports")
	items, _ := m["items"].([]any)
	for _, it := range items {
		obj, _ := it.(map[string]any)
		for _, k := range []string{"iata", "municipality"} {
			if _, present := obj[k]; !present {
				t.Errorf("airport %v: key %q omitted; spec: nullable fields are present", obj["ident"], k)
			}
		}
	}
	for _, id := range []string{"1", "2", "3", "4", "6"} {
		var r struct{ Items []route }
		a.ok(t, "/airlines/{id}/routes", "/airlines/"+id+"/routes", &r)
		for _, rt := range r.Items {
			if !roundedTo(rt.DistanceKm, 1) {
				t.Errorf("airline %s %s-%s distance_km %v: spec: rounded to 1 decimal", id, rt.Src.Ident, rt.Dst.Ident, rt.DistanceKm)
			}
			if rt.Equipment == nil {
				t.Errorf("airline %s %s-%s: equipment must be a list", id, rt.Src.Ident, rt.Dst.Ident)
			}
		}
	}
}

func ptr(s string) *string { return &s }

func checkSummary(t *testing.T, what string, got, want airportSummary) {
	t.Helper()
	if got.Ident != want.Ident || str(got.IATA) != str(want.IATA) || got.Name != want.Name ||
		got.Type != want.Type || str(got.Municipality) != str(want.Municipality) ||
		got.CountryCode != want.CountryCode || got.Location != want.Location {
		t.Errorf("%s summary:\n got  %+v (iata=%s municipality=%s)\n want %+v (iata=%s municipality=%s)",
			what, got, str(got.IATA), str(got.Municipality), want, str(want.IATA), str(want.Municipality))
	}
}
