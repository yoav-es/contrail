package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Fake OpenSky and adsb.lol servers for the M6 tests
// (docs/specs/live-sources.md §2, §3, §5, §10). They follow the shapes in
// the spec, serve made-up aircraft and record every request, so a test can
// check what the poller sent. No test calls a real provider.

// deadURL is a local address nothing listens on. Tests point every provider
// URL they don't use at it, so a mistake can never reach a real service.
const deadURL = "http://127.0.0.1:1"

// Placeholder credentials (never real ones).
const (
	dummyClientID     = "dummy1-client"
	dummyClientSecret = "dummy1-secret-placeholder"  // gitleaks:allow (fake test value)
	dummyADSBKey      = "dummy2-adsblol-placeholder" // gitleaks:allow (fake test value)
)

// --- OpenSky ---

type tokenReq struct {
	at                     time.Time
	method, grantType      string
	clientID, secret       string
	basicAuth, formSecrets bool
}

type statesReq struct {
	at     time.Time
	auth   string // Authorization header, "" when absent
	query  url.Values
	time   int64 // the "time" the fake answered with (0 when it did not answer 200)
	status int
}

// fakeOpenSky serves POST /token (OAuth2 client credentials) and
// GET /states/all.
type fakeOpenSky struct {
	srv *httptest.Server

	mu sync.Mutex
	// Configuration (set before the poller starts).
	wantQuery      url.Values                     // exact query /states/all must receive
	states         func(now int64) []any          // state arrays; nil func means "states": null
	remaining      string                         // X-Rate-Limit-Remaining; "" omits the header
	reject         func(bearer string, n int) int // status for the n-th (0-based) states request, 0 = serve
	retryAfterSecs string                         // X-Rate-Limit-Retry-After-Seconds on a 429
	// Observations.
	tokens   []tokenReq
	requests []statesReq
	problems []string
	issued   int
}

func newFakeOpenSky(t *testing.T) *fakeOpenSky {
	t.Helper()
	f := &fakeOpenSky{}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", f.token)
	mux.HandleFunc("/states/all", f.statesAll)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.problemf("unexpected request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOpenSky) apiURL() string   { return f.srv.URL }
func (f *fakeOpenSky) tokenURL() string { return f.srv.URL + "/token" }

func (f *fakeOpenSky) problemf(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.problems = append(f.problems, fmt.Sprintf(format, args...))
}

func (f *fakeOpenSky) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	tr := tokenReq{at: time.Now(), method: r.Method, grantType: r.PostForm.Get("grant_type")}
	if id, secret, ok := r.BasicAuth(); ok {
		// x/oauth2 URL-encodes the pair inside Basic auth.
		tr.basicAuth = true
		tr.clientID, _ = url.QueryUnescape(id)
		tr.secret, _ = url.QueryUnescape(secret)
	} else {
		tr.formSecrets = true
		tr.clientID, tr.secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	f.mu.Lock()
	f.tokens = append(f.tokens, tr)
	ok := r.Method == http.MethodPost && tr.grantType == "client_credentials" &&
		tr.clientID == dummyClientID && tr.secret == dummyClientSecret
	if ok {
		f.issued++
	}
	n := f.issued
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "tok-" + strconv.Itoa(n),
		"token_type":   "Bearer",
		"expires_in":   1800,
	})
}

func (f *fakeOpenSky) statesAll(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := statesReq{at: time.Now(), auth: r.Header.Get("Authorization"), query: q}

	f.mu.Lock()
	n := len(f.requests)
	defer func() {
		f.requests = append(f.requests, req)
		f.mu.Unlock()
	}()

	if r.Method != http.MethodGet {
		f.problems = append(f.problems, "states/all: method "+r.Method)
	}
	if f.wantQuery != nil && q.Encode() != f.wantQuery.Encode() {
		f.problems = append(f.problems, fmt.Sprintf("states/all: query %q, want exactly %q", r.URL.RawQuery, f.wantQuery.Encode()))
		req.status = http.StatusBadRequest
		http.Error(w, "bad query", req.status)
		return
	}
	if f.reject != nil {
		if code := f.reject(strings.TrimPrefix(req.auth, "Bearer "), n); code != 0 {
			req.status = code
			if code == http.StatusTooManyRequests && f.retryAfterSecs != "" {
				w.Header().Set("X-Rate-Limit-Retry-After-Seconds", f.retryAfterSecs)
			}
			// A body the poller must not copy into its error (spec §2).
			http.Error(w, "fake-body-marker-"+strconv.Itoa(code), code)
			return
		}
	}
	now := time.Now().Unix()
	body := map[string]any{"time": now, "states": nil}
	if f.states != nil {
		body["states"] = f.states(now)
	}
	if f.remaining != "" {
		w.Header().Set("X-Rate-Limit-Remaining", f.remaining)
	}
	w.Header().Set("Content-Type", "application/json")
	req.status, req.time = http.StatusOK, now
	_ = json.NewEncoder(w).Encode(body)
}

