package opensky

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
)

// fake is an OpenSky stand-in: a token endpoint and /states/all. states
// answers each states request in turn (the last answer repeats).
type fake struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	tokens int      // token requests so far
	auths  []string // Authorization header of each states request
	query  string   // last states query
	states []func(w http.ResponseWriter)
}

func newFake(t *testing.T, states ...func(w http.ResponseWriter)) *fake {
	f := &fake{t: t, states: states}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("token form: %v", err)
		}
		if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("client_id") != "dummy1" || r.Form.Get("client_secret") != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"error":"invalid_client","error_description":"body text"}`)
			return
		}
		f.mu.Lock()
		f.tokens++
		n := f.tokens
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"tok%d","token_type":"Bearer","expires_in":1800}`, n)
	})
	mux.HandleFunc("GET /api/states/all", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.query = r.URL.RawQuery
		a := f.states[min(len(f.auths)-1, len(f.states)-1)]
		f.mu.Unlock()
		a(w)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) source(t *testing.T, id, secret string) *Source {
	t.Helper()
	s, err := New(Config{BaseURL: f.srv.URL + "/api/", TokenURL: f.srv.URL + "/token", ClientID: id, ClientSecret: secret})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func body(code int, header map[string]string, b string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(code)
		io.WriteString(w, b) //nolint:errcheck // a test server
	}
}

// unauthorized answers 401 unless the request carries want.
func (f *fake) requireToken(want string, then func(w http.ResponseWriter)) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		if f.auths[len(f.auths)-1] != "Bearer "+want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		then(w)
	}
}

var area = live.BBox{MinLon: -25, MinLat: 10, MaxLon: 65.5, MaxLat: 72}

const statesBody = `{"time": 1766000000, "states": [
 ["4B1A2C", "ELY001  ", "Israel", 1765999990, 1765999995, 34.5, 32.25, 10000.5, false, 230.1, 90.5, -1.5, null, 10050, "1234", false, 0, 3],
 ["aaaaaa", null, "Germany", null, 1765999980, 8.5, 50.1, null, true, 0, null, null],
 ["bbbbbb", "X", "France", 1, 1, null, 48.0, 100, false, 1, 1, 1],
 ["cccccc", "Y", "Spain", 1, 1, 2.0, null],
 ["dddddd", "Z", "Italy", 1765999970, 1, 12.0, 41.0, 500],
 ["eeeeee", "W", "Austria", 1765999970, 1, 16.0, 48.0, 600, false, 100, 180, 0, null, 650, "7000", false, 0, 1, "future field"],
 ["ffffff", "V", "Egypt", 1765999970, 1, 66.0, 30.0]
]}`

func TestFetchMapping(t *testing.T) {
	f := newFake(t, body(200, map[string]string{"X-Rate-Limit-Remaining": "3996"}, statesBody))
	snap, err := f.source(t, "", "").Fetch(context.Background(), area)
	if err != nil {
		t.Fatal(err)
	}
	if f.query != "lamin=10&lomin=-25&lamax=72&lomax=65.5" {
		t.Errorf("query %q", f.query)
	}
	if !snap.ObservedAt.Equal(time.Unix(1766000000, 0)) || snap.CreditsRemaining == nil || *snap.CreditsRemaining != 3996 {
		t.Errorf("snapshot %v credits %v", snap.ObservedAt, snap.CreditsRemaining)
	}
	// bbbbbb (null longitude) and cccccc (short array, no latitude) are
	// skipped, ffffff is outside the box.
	if len(snap.States) != 4 {
		t.Fatalf("%d states: %+v", len(snap.States), snap.States)
	}
	s := snap.States[0]
	if s.ICAO24 != "4b1a2c" || s.Callsign != "ELY001" || s.OriginCountry != "Israel" || s.Lat != 32.25 || s.Lon != 34.5 ||
		*s.BaroAltitudeM != 10000.5 || s.OnGround || *s.VelocityMS != 230.1 || *s.HeadingDeg != 90.5 || *s.VerticalRateMS != -1.5 ||
		!s.ObservedAt.Equal(time.Unix(1765999990, 0)) || s.Privacy != 0 {
		t.Errorf("full vector: %+v", s)
	}
	s = snap.States[1] // nulls, and time_position null: last_contact
	if s.ICAO24 != "aaaaaa" || s.Callsign != "" || s.BaroAltitudeM != nil || !s.OnGround || *s.VelocityMS != 0 ||
		s.HeadingDeg != nil || s.VerticalRateMS != nil || !s.ObservedAt.Equal(time.Unix(1765999980, 0)) {
		t.Errorf("nulls: %+v", s)
	}
	s = snap.States[2] // 8 elements: everything past index 7 is null
	if s.ICAO24 != "dddddd" || *s.BaroAltitudeM != 500 || s.OnGround || s.VelocityMS != nil || s.HeadingDeg != nil || s.VerticalRateMS != nil {
		t.Errorf("short array: %+v", s)
	}
	if snap.States[3].ICAO24 != "eeeeee" || *snap.States[3].HeadingDeg != 180 {
		t.Errorf("long array: %+v", snap.States[3])
	}
}

