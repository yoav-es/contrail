package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// HTTP caching and the data cache (docs/specs/stats-cache.md, "Data
// version, ETag and HTTP caching" and "The in-process cache").

const cacheControl = "public, max-age=300"

// dataPaths is one request per data endpoint, old (M2) and new (M4).
var dataPaths = []string{
	"/countries",
	"/airports",
	"/airports?q=london",
	"/airports/nearby?lat=32&lon=34.85",
	"/airports/TLV",
	"/airports/LLBG",
	"/airports/TLV/routes",
	"/airlines",
	"/airlines/1",
	"/airlines/1/routes",
	"/connections?from=TLV&to=JFK",
	"/connections?from=TLV&to=JFK&max_stops=2",
	"/stats/airports/top",
	"/stats/routes/distance-histogram",
	"/stats/countries",
	"/stats/network",
}

// The fixture has no import_runs, so the data version is 0.
var etagV0 = regexp.MustCompile(`^"d0-[^"]+"$`)

func TestHTTPCaching(t *testing.T) {
	_, dsn := startDB(t, testdb.WithFixture("static_small"))
	a := newAPI(startAPI(t, dsn))
	waitReady(t, a)

	etag := a.getH(t, "/airports/TLV").header.Get("ETag")
	if !etagV0.MatchString(etag) {
		t.Fatalf("ETag %q; spec: \"d<data version>-<build>\", data version 0 with no import_runs", etag)
	}

	t.Run("headers_on_200", func(t *testing.T) {
		for _, p := range dataPaths {
			r := a.getH(t, p)
			if r.status != http.StatusOK {
				t.Errorf("GET %s: status %d, want 200", p, r.status)
				continue
			}
			if got := r.header.Get("ETag"); got != etag {
				t.Errorf("GET %s: ETag %q, want %q (the same for every data endpoint and query)", p, got, etag)
			}
			if got := r.header.Get("Cache-Control"); got != cacheControl {
				t.Errorf("GET %s: Cache-Control %q, want %q", p, got, cacheControl)
			}
		}
	})

	t.Run("health_has_none", func(t *testing.T) {
		for _, p := range []string{"/healthz", "/readyz"} {
			r := a.getH(t, p)
			if r.status != http.StatusOK {
				t.Errorf("GET %s: status %d", p, r.status)
			}
			if got := r.header.Get("ETag"); got != "" {
				t.Errorf("GET %s: ETag %q; spec: only data endpoints send one", p, got)
			}
			if got := r.header.Get("Cache-Control"); got == cacheControl {
				t.Errorf("GET %s: Cache-Control %q; the health probes are not cacheable data", p, got)
			}
			// A conditional request never turns a probe into a 304.
			if r := a.getH(t, p, "If-None-Match", etag); r.status != http.StatusOK {
				t.Errorf("GET %s with If-None-Match: status %d, want 200", p, r.status)
			}
		}
	})

	t.Run("errors_have_none", func(t *testing.T) {
		for _, tc := range []struct {
			path   string
			status int
		}{
			{"/airports/XYZ", http.StatusNotFound},
			{"/airlines/999", http.StatusNotFound},
			{"/airports?limit=0", http.StatusBadRequest},
			{"/connections?from=XXX&to=JFK", http.StatusNotFound},
			{"/connections?from=TLV&to=LLBG", http.StatusBadRequest},
			{"/stats/airports/top?by=foo", http.StatusBadRequest},
			{"/stats/routes/distance-histogram?bucket_km=300", http.StatusBadRequest},
		} {
			for _, inm := range []string{"", etag, "*"} {
				var r fullResponse
				if inm == "" {
					r = a.getH(t, tc.path)
				} else {
					r = a.getH(t, tc.path, "If-None-Match", inm)
				}
				if r.status != tc.status {
					t.Errorf("GET %s (If-None-Match %q): status %d, want %d; spec: errors never return 304", tc.path, inm, r.status, tc.status)
				}
				if got := r.header.Get("ETag"); got != "" {
					t.Errorf("GET %s: ETag %q on a %d; spec: errors carry no ETag", tc.path, got, r.status)
				}
				if got := r.header.Get("Cache-Control"); got == cacheControl {
					t.Errorf("GET %s: Cache-Control %q on a %d; errors must not be cached as data", tc.path, got, r.status)
				}
			}
		}
	})

	t.Run("not_modified", func(t *testing.T) {
		for _, p := range dataPaths {
			for _, inm := range []string{etag, "*", " * "} {
				r := a.getH(t, p, "If-None-Match", inm)
				if r.status != http.StatusNotModified {
					t.Errorf("GET %s, If-None-Match %q: status %d, want 304", p, inm, r.status)
					continue
				}
				if len(r.body) != 0 {
					t.Errorf("GET %s: 304 with a body (%d bytes); spec: no body", p, len(r.body))
				}
				if got := r.header.Get("ETag"); got != etag {
					t.Errorf("GET %s: 304 ETag %q, want %q", p, got, etag)
				}
				if got := r.header.Get("Cache-Control"); got != cacheControl {
					t.Errorf("GET %s: 304 Cache-Control %q, want %q", p, got, cacheControl)
				}
			}
		}
	})

	t.Run("different_etag_gives_200", func(t *testing.T) {
		for _, p := range dataPaths {
			for _, inm := range []string{`"d999-other"`, `"d0-other-build"`, `"nope"`} {
				r := a.getH(t, p, "If-None-Match", inm)
				if r.status != http.StatusOK {
					t.Errorf("GET %s, If-None-Match %q: status %d, want 200", p, inm, r.status)
					continue
				}
				if len(r.body) == 0 || !json.Valid(r.body) {
					t.Errorf("GET %s: 200 without a JSON body", p)
				}
				if got := r.header.Get("ETag"); got != etag {
					t.Errorf("GET %s: ETag %q, want %q", p, got, etag)
				}
			}
		}
	})
}