func (f *fakeOpenSky) snapshot() (tokens []tokenReq, reqs []statesReq, problems []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tokenReq(nil), f.tokens...), append([]statesReq(nil), f.requests...), append([]string(nil), f.problems...)
}

// checkNoProblems fails the test for every request the fake had to refuse.
func (f *fakeOpenSky) checkNoProblems(t *testing.T) {
	t.Helper()
	_, _, problems := f.snapshot()
	for _, p := range problems {
		t.Errorf("fake OpenSky: %s", p)
	}
}

// --- adsb.lol ---

type pointReq struct {
	at               time.Time
	lat, lon, radius string
	apiKey           string
	hasAPIKey        bool
	now              time.Time // the "now" the fake answered with
}

type listReq struct {
	at        time.Time
	list      string
	apiKey    string
	hasAPIKey bool
}

// fakeADSBLol serves GET /v2/point/{lat}/{lon}/{radius}, /v2/pia and
// /v2/ladd.
type fakeADSBLol struct {
	srv *httptest.Server

	mu sync.Mutex
	// Configuration.
	aircraft  func(now time.Time) []map[string]any
	pia, ladd []map[string]any
	// Observations.
	points   []pointReq
	lists    []listReq
	problems []string
}

func newFakeADSBLol(t *testing.T) *fakeADSBLol {
	t.Helper()
	f := &fakeADSBLol{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v2/point/{lat}/{lon}/{radius}", f.point)
	mux.HandleFunc("GET /v2/pia", func(w http.ResponseWriter, r *http.Request) { f.list(w, r, "pia") })
	mux.HandleFunc("GET /v2/ladd", func(w http.ResponseWriter, r *http.Request) { f.list(w, r, "ladd") })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.problems = append(f.problems, fmt.Sprintf("unexpected request %s %s", r.Method, r.URL))
		f.mu.Unlock()
		http.NotFound(w, r)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeADSBLol) url() string { return f.srv.URL }

// adsbNow is the fake's clock: the current second plus 500 ms, so the
// source's truncation to whole seconds is visible.
func adsbNow() time.Time { return time.Now().Truncate(time.Second).Add(500 * time.Millisecond) }

func writeADSB(w http.ResponseWriter, now time.Time, ac []map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ac":    ac,
		"msg":   "No error",
		"now":   now.UnixMilli(),
		"total": len(ac),
		"ctime": now.UnixMilli(),
		"ptime": 1,
	})
}

func (f *fakeADSBLol) point(w http.ResponseWriter, r *http.Request) {
	now := adsbNow()
	key, has := r.Header["X-Api-Key"]
	req := pointReq{at: time.Now(), lat: r.PathValue("lat"), lon: r.PathValue("lon"), radius: r.PathValue("radius"), hasAPIKey: has, now: now}
	if has {
		req.apiKey = key[0]
	}
	f.mu.Lock()
	f.points = append(f.points, req)
	fn := f.aircraft
	f.mu.Unlock()
	var ac []map[string]any
	if fn != nil {
		ac = fn(now)
	}
	writeADSB(w, now, ac)
}

func (f *fakeADSBLol) list(w http.ResponseWriter, r *http.Request, name string) {
	key, has := r.Header["X-Api-Key"]
	req := listReq{at: time.Now(), list: name, hasAPIKey: has}
	if has {
		req.apiKey = key[0]
	}
	f.mu.Lock()
	f.lists = append(f.lists, req)
	ac := f.pia
	if name == "ladd" {
		ac = f.ladd
	}
	f.mu.Unlock()
	writeADSB(w, adsbNow(), ac)
}

func (f *fakeADSBLol) snapshot() (points []pointReq, lists []listReq, problems []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pointReq(nil), f.points...), append([]listReq(nil), f.lists...), append([]string(nil), f.problems...)
}

func (f *fakeADSBLol) checkNoProblems(t *testing.T) {
	t.Helper()
	_, _, problems := f.snapshot()
	for _, p := range problems {
		t.Errorf("fake adsb.lol: %s", p)
	}
}

// --- Shared fixtures ---

// The made-up OpenSky aircraft (spec §2 mapping table). Box: osBox.
const (
	osFull     = "abc001" // every field, array longer than 18
	osShort    = "abc002" // "ABC002" padded, 9-element array, nulls
	osNoLon    = "abc003" // longitude null: skipped
	osNoLat    = "abc004" // latitude null: skipped
	osPIA      = "abc006" // on the PIA list
	osLADD     = "abc007" // on the LADD list
	osOptOut   = "abc008" // in the opt-out file
	osBoth     = "abc00a" // on both lists: reason pia (first match)
	osInvalid  = "zzzzzz" // not hex: dropped by Valid
	osCountry  = "Testland"
	osCallsign = "DUM101"
)

// osBox is (20 - 0) x (60 - 40) = 400 square degrees: 3 credits (spec §2).
var osBox = bbox{minLon: 0, minLat: 40, maxLon: 20, maxLat: 60}