func TestFetchEmptyAndCredits(t *testing.T) {
	for name, tc := range map[string]struct {
		header map[string]string
		body   string
	}{
		"null states":     {map[string]string{"X-Rate-Limit-Remaining": "x"}, `{"time": 1766000000, "states": null}`},
		"missing states":  {nil, `{"time": 1766000000}`},
		"empty states":    {map[string]string{"X-Rate-Limit-Remaining": ""}, `{"time": 1766000000, "states": []}`},
		"credits invalid": {map[string]string{"X-Rate-Limit-Remaining": "1.5"}, `{"time": 1766000000, "states": []}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, body(200, tc.header, tc.body))
			snap, err := f.source(t, "", "").Fetch(context.Background(), area)
			if err != nil || len(snap.States) != 0 || snap.CreditsRemaining != nil {
				t.Fatalf("%+v %v", snap, err)
			}
		})
	}
}

func TestAnonymousSendsNoAuthorization(t *testing.T) {
	f := newFake(t, body(200, nil, `{"time":1,"states":null}`))
	s := f.source(t, "", "")
	if !s.Anonymous() {
		t.Fatal("not anonymous")
	}
	if _, err := s.Fetch(context.Background(), area); err != nil {
		t.Fatal(err)
	}
	if f.tokens != 0 || f.auths[0] != "" {
		t.Fatalf("tokens %d, Authorization %q", f.tokens, f.auths[0])
	}
}

func TestTokenIsCached(t *testing.T) {
	f := newFake(t)
	f.states = []func(http.ResponseWriter){f.requireToken("tok1", body(200, nil, `{"time":1,"states":null}`))}
	s := f.source(t, "dummy1", "s3cret")
	for range 3 {
		if _, err := s.Fetch(context.Background(), area); err != nil {
			t.Fatal(err)
		}
	}
	if f.tokens != 1 {
		t.Fatalf("%d token requests, want 1", f.tokens)
	}
}

func TestUnauthorizedRetriesOnce(t *testing.T) {
	ok := body(200, nil, `{"time":1,"states":null}`)

	t.Run("new token works", func(t *testing.T) {
		f := newFake(t)
		// The first token is refused (as if revoked), the second accepted.
		f.states = []func(http.ResponseWriter){body(401, nil, ""), f.requireToken("tok2", ok)}
		if _, err := f.source(t, "dummy1", "s3cret").Fetch(context.Background(), area); err != nil {
			t.Fatal(err)
		}
		if f.tokens != 2 || len(f.auths) != 2 || f.auths[1] != "Bearer tok2" {
			t.Fatalf("tokens %d, requests %q", f.tokens, f.auths)
		}
	})
	t.Run("second 401 is an error", func(t *testing.T) {
		f := newFake(t, body(401, nil, "go away"))
		_, err := f.source(t, "dummy1", "s3cret").Fetch(context.Background(), area)
		if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "go away") {
			t.Fatalf("err %v", err)
		}
		if len(f.auths) != 2 || f.tokens != 2 {
			t.Fatalf("%d requests, %d tokens; want 2 and 2", len(f.auths), f.tokens)
		}
	})
	t.Run("anonymous 401 is not retried", func(t *testing.T) {
		f := newFake(t, body(401, nil, ""))
		if _, err := f.source(t, "", "").Fetch(context.Background(), area); err == nil || len(f.auths) != 1 {
			t.Fatalf("err %v, %d requests", err, len(f.auths))
		}
	})
	t.Run("bad client", func(t *testing.T) {
		f := newFake(t, ok)
		_, err := f.source(t, "dummy1", "wrong").Fetch(context.Background(), area)
		if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "body text") ||
			strings.Contains(err.Error(), "wrong") || len(f.auths) != 0 {
			t.Fatalf("err %v, %d states requests", err, len(f.auths))
		}
	})
}

func TestErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		answer    func(http.ResponseWriter)
		retry     time.Duration // > 0: want a *RateLimitError with it
		limited   bool
		mustHave  string
		mustNotBe string
	}{
		"429 with seconds":  {answer: body(429, map[string]string{"X-Rate-Limit-Retry-After-Seconds": "120"}, ""), retry: 2 * time.Minute, limited: true},
		"429 no header":     {answer: body(429, nil, ""), limited: true},
		"429 bad header":    {answer: body(429, map[string]string{"X-Rate-Limit-Retry-After-Seconds": "soon"}, ""), limited: true},
		"500 names status":  {answer: body(500, nil, "stack trace here"), mustHave: "500", mustNotBe: "stack trace"},
		"malformed json":    {answer: body(200, nil, `{"time": 1, "states": [`), mustHave: "decode"},
		"states not arrays": {answer: body(200, nil, `{"time": 1, "states": {"a": 1}}`), mustHave: "decode"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, tc.answer)
			_, err := f.source(t, "", "").Fetch(context.Background(), area)
			if err == nil {
				t.Fatal("no error")
			}
			if got := errors.Is(err, live.ErrRateLimited); got != tc.limited {
				t.Errorf("rate limited %v, want %v: %v", got, tc.limited, err)
			}
			var rl *live.RateLimitError
			if got := errors.As(err, &rl); got != (tc.retry > 0) || (got && rl.RetryAfter != tc.retry) {
				t.Errorf("RateLimitError %v (%v), want retry %v", got, rl, tc.retry)
			}
			if !strings.Contains(err.Error(), tc.mustHave) || (tc.mustNotBe != "" && strings.Contains(err.Error(), tc.mustNotBe)) {
				t.Errorf("message %q", err)
			}
		})
	}
}

func TestBodyLimit(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter) {
		io.WriteString(w, `{"time": 1, "states": [`) //nolint:errcheck // a test server
		chunk := strings.Repeat(`["aaaaaa",null,"x",1,1,1,1,1,false,1,1,1],`, 1000)
		for written := 0; written <= live.MaxResponseBody; written += len(chunk) {
			if _, err := io.WriteString(w, chunk); err != nil {
				return // the client gave up reading: that's the point
			}
		}
	})
	_, err := f.source(t, "", "").Fetch(context.Background(), area)
	if !errors.Is(err, live.ErrBodyTooLarge) {
		t.Fatalf("err %v", err)
	}
}

func TestNewNeedsBothOrNeither(t *testing.T) {
	for _, c := range [][2]string{{"dummy1", ""}, {"", "s3cret"}} {
		_, err := New(Config{ClientID: c[0], ClientSecret: c[1]})
		if err == nil || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "dummy1") {
			t.Errorf("%q: %v", c, err)
		}
	}
}

func TestCreditsPerPoll(t *testing.T) {
	var s *Source // CreditsPerPoll uses no field: a nil *Source works
	for _, tc := range []struct {
		b    live.BBox
		want int
	}{
		{live.BBox{MaxLon: 5, MaxLat: 5}, 1},   // 25
		{live.BBox{MaxLon: 5, MaxLat: 5.1}, 2}, // 25.5
		{live.BBox{MaxLon: 10, MaxLat: 10}, 2}, // 100
		{live.BBox{MaxLon: 20, MaxLat: 20}, 3}, // 400
		{live.BBox{MaxLon: 20, MaxLat: 21}, 4}, // 420
		{area, 4},
		{live.BBox{MinLon: -25, MinLat: 10, MaxLon: 65, MaxLat: 72}, 4}, // the default box, 90° × 62°
		{live.World, 4},
		{live.BBox{MinLon: 3, MinLat: 3, MaxLon: 3, MaxLat: 3}, 1}, // a point
	} {
		if got := s.CreditsPerPoll(tc.b); got != tc.want {
			t.Errorf("%v: %d, want %d", tc.b, got, tc.want)
		}
	}
}