// TestHTTPCachingETagLists covers the If-None-Match forms that depend on
// the matcher of task T1 (lists, weak validators, malformed entries).
func TestHTTPCachingETagLists(t *testing.T) {
	t.Skip("pending task T1: docs/tasks/T1-etag-match.md")

	_, dsn := startDB(t, testdb.WithFixture("static_small"))
	a := newAPI(startAPI(t, dsn))
	waitReady(t, a)
	etag := a.getH(t, "/airports/TLV").header.Get("ETag")

	for _, tc := range []struct {
		inm  string
		want int
	}{
		{`"x", "y", ` + etag, http.StatusNotModified},
		{`"x",` + etag, http.StatusNotModified},
		{etag + `, "x"`, http.StatusNotModified},
		{"W/" + etag, http.StatusNotModified},
		{`"x", W/` + etag, http.StatusNotModified},
		{`garbage, ,, ` + etag, http.StatusNotModified},
		{`"x", "y"`, http.StatusOK},
		{`garbage`, http.StatusOK},
		{`,,`, http.StatusOK},
		{`w/` + etag, http.StatusOK},
		{etag[:len(etag)-1], http.StatusOK},
		{etag[1 : len(etag)-1], http.StatusOK},
	} {
		for _, p := range []string{"/airports/TLV", "/connections?from=TLV&to=JFK", "/stats/network"} {
			r := a.getH(t, p, "If-None-Match", tc.inm)
			if r.status != tc.want {
				t.Errorf("GET %s, If-None-Match %q: status %d, want %d", p, tc.inm, r.status, tc.want)
			}
			if tc.want == http.StatusNotModified && len(r.body) != 0 {
				t.Errorf("GET %s: 304 with a body", p)
			}
		}
	}
}