// openSkyStates is the fake's state list at time now.
func openSkyStates(now int64) []any {
	row := func(icao string, lon, lat any) []any {
		return []any{icao, "DUM" + icao[3:] + " ", osCountry, now - 2, now - 1, lon, lat, 1000.0, false, 100.0, 10.0, 0.0,
			nil, 1000.0, "1000", false, 0}
	}
	return []any{
		// 19 elements: indexes past 17 are ignored.
		[]any{osFull, osCallsign + "  ", osCountry, now - 3, now - 1, 10.5, 50.25, 10000.5, false, 230.25, 90.5, -1.5,
			nil, 10100.0, "7000", false, 0, 1, "extra"},
		// 9 elements: indexes 9-11 count as null. time_position null: last_contact.
		[]any{" ABC002 ", nil, osCountry, nil, now - 1, 11.0, 51.0, nil, true},
		row(osNoLon, nil, 52.0),
		row(osNoLat, 12.0, nil),
		row(osPIA, 13.0, 53.0),
		row(osLADD, 14.0, 54.0),
		row(osOptOut, 15.0, 55.0),
		row(osBoth, 16.0, 56.0),
		row(osInvalid, 17.0, 57.0),
	}
}

// The PIA and LADD lists the fake serves: "~" entries are not ICAO
// addresses and must be ignored, so each list has 2 usable entries.
func fakePIAList() []map[string]any {
	return []map[string]any{{"hex": osPIA}, {"hex": strings.ToUpper(osBoth)}, {"hex": "~abc0ff"}}
}

func fakeLADDList() []map[string]any {
	return []map[string]any{{"hex": osLADD}, {"hex": osBoth}, {"hex": "~abc0fe"}}
}

// The made-up adsb.lol aircraft (spec §3 mapping table). Box: adsbBox.
const (
	adFull     = "abd001" // every field, upper case in the feed
	adGround   = "abd002" // alt_baro "ground", only seen (no seen_pos)
	adBare     = "abd003" // position only
	adTilde    = "abd004" // "~abd004": not an ICAO address, skipped
	adNoLat    = "abd005" // lat missing (lastPosition ignored): skipped
	adOutside  = "abd006" // outside the bbox
	adPIA      = "abd007" // dbFlags 4
	adLADD     = "abd008" // dbFlags 8
	adBoth     = "abd009" // dbFlags 12: reason pia
	adMilitary = "abd00a" // dbFlags 1 (military): kept
	adOptOut   = "abd00b" // in the opt-out file
)

// adsbKept are the adsb.lol aircraft that must be stored.
var adsbKept = []string{adFull, adGround, adBare, adMilitary}

// adsbDropped must never be stored.
var adsbDropped = []string{adTilde, adNoLat, adOutside, adPIA, adLADD, adBoth, adOptOut}

// adsbBox: centre (46.375, 11.375).
var adsbBox = bbox{minLon: 10.5, minLat: 45.25, maxLon: 12.25, maxLat: 47.5}

func adsbAircraft(time.Time) []map[string]any {
	base := func(hex string, lat, lon float64, flags int) map[string]any {
		return map[string]any{"hex": hex, "type": "adsb_icao", "flight": "DUM" + hex[3:] + "  ", "lat": lat, "lon": lon,
			"alt_baro": 20000, "gs": 300.0, "track": 45.0, "baro_rate": 0, "seen_pos": 1.2, "seen": 0.4, "dbFlags": flags}
	}
	return []map[string]any{
		{"hex": strings.ToUpper(adFull), "type": "adsb_icao", "flight": "DUM202  ", "r": "D-UMMY", "t": "A320",
			"lat": 46.0, "lon": 11.0, "alt_baro": 35000, "alt_geom": 35500, "gs": 450.0, "track": 270.25,
			"baro_rate": -1500, "squawk": "1000", "seen_pos": 2.7, "seen": 0.3, "rssi": -20.5, "messages": 100},
		{"hex": adGround, "type": "adsb_icao", "lat": 46.5, "lon": 11.5, "alt_baro": "ground", "gs": 12.0, "seen": 1.0},
		{"hex": adBare, "lat": 47.0, "lon": 12.0, "seen_pos": 0.0},
		{"hex": "~" + adTilde, "type": "tisb_trackfile", "lat": 46.1, "lon": 11.1, "alt_baro": 3000, "seen_pos": 0.5},
		{"hex": adNoLat, "lon": 11.2, "alt_baro": 3000, "lastPosition": map[string]any{"lat": 46.2, "lon": 11.2, "seen_pos": 30.0}},
		base(adOutside, 50.0, 11.0, 0),
		base(adPIA, 46.3, 11.3, 4),
		base(adLADD, 46.4, 11.4, 8),
		base(adBoth, 46.6, 11.6, 12),
		base(adMilitary, 46.7, 11.7, 1),
		base(adOptOut, 46.8, 11.8, 0),
	}
}

// writeOptOut writes an opt-out file (spec §5) and returns its path.
func writeOptOut(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "optout.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// sortedKeys returns the keys of m in order.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
