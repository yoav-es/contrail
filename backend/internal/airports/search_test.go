package airports

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// synthAirports adds ~2,000 airports built from a few shared words, so many
// names and towns match the same terms and have equal similarity scores.
// Small pages over these stress the broad query's per-index cut-off and its
// id tie-break. A few get IATA codes that equal search terms (exact matches).
const synthAirports = `
INSERT INTO airports (id, ident, iata, icao, name, type, municipality, country_code,
                      region_code, elevation_ft, scheduled_service, location)
SELECT 100000 + i,
       'SYN' || i,
       CASE i WHEN 7 THEN 'AIR' WHEN 11 THEN 'NEW' WHEN 13 THEN 'POR' END,
       NULL,
       w[1 + i % 12] || ' ' || w[1 + (i * 7) % 12] || ' ' || s[1 + (i * 3) % 4],
       (ARRAY['large_airport','medium_airport','small_airport','seaplane_base'])[1 + i % 4],
       CASE WHEN i % 5 = 0 THEN NULL ELSE w[1 + (i * 5) % 12] || ' ' || w[1 + i % 7] END,
       (ARRAY['AE','DE','FR','GB','IL','TR','US'])[1 + i % 7],
       NULL, NULL, false,
       ST_SetSRID(ST_MakePoint((i % 360) - 180, (i % 170) - 85), 4326)::geography
FROM generate_series(1, 2000) AS i,
     (SELECT ARRAY['Air','Santa','Inter','London','New','Tel','Kings','Lake',
                   'River','Saint','Port','Airy'] AS w,
             ARRAY['Airport','Airfield','Airstrip','Field'] AS s) AS words`

// TestSearchQueriesAgree requires SearchAirportsBroad to return exactly the
// pages SearchAirports returns, for many terms, filters and page sizes,
// following the cursor from page to page.
func TestSearchQueriesAgree(t *testing.T) {
	pool := testdb.Start(t, testdb.WithFixture("static_small"))
	ctx := context.Background()
	if _, err := pool.Exec(ctx, synthAirports); err != nil {
		t.Fatal(err)
	}
	q := store.New(pool)

	yes, no := true, false
	filters := []struct {
		name string
		set  func(*store.SearchAirportsParams)
	}{
		{"none", func(*store.SearchAirportsParams) {}},
		{"country", func(a *store.SearchAirportsParams) { a.Country = model.OptText("IL") }},
		{"types", func(a *store.SearchAirportsParams) { a.Types = []string{"small_airport", "large_airport"} }},
		{"has_routes", func(a *store.SearchAirportsParams) { a.HasRoutes = model.OptBool(&yes) }},
		{"no_routes", func(a *store.SearchAirportsParams) { a.HasRoutes = model.OptBool(&no) }},
	}
	terms := []string{"air", "AIR", "port", "a", "inter", "santa", "lon", "new",
		"tel aviv", "kings lake", "airy", "xyzzy", "100%", "saint_"}

	const maxPages = 10
	exact, compared := 0, 0
	for _, term := range terms {
		for _, f := range filters {
			for _, limit := range []int32{1, 7} {
				t.Run(fmt.Sprintf("%s/%s/%d", term, f.name, limit), func(t *testing.T) {
					arg := store.SearchAirportsParams{
						RowLimit: limit, Q: term, Pattern: model.ContainsPattern(term),
						Types: []string{},
					}
					f.set(&arg)
					for page := 0; page < maxPages; page++ {
						want, err := q.SearchAirports(ctx, arg)
						if err != nil {
							t.Fatal(err)
						}
						broad, err := q.SearchAirportsBroad(ctx, store.SearchAirportsBroadParams(arg))
						if err != nil {
							t.Fatal(err)
						}
						got := make([]store.SearchAirportsRow, len(broad))
						for i, r := range broad {
							got[i] = store.SearchAirportsRow(r)
						}
						if !reflect.DeepEqual(got, want) {
							t.Fatalf("page %d differs\n broad: %v\n plain: %v", page, ids(got), ids(want))
						}
						compared += len(want)
						for _, r := range want {
							if r.ExactRank == 0 {
								exact++
							}
						}
						if int32(len(want)) < limit {
							return
						}
						last := want[len(want)-1]
						arg.After, arg.AfterRank, arg.AfterScore, arg.AfterID = true, last.ExactRank, last.NegScore, last.ID
					}
				})
			}
		}
	}
	// Guard against a test that passes because nothing matched.
	if compared < 1000 || exact == 0 {
		t.Errorf("compared %d rows, %d exact matches; the data no longer exercises the queries", compared, exact)
	}
}

func ids(rows []store.SearchAirportsRow) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

// fakeStore embeds the Store interface, so it satisfies it while
// implementing only the methods search uses. Calling any other method would
// panic on the nil embedded value, which is what a test wants.
type fakeStore struct {
	Store
	matches int32
	calls   []string
}

func (f *fakeStore) CountAirportMatches(_ context.Context, arg store.CountAirportMatchesParams) (int32, error) {
	f.calls = append(f.calls, "count")
	if arg.Cap != BroadMatches {
		return 0, fmt.Errorf("cap %d, want %d", arg.Cap, BroadMatches)
	}
	return min(f.matches, arg.Cap), nil
}

func (f *fakeStore) SearchAirports(context.Context, store.SearchAirportsParams) ([]store.SearchAirportsRow, error) {
	f.calls = append(f.calls, "plain")
	return []store.SearchAirportsRow{{ID: 1, ExactRank: 1}}, nil
}

func (f *fakeStore) SearchAirportsBroad(context.Context, store.SearchAirportsBroadParams) ([]store.SearchAirportsBroadRow, error) {
	f.calls = append(f.calls, "broad")
	return []store.SearchAirportsBroadRow{{ID: 1, ExactRank: 1}}, nil
}

func TestSearchPicksQuery(t *testing.T) {
	cases := []struct {
		matches int32
		want    string
	}{
		{0, "plain"},
		{BroadMatches - 1, "plain"},
		{BroadMatches, "broad"},
		{50_000, "broad"},
	}
	for _, c := range cases {
		t.Run(fmt.Sprint(c.matches), func(t *testing.T) {
			f := &fakeStore{matches: c.matches}
			page, err := NewService(f).List(context.Background(), ListParams{Q: "air", Limit: 20})
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"count", c.want}; !reflect.DeepEqual(f.calls, want) {
				t.Errorf("calls %v, want %v", f.calls, want)
			}
			if len(page.Items) != 1 {
				t.Errorf("%d items, want 1", len(page.Items))
			}
		})
	}
}
