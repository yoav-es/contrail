package adsblol

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
)

// fake is an adsb.lol stand-in: it records each request and answers with
// the handler in answer.
type fake struct {
	srv    *httptest.Server
	mu     sync.Mutex
	paths  []string
	keys   []string
	answer func(w http.ResponseWriter, r *http.Request)
}

func newFake(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) *fake {
	f := &fake{answer: answer}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.keys = append(f.keys, r.Header.Get("x-api-key"))
		f.mu.Unlock()
		f.answer(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func reply(code int, header map[string]string, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(code)
		io.WriteString(w, body) //nolint:errcheck // a test server
	}
}

var t0 = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func (f *fake) source(key string, budget int, clk clock.Clock) *Source {
	return New(Config{BaseURL: f.srv.URL + "/", APIKey: key, DailyRequests: budget, Clock: clk})
}

var area = live.BBox{MinLon: 34, MinLat: 31, MaxLon: 35, MaxLat: 33}

// now is t0 plus 500 ms, in Unix ms.
const pointBody = `{"now": 1797508800500.0, "total": 9, "ac": [
 {"hex": "4X1ABC", "flight": "ELY001  ", "lat": 32.0, "lon": 34.8, "alt_baro": 10000, "gs": 400, "track": 90.5, "baro_rate": -1000, "seen_pos": 2.7, "seen": 0.1, "dbFlags": 0},
 {"hex": "aaaaaa", "lat": 32.0, "lon": 34.9, "alt_baro": "ground", "gs": 0, "seen": 1.2},
 {"hex": "bbbbbb", "lat": 32.1, "lon": 34.9},
 {"hex": "~2a3b4c", "lat": 32.0, "lon": 34.8, "alt_baro": 5000},
 {"hex": "cccccc", "lat": 32.0, "lastPosition": {"lat": 32.0, "lon": 34.8}},
 {"hex": "dddddd", "lat": 32.0, "lon": 36.0, "alt_baro": 3000},
 {"hex": "eeeeee", "lat": 31.5, "lon": 34.5, "dbFlags": 4},
 {"hex": "ffffff", "lat": 31.5, "lon": 34.5, "dbFlags": 8},
 {"hex": "a1b2c3", "lat": 31.5, "lon": 34.5, "dbFlags": 13}
]}`

func near(a *float64, b float64) bool { return a != nil && math.Abs(*a-b) < 1e-9 }

func TestFetchMapping(t *testing.T) {
	f := newFake(t, reply(200, nil, pointBody))
	snap, err := f.source("", 500, clock.NewFake(t0)).Fetch(context.Background(), area)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.ObservedAt.Equal(t0) {
		t.Errorf("snapshot at %v, want %v (now truncated to seconds)", snap.ObservedAt, t0)
	}
	if f.keys[0] != "" {
		t.Errorf("x-api-key %q sent without a key", f.keys[0])
	}
	// ~2a3b4c (non-ICAO), cccccc (no lon) and dddddd (outside the box) are gone.
	var got []string
	for _, s := range snap.States {
		got = append(got, s.ICAO24)
	}
	if want := []string{"4x1abc", "aaaaaa", "bbbbbb", "eeeeee", "ffffff", "a1b2c3"}; !slices.Equal(got, want) {
		t.Fatalf("states %v, want %v", got, want)
	}

	s := snap.States[0]
	if s.Callsign != "ELY001" || s.OriginCountry != "" || s.Lat != 32 || s.Lon != 34.8 || s.OnGround ||
		!near(s.BaroAltitudeM, 3048) || !near(s.VelocityMS, 205.7776) || !near(s.HeadingDeg, 90.5) ||
		!near(s.VerticalRateMS, -5.08) || s.Privacy != 0 {
		t.Errorf("full aircraft: %+v", s)
	}
	// now - seen_pos = 12:00:00.5 - 2.7 s = 11:59:57.8, truncated to 11:59:57.
	if want := t0.Add(-3 * time.Second); !s.ObservedAt.Equal(want) {
		t.Errorf("observed %v, want %v", s.ObservedAt, want)
	}
	s = snap.States[1] // "ground", and seen as the fallback
	if !s.OnGround || s.BaroAltitudeM != nil || !near(s.VelocityMS, 0) || !s.ObservedAt.Equal(t0.Add(-time.Second)) {
		t.Errorf("ground: %+v", s)
	}
	s = snap.States[2] // nothing but a position
	if s.Callsign != "" || s.BaroAltitudeM != nil || s.OnGround || s.VelocityMS != nil || s.HeadingDeg != nil ||
		s.VerticalRateMS != nil || !s.ObservedAt.Equal(t0) {
		t.Errorf("bare: %+v", s)
	}
	if snap.States[3].Privacy != live.PrivacyPIA || snap.States[4].Privacy != live.PrivacyLADD ||
		snap.States[5].Privacy != live.PrivacyPIA|live.PrivacyLADD {
		t.Errorf("privacy flags %v %v %v", snap.States[3].Privacy, snap.States[4].Privacy, snap.States[5].Privacy)
	}
	if snap.CreditsRemaining == nil || *snap.CreditsRemaining != 499 {
		t.Errorf("credits %v", snap.CreditsRemaining)
	}
}

func TestFetchRequest(t *testing.T) {
	f := newFake(t, reply(200, nil, `{"now": 1797508800000}`))
	snap, err := f.source("dummy-key", 500, clock.NewFake(t0)).Fetch(context.Background(), area)
	if err != nil || len(snap.States) != 0 {
		t.Fatalf("%+v %v", snap, err)
	}
	lat, lon, r, _ := Circle(area)
	if lat != 32 || lon != 34.5 || r != 66 {
		t.Fatalf("circle %v %v %v", lat, lon, r)
	}
	if f.paths[0] != "/v2/point/32.0000/34.5000/66" || f.keys[0] != "dummy-key" {
		t.Fatalf("path %q, key %q", f.paths[0], f.keys[0])
	}
	for _, b := range []string{`{"now": 1, "ac": null}`, `{}`} {
		f.answer = reply(200, nil, b)
		if snap, err := f.source("", 5, clock.NewFake(t0)).Fetch(context.Background(), area); err != nil || len(snap.States) != 0 {
			t.Errorf("%s: %+v %v", b, snap, err)
		}
	}
}

func TestCircle(t *testing.T) {
	for _, tc := range []struct {
		b        live.BBox
		lat, lon float64
		r        int
		capped   bool
	}{
		// Centre (32, 34.5); the far corners are about 65.3 nm away.
		{area, 32, 34.5, 66, false},
		{live.BBox{MinLon: 10, MinLat: 50, MaxLon: 10, MaxLat: 50}, 50, 10, 1, false}, // a point: at least 1
		// 1° of latitude on the mean sphere is 60.04 nm: rounded up, 61.
		{live.BBox{MinLon: 0, MinLat: -1, MaxLon: 0, MaxLat: 1}, 0, 0, 61, false},
		{live.BBox{MinLon: -25, MinLat: 10, MaxLon: 65, MaxLat: 72}, 41, 20, MaxRadiusNM, true},
		{live.World, 0, 0, MaxRadiusNM, true},
	} {
		lat, lon, r, capped := Circle(tc.b)
		if lat != tc.lat || lon != tc.lon || r != tc.r || capped != tc.capped {
			t.Errorf("%v: (%v, %v) r %d capped %v; want (%v, %v) r %d capped %v",
				tc.b, lat, lon, r, capped, tc.lat, tc.lon, tc.r, tc.capped)
		}
	}
}

func TestBudget(t *testing.T) {
	clk := clock.NewFake(t0)
	f := newFake(t, reply(500, nil, "oops"))
	s := f.source("", 3, clk)
	s.Seed(1) // one request already made today

	if _, err := s.Fetch(context.Background(), area); err == nil {
		t.Fatal("500: want an error")
	}
	f.answer = reply(200, nil, `{"now": 1797508800000}`)
	snap, err := s.Fetch(context.Background(), area)
	if err != nil || *snap.CreditsRemaining != 0 {
		t.Fatalf("credits %v, err %v (failed requests count too)", snap.CreditsRemaining, err)
	}
	_, err = s.Fetch(context.Background(), area)
	var rl *live.RateLimitError
	if !errors.As(err, &rl) || rl.RetryAfter != 12*time.Hour || len(f.paths) != 2 {
		t.Fatalf("spent budget: %v, %d requests", err, len(f.paths))
	}

	// 00:00 UTC opens a new window.
	clk.Advance(12 * time.Hour)
	snap, err = s.Fetch(context.Background(), area)
	if err != nil || *snap.CreditsRemaining != 2 {
		t.Fatalf("new day: credits %v, err %v", snap.CreditsRemaining, err)
	}
	// A seed above the budget never goes negative.
	s.Seed(10)
	if _, err := s.Fetch(context.Background(), area); !errors.Is(err, live.ErrRateLimited) {
		t.Fatalf("over-seeded: %v", err)
	}
}

func TestErrors(t *testing.T) {
	date := t0.Add(90 * time.Second).Format(http.TimeFormat)
	for name, tc := range map[string]struct {
		answer   func(http.ResponseWriter, *http.Request)
		retry    time.Duration
		limited  bool
		mustHave string
	}{
		"429 seconds":       {answer: reply(429, map[string]string{"Retry-After": "120"}, ""), retry: 2 * time.Minute, limited: true},
		"429 http date":     {answer: reply(429, map[string]string{"Retry-After": date}, ""), retry: 90 * time.Second, limited: true},
		"429 past date":     {answer: reply(429, map[string]string{"Retry-After": t0.Add(-time.Hour).Format(http.TimeFormat)}, ""), limited: true},
		"429 no header":     {answer: reply(429, nil, ""), limited: true},
		"429 junk header":   {answer: reply(429, map[string]string{"Retry-After": "later"}, ""), limited: true},
		"503 names status":  {answer: reply(503, nil, "secret stack"), mustHave: "503"},
		"malformed json":    {answer: reply(200, nil, `{"ac": [`), mustHave: "decode"},
		"wrong field types": {answer: reply(200, nil, `{"ac": [{"hex": 5}]}`), mustHave: "decode"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, tc.answer)
			_, err := f.source("", 10, clock.NewFake(t0)).Fetch(context.Background(), area)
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
			if !strings.Contains(err.Error(), tc.mustHave) || strings.Contains(err.Error(), "secret stack") {
				t.Errorf("message %q", err)
			}
		})
	}
}

func TestListClient(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/pia":
			io.WriteString(w, `{"now": 1, "ac": [{"hex": "ADF7C8"}, {"hex": "~123456"}, {"hex": "a00001", "lat": 1, "lon": 2}]}`) //nolint:errcheck // a test server
		case "/v2/ladd":
			io.WriteString(w, `{"now": 1, "ac": null}`) //nolint:errcheck // a test server
		default:
			w.WriteHeader(404)
		}
	})
	c := ListClient{BaseURL: f.srv.URL, APIKey: "dummy-key"}
	pia, err := c.Fetch(context.Background(), "pia")
	if err != nil || !slices.Equal(pia, []string{"adf7c8", "a00001"}) {
		t.Fatalf("pia %v %v", pia, err)
	}
	ladd, err := c.Fetch(context.Background(), "ladd")
	if err != nil || len(ladd) != 0 {
		t.Fatalf("ladd %v %v", ladd, err)
	}
	if _, err := c.Fetch(context.Background(), "other"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("404: %v", err)
	}
	if f.keys[0] != "dummy-key" {
		t.Fatalf("key %q", f.keys[0])
	}
}