// TestDataVersionRefresh is the spec's observable cache test: a new
// succeeded import run plus a new route shows up in /stats/network within
// the refresh interval, and the ETag changes. A skipped run changes nothing.
func TestDataVersionRefresh(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	metricsAddr := freeAddr(t)
	a := newAPI(startAPIEnv(t, dsn,
		"CACHE_ENABLED=true",
		"CACHE_REFRESH_INTERVAL=1s",
		"METRICS_ADDR="+metricsAddr,
	))
	waitReady(t, a)

	before := a.getH(t, "/stats/network")
	oldETag := before.header.Get("ETag")
	if !etagV0.MatchString(oldETag) {
		t.Fatalf("ETag %q before any import run, want \"d0-<build>\"", oldETag)
	}
	checkNetworkTLV(t, before.body, 18, false)

	runID := insertRouteAndRun(t, pool, "succeeded")
	newETag := regexp.MustCompile(fmt.Sprintf(`^"d%d-[^"]+"$`, runID))

	var last fullResponse
	pollUntil(t, 15*time.Second, "/stats/network to show the new route and a new ETag", func() bool {
		last = a.getH(t, "/stats/network")
		return last.status == http.StatusOK && newETag.MatchString(last.header.Get("ETag")) &&
			networkHas(last.body, "LLBG", 19) && networkHas(last.body, "LLHZ", 1)
	}, func() string {
		return fmt.Sprintf("last: %d ETag %s\n%s", last.status, last.header.Get("ETag"), last.body)
	})
	etag := last.header.Get("ETag")
	validateResponse(t, "/stats/network", 200, "application/json", last.body)

	// Every data endpoint moves to the new ETag; the old one no longer matches.
	for _, p := range []string{"/airports/TLV", "/stats/airports/top", "/connections?from=TLV&to=JFK"} {
		if r := a.getH(t, p); r.header.Get("ETag") != etag {
			t.Errorf("GET %s: ETag %q, want %q", p, r.header.Get("ETag"), etag)
		}
		if r := a.getH(t, p, "If-None-Match", oldETag); r.status != http.StatusOK {
			t.Errorf("GET %s with the old ETag: status %d, want 200", p, r.status)
		}
		if r := a.getH(t, p, "If-None-Match", etag); r.status != http.StatusNotModified {
			t.Errorf("GET %s with the new ETag: status %d, want 304", p, r.status)
		}
	}
	// The new route is in the other stats too: LLHZ now has a route out.
	var top struct{ Items []topAirport }
	a.ok(t, "/stats/airports/top", "/stats/airports/top", &top)
	// LLHZ joins the 1-route tie, ordered by ident: EGKK, LFPG, LLER, LLHZ, LTFM.
	if n := len(top.Items); n != 10 || top.Items[8].Airport.Ident != "LLHZ" || top.Items[8].Routes != 1 || top.Items[9].Airport.Ident != "LTFM" {
		t.Errorf("top airports after the import: %d items, want 10 with LLHZ (1 route) 9th, before LTFM", n)
	}

	pollUntil(t, 10*time.Second, "contrail_cache_data_version to follow the snapshot", func() bool {
		s := find(scrape(t, metricsAddr), "contrail_cache_data_version", nil)
		return len(s) == 1 && s[0].value == float64(runID)
	}, func() string { return fmt.Sprint(find(scrape(t, metricsAddr), "contrail_cache_data_version", nil)) })

	// A skipped run with a higher id does not change the data version.
	// (A negative check needs some waiting: three refresh intervals.)
	insertRun(t, pool, "skipped")
	insertRun(t, pool, "failed")
	time.Sleep(3500 * time.Millisecond)
	if got := a.getH(t, "/stats/network").header.Get("ETag"); got != etag {
		t.Errorf("ETag %q after a skipped and a failed run, want %q unchanged", got, etag)
	}
}

