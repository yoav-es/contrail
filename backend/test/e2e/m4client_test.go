package e2e

import (
	"bufio"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Helpers for the M4 tests (docs/specs/connections.md, stats-cache.md,
// observability.md).

// fullResponse is a response with its headers.
type fullResponse struct {
	status int
	header http.Header
	body   []byte
}

// getH GETs /api/v1+path with the given request headers (name, value pairs).
func (a *api) getH(t *testing.T, path string, kv ...string) fullResponse {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, a.base+"/api/v1"+path, nil)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	for i := 0; i+1 < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	resp, err := a.client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: read body: %v", path, err)
	}
	return fullResponse{status: resp.StatusCode, header: resp.Header, body: body}
}

// problemDetail GETs path, requires a problem with the given status and
// returns its detail.
func (a *api) problemDetail(t *testing.T, path string, status int, rule string) string {
	t.Helper()
	a.problem(t, path, status, rule)
	r := a.get(t, path)
	var p struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(r.body, &p)
	return p.Detail
}

// --- Connections ---

type legAirline struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	IATA      *string `json:"iata"`
	Codeshare bool    `json:"codeshare"`
	Stops     int     `json:"stops"`
}

type leg struct {
	Src        airportSummary `json:"src"`
	Dst        airportSummary `json:"dst"`
	DistanceKm float64        `json:"distance_km"`
	Airlines   []legAirline   `json:"airlines"`
}

type itinerary struct {
	Stops           int     `json:"stops"`
	TotalDistanceKm float64 `json:"total_distance_km"`
	DetourFactor    float64 `json:"detour_factor"`
	Legs            []leg   `json:"legs"`
}

type connections struct {
	From             airportSummary `json:"from"`
	To               airportSummary `json:"to"`
	DirectDistanceKm float64        `json:"direct_distance_km"`
	Items            []itinerary    `json:"items"`
}

// path renders an itinerary as "TLV-LHR-JFK" (IATA codes, ident if none).
func (it itinerary) path() string {
	if len(it.Legs) == 0 {
		return "<no legs>"
	}
	code := func(a airportSummary) string {
		if a.IATA != nil {
			return *a.IATA
		}
		return a.Ident
	}
	parts := []string{code(it.Legs[0].Src)}
	for _, l := range it.Legs {
		parts = append(parts, code(l.Dst))
	}
	return strings.Join(parts, "-")
}

func paths(c connections) []string {
	out := make([]string, len(c.Items))
	for i, it := range c.Items {
		out[i] = it.path()
	}
	return out
}

// --- Stats ---

type topAirport struct {
	Airport      airportSummary `json:"airport"`
	Routes       int            `json:"routes"`
	Destinations int            `json:"destinations"`
	Airlines     int            `json:"airlines"`
}

type distanceBucket struct {
	FromKm int `json:"from_km"`
	ToKm   int `json:"to_km"`
	Routes int `json:"routes"`
}

type histogram struct {
	BucketKm int `json:"bucket_km"`
	Summary  struct {
		Routes   int      `json:"routes"`
		MedianKm *float64 `json:"median_km"`
		P90Km    *float64 `json:"p90_km"`
		MaxKm    *float64 `json:"max_km"`
	} `json:"summary"`
	Items []distanceBucket `json:"items"`
}

type countryStats struct {
	Country  country `json:"country"`
	Airports int     `json:"airports"`
	Routes   int     `json:"routes"`
	Airlines int     `json:"airlines"`
}

type networkAirport struct {
	Airport      airportSummary `json:"airport"`
	Routes       int            `json:"routes"`
	Destinations int            `json:"destinations"`
}

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// --- Prometheus text format ---

type sample struct {
	name   string
	labels map[string]string
	value  float64
}

var labelRE = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)="((?:[^"\\]|\\.)*)"`)

// parseMetrics parses the Prometheus text exposition format (enough of it
// for these tests: one sample per non-comment line, no timestamps needed).
func parseMetrics(t *testing.T, text string) []sample {
	t.Helper()
	var out []sample
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		s := sample{labels: map[string]string{}}
		var rest string
		if i := strings.IndexByte(line, '{'); i >= 0 {
			j := strings.LastIndexByte(line, '}')
			if j < i {
				t.Fatalf("metrics: bad line %q", line)
			}
			s.name = line[:i]
			for _, m := range labelRE.FindAllStringSubmatch(line[i+1:j], -1) {
				s.labels[m[1]] = m[2]
			}
			rest = strings.TrimSpace(line[j+1:])
		} else {
			f := strings.Fields(line)
			s.name, rest = f[0], strings.Join(f[1:], " ")
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			t.Fatalf("metrics: no value in %q", line)
		}
		v, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			t.Fatalf("metrics: bad value in %q: %v", line, err)
		}
		s.value = v
		out = append(out, s)
	}
	return out
}

// scrape GETs http://<addr>/metrics and parses it.
func scrape(t *testing.T, addr string) []sample {
	t.Helper()
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatalf("GET %s/metrics: %v", addr, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s/metrics: read: %v", addr, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s/metrics: status %d, want 200\n%s", addr, resp.StatusCode, body)
	}
	return parseMetrics(t, string(body))
}

// find returns the samples named name whose labels include all of want.
func find(samples []sample, name string, want map[string]string) []sample {
	var out []sample
	for _, s := range samples {
		if s.name != name {
			continue
		}
		ok := true
		for k, v := range want {
			if s.labels[k] != v {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, s)
		}
	}
	return out
}
