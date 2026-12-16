package e2e

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// api is a tiny client for the running api binary.
type api struct {
	base   string
	client *http.Client
}

func newAPI(base string) *api {
	return &api{base: base, client: &http.Client{Timeout: 10 * time.Second}}
}

type response struct {
	status      int
	contentType string
	body        []byte
}

func (a *api) get(t *testing.T, path string) response {
	t.Helper()
	resp, err := a.client.Get(a.base + "/api/v1" + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: read body: %v", path, err)
	}
	return response{status: resp.StatusCode, contentType: resp.Header.Get("Content-Type"), body: body}
}

// ok GETs path, requires 200 + application/json, validates the body against
// the OpenAPI schema of pathTemplate, and decodes it into out.
func (a *api) ok(t *testing.T, pathTemplate, path string, out any) {
	t.Helper()
	r := a.get(t, path)
	if r.status != http.StatusOK {
		t.Fatalf("GET %s: status %d, want 200\nbody: %s", path, r.status, r.body)
	}
	if !strings.HasPrefix(r.contentType, "application/json") {
		t.Errorf("GET %s: Content-Type %q; spec: \"Responses are application/json\"", path, r.contentType)
	}
	validateResponse(t, pathTemplate, r.status, "application/json", r.body)
	if out != nil {
		if err := json.Unmarshal(r.body, out); err != nil {
			t.Fatalf("GET %s: decode: %v\nbody: %s", path, err, r.body)
		}
	}
}

// raw GETs path (expecting 200) and decodes it into a generic map, for
// checks on the JSON shape itself (null vs omitted, [] vs null).
func (a *api) raw(t *testing.T, pathTemplate, path string) map[string]any {
	t.Helper()
	var m map[string]any
	a.ok(t, pathTemplate, path, &m)
	return m
}

// problem GETs path and requires an RFC 9457 problem with the given status.
func (a *api) problem(t *testing.T, path string, status int, rule string) {
	t.Helper()
	r := a.get(t, path)
	if r.status != status {
		t.Errorf("GET %s: status %d, want %d (spec: %s)\nbody: %s", path, r.status, status, rule, r.body)
		return
	}
	if !strings.HasPrefix(r.contentType, "application/problem+json") {
		t.Errorf("GET %s: Content-Type %q; spec: \"Errors are application/problem+json\"", path, r.contentType)
	}
	validateResponse(t, "", r.status, "application/problem+json", r.body)
	var p struct {
		Type   *string `json:"type"`
		Title  *string `json:"title"`
		Status *int    `json:"status"`
		Detail *string `json:"detail"`
	}
	if err := json.Unmarshal(r.body, &p); err != nil {
		t.Errorf("GET %s: problem body is not JSON: %v\n%s", path, err, r.body)
		return
	}
	if p.Type == nil || p.Title == nil || p.Status == nil || p.Detail == nil {
		t.Errorf("GET %s: spec: errors carry \"type, title, status and detail\"; got %s", path, r.body)
	}
	if p.Status != nil && *p.Status != status {
		t.Errorf("GET %s: problem status %d, HTTP status %d; they must agree", path, *p.Status, status)
	}
}

// --- Response types (decoded views of the OpenAPI schemas) ---

type location struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

type country struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Continent string `json:"continent"`
}

type airportSummary struct {
	Ident        string   `json:"ident"`
	IATA         *string  `json:"iata"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Municipality *string  `json:"municipality"`
	CountryCode  string   `json:"country_code"`
	Location     location `json:"location"`
}

type nearbyAirport struct {
	airportSummary
	DistanceKm float64 `json:"distance_km"`
}

type airportDetail struct {
	airportSummary
	ICAO             *string `json:"icao"`
	Country          country `json:"country"`
	RegionCode       *string `json:"region_code"`
	ElevationFt      *int    `json:"elevation_ft"`
	ScheduledService bool    `json:"scheduled_service"`
	Stats            struct {
		RoutesOut    int `json:"routes_out"`
		RoutesIn     int `json:"routes_in"`
		Destinations int `json:"destinations"`
		Airlines     int `json:"airlines"`
	} `json:"stats"`
}

type destAirline struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	IATA      *string  `json:"iata"`
	Codeshare bool     `json:"codeshare"`
	Stops     int      `json:"stops"`
	Equipment []string `json:"equipment"`
}

type destination struct {
	Airport    airportSummary `json:"airport"`
	DistanceKm float64        `json:"distance_km"`
	Airlines   []destAirline  `json:"airlines"`
}

type airlineSummary struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	IATA        *string `json:"iata"`
	ICAO        *string `json:"icao"`
	CountryCode *string `json:"country_code"`
	Active      bool    `json:"active"`
}

type airlineDetail struct {
	airlineSummary
	Alias    *string  `json:"alias"`
	Callsign *string  `json:"callsign"`
	Country  *country `json:"country"`
	Stats    struct {
		Routes    int `json:"routes"`
		Airports  int `json:"airports"`
		Countries int `json:"countries"`
	} `json:"stats"`
}

type route struct {
	Src        airportSummary `json:"src"`
	Dst        airportSummary `json:"dst"`
	DistanceKm float64        `json:"distance_km"`
	Codeshare  bool           `json:"codeshare"`
	Stops      int            `json:"stops"`
	Equipment  []string       `json:"equipment"`
}

type page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// collectPages follows next_cursor from path (which must already carry a
// query string, possibly empty "?") and returns every item in page order.
// It enforces the pagination rules on each page.
func collectPages[T any](t *testing.T, a *api, pathTemplate, path string, limit int) []T {
	t.Helper()
	sep := "&"
	if strings.HasSuffix(path, "?") {
		sep = ""
	}
	var all []T
	cursor := ""
	for i := 0; ; i++ {
		if i > 100 {
			t.Fatalf("%s: more than 100 pages with limit=%d; next_cursor never ends", path, limit)
		}
		p := path + sep + "limit=" + itoa(limit)
		if cursor != "" {
			p += "&cursor=" + url.QueryEscape(cursor)
		}
		var pg page[T]
		a.ok(t, pathTemplate, p, &pg)
		if len(pg.Items) > limit {
			t.Fatalf("GET %s: %d items, more than limit=%d", p, len(pg.Items), limit)
		}
		all = append(all, pg.Items...)
		if pg.NextCursor == nil {
			return all
		}
		if len(pg.Items) == 0 {
			t.Fatalf("GET %s: empty page but next_cursor is not null; spec: an empty result is {\"items\": [], \"next_cursor\": null}", p)
		}
		cursor = *pg.NextCursor
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func idents(as []airportSummary) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.Ident
	}
	return out
}

func str(p *string) string {
	if p == nil {
		return "<null>"
	}
	return *p
}

// roundedTo reports whether x has at most n decimals.
func roundedTo(x float64, n int) bool {
	f := math.Pow(10, float64(n))
	return math.Abs(x*f-math.Round(x*f)) < 1e-6
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

func equalStrings(a, b []string) bool {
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