// TestDataVersionCacheOff: with CACHE_ENABLED=false the stats run their SQL
// on every request (new data shows at once), and the ETag still follows the
// data version.
func TestDataVersionCacheOff(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	a := newAPI(startAPIEnv(t, dsn, "CACHE_ENABLED=false", "CACHE_REFRESH_INTERVAL=1s"))
	waitReady(t, a)

	r := a.getH(t, "/stats/network")
	if !etagV0.MatchString(r.header.Get("ETag")) || r.header.Get("Cache-Control") != cacheControl {
		t.Fatalf("cache off: ETag %q Cache-Control %q; spec: ETags still work", r.header.Get("ETag"), r.header.Get("Cache-Control"))
	}
	runID := insertRouteAndRun(t, pool, "succeeded")

	r = a.getH(t, "/stats/network")
	if !networkHas(r.body, "LLBG", 19) || !networkHas(r.body, "LLHZ", 1) {
		t.Errorf("cache off: /stats/network right after the insert does not show the new route; spec: SQL on every request\n%s", r.body)
	}
	newETag := regexp.MustCompile(fmt.Sprintf(`^"d%d-[^"]+"$`, runID))
	pollUntil(t, 15*time.Second, "the ETag to follow the new data version", func() bool {
		r = a.getH(t, "/stats/network")
		return newETag.MatchString(r.header.Get("ETag"))
	}, func() string { return "last ETag " + r.header.Get("ETag") })
	// The memory engine still has a graph and answers connections.
	var c connections
	a.ok(t, "/connections", "/connections?from=TLV&to=JFK", &c)
	if len(c.Items) != 5 {
		t.Errorf("cache off: TLV->JFK %v, want the 5 default itineraries", paths(c))
	}
}

// insertRouteAndRun adds the route LLHZ->LLBG (Unknown Charter) and then an
// import run with the given status, in one transaction, and returns the
// run's id.
func insertRouteAndRun(t *testing.T, pool *pgxpool.Pool, status string) int64 {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		INSERT INTO routes (airline_id, src_airport_id, dst_airport_id, codeshare, stops, equipment, distance_km)
		SELECT 6, s.id, d.id, false, 0, '{}', ST_Distance(s.location, d.location) / 1000.0
		FROM airports s, airports d WHERE s.ident = 'LLHZ' AND d.ident = 'LLBG'`); err != nil {
		t.Fatalf("insert route: %v", err)
	}
	var id int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO import_runs (source, checksum, status, finished_at, rows_loaded)
		VALUES ('e2e/routes.dat', 'e2e-checksum', $1, now(), 1) RETURNING id`, status).Scan(&id); err != nil {
		t.Fatalf("insert import run: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertRun(t *testing.T, pool *pgxpool.Pool, status string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO import_runs (source, checksum, status, finished_at)
		VALUES ('e2e/routes.dat', 'e2e-checksum-2', $1, now())`, status); err != nil {
		t.Fatalf("insert %s run: %v", status, err)
	}
}

func networkHas(body []byte, ident string, routes int) bool {
	var r struct{ Items []networkAirport }
	if json.Unmarshal(body, &r) != nil {
		return false
	}
	for _, it := range r.Items {
		if it.Airport.Ident == ident {
			return it.Routes == routes
		}
	}
	return false
}

func checkNetworkTLV(t *testing.T, body []byte, routes int, llhz bool) {
	t.Helper()
	if !networkHas(body, "LLBG", routes) {
		t.Fatalf("/stats/network: LLBG does not have %d routes\n%s", routes, body)
	}
	var r struct{ Items []networkAirport }
	_ = json.Unmarshal(body, &r)
	for _, it := range r.Items {
		if it.Airport.Ident == "LLHZ" && !llhz {
			t.Fatalf("/stats/network: LLHZ present before it has routes")
		}
	}
}

// pollUntil retries cond every 200ms until it holds or the deadline passes.
func pollUntil(t *testing.T, timeout time.Duration, what string, cond func() bool, last func() string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited %v for %s; %s", timeout, what, last())
		}
		time.Sleep(200 * time.Millisecond)
	}
}
