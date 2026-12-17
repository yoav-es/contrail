// Package adsblol is the adsb.lol position source
// (docs/specs/live-sources.md §3) and the client for its PIA and LADD
// privacy lists (§5). adsb.lol has no bounding-box endpoint, so the source
// asks for the circle around the box and keeps what falls inside it.
package adsblol

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
)

// MaxRadiusNM is the largest circle adsb.lol serves, in nautical miles.
const MaxRadiusNM = 250

// metresPerNM is one nautical mile.
const metresPerNM = 1852

// Unit conversions to the State units (spec §3).
const (
	feetToM     = 0.3048
	knotsToMS   = 0.514444
	ftPerMinToM = 0.00508
)

// dbFlags bits (readsb's aircraft database flags).
const (
	flagPIA  = 4
	flagLADD = 8
)

// Config configures a Source.
type Config struct {
	BaseURL       string // LIVE_ADSBLOL_URL, e.g. https://api.adsb.lol
	APIKey        string // ADSBLOL_API_KEY; "" sends no x-api-key header
	DailyRequests int    // LIVE_ADSBLOL_DAILY_REQUESTS
	HTTPClient    *http.Client
	Clock         clock.Clock // default clock.Real
}

// Source is the adsb.lol source. It is safe for concurrent use.
type Source struct {
	base, key string
	client    *http.Client
	clock     clock.Clock
	budget    budget
}

// New returns a Source with an unused budget; see Seed.
func New(cfg Config) *Source {
	s := &Source{
		base:   strings.TrimRight(cfg.BaseURL, "/"),
		key:    cfg.APIKey,
		client: cfg.HTTPClient,
		clock:  cfg.Clock,
		budget: budget{limit: cfg.DailyRequests},
	}
	if s.client == nil {
		s.client = &http.Client{}
	}
	if s.clock == nil {
		s.clock = clock.Real{}
	}
	return s
}

// Name is "adsblol".
func (s *Source) Name() string { return live.SourceADSBLol }

// CreditsPerPoll is 1: one poll is one request, whatever the area.
func (s *Source) CreditsPerPoll(live.BBox) int { return 1 }

// Seed tells the source how many requests were already made today (UTC),
// so a restart doesn't forget them. cmd/poller counts today's poll_runs.
func (s *Source) Seed(used int) { s.budget.seed(s.clock.Now(), used) }

// Circle is the circle adsb.lol is asked for: centred on b, through its
// farthest corner, in whole nautical miles rounded up (at least 1), capped
// at MaxRadiusNM. capped reports whether the cap cut it.
func Circle(b live.BBox) (lat, lon float64, radiusNM int, capped bool) {
	lat, lon = (b.MinLat+b.MaxLat)/2, (b.MinLon+b.MaxLon)/2
	var far float64
	for _, c := range [][2]float64{{b.MinLat, b.MinLon}, {b.MinLat, b.MaxLon}, {b.MaxLat, b.MinLon}, {b.MaxLat, b.MaxLon}} {
		far = math.Max(far, live.Distance(lat, lon, c[0], c[1]))
	}
	r := max(1, int(math.Ceil(far/metresPerNM)))
	if r > MaxRadiusNM {
		return lat, lon, MaxRadiusNM, true
	}
	return lat, lon, r, false
}

// Fetch returns the aircraft inside area. Every request counts against
// the daily budget; once it is spent, Fetch refuses without a request
// until the next 00:00 UTC.
func (s *Source) Fetch(ctx context.Context, area live.BBox) (live.Snapshot, error) {
	now := s.clock.Now()
	remaining, ok := s.budget.take(now)
	if !ok {
		return live.Snapshot{}, fmt.Errorf("adsblol: daily request budget spent: %w",
			&live.RateLimitError{RetryAfter: nextUTCDay(now).Sub(now)})
	}
	lat, lon, r, _ := Circle(area)
	path := "/v2/point/" + strconv.FormatFloat(lat, 'f', 4, 64) + "/" + strconv.FormatFloat(lon, 'f', 4, 64) + "/" + strconv.Itoa(r)
	b, err := s.get(ctx, path)
	if err != nil {
		return live.Snapshot{}, err
	}
	resp, err := decode(b)
	if err != nil {
		return live.Snapshot{}, err
	}
	snap := resp.snapshot(now)
	in := snap.States[:0] // filter in place: the kept states reuse the array
	for _, st := range snap.States {
		if area.Contains(st.Lat, st.Lon) {
			in = append(in, st)
		}
	}
	snap.States = in
	snap.CreditsRemaining = &remaining
	return snap, nil
}

// get sends one GET and returns the body of a 2xx answer.
func (s *Source) get(ctx context.Context, path string) ([]byte, error) {
	return get(ctx, s.client, s.base+path, s.key, s.clock)
}

func get(ctx context.Context, client *http.Client, url, key string, clk clock.Clock) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("adsblol: %w", err)
	}
	if key != "" {
		req.Header.Set("x-api-key", key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("adsblol: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) // lets the connection be reused
		_ = resp.Body.Close()
	}()
	switch c := resp.StatusCode; {
	case c == http.StatusTooManyRequests:
		if d, ok := retryAfter(resp.Header.Get("Retry-After"), clk.Now()); ok {
			return nil, fmt.Errorf("adsblol: %w", &live.RateLimitError{RetryAfter: d})
		}
		return nil, fmt.Errorf("adsblol: HTTP 429: %w", live.ErrRateLimited)
	case c < 200 || c > 299:
		return nil, fmt.Errorf("adsblol: HTTP %d", c) // the status, never the body
	}
	b, err := live.ReadBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("adsblol: %w", err)
	}
	return b, nil
}

// retryAfter reads a Retry-After header: delay-seconds or an HTTP date
// (RFC 9110 §10.2.3). ok is false when absent, invalid or not in the
// future.
func retryAfter(h string, now time.Time) (time.Duration, bool) {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(h); err == nil {
		return time.Duration(n) * time.Second, n > 0
	}
	t, err := http.ParseTime(h) // the three date formats HTTP allows
	if err != nil {
		return 0, false
	}
	d := t.Sub(now).Round(time.Second)
	return d, d > 0
}

// nextUTCDay is the next 00:00 UTC after now.
func nextUTCDay(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
}

// budget counts requests in fixed 24 h windows aligned to the Unix epoch,
// which start at 00:00 UTC. A sync.Mutex guards the counter: Fetch may run
// while Seed is called, and Go maps and counters are not safe for
// concurrent use on their own.
type budget struct {
	mu    sync.Mutex
	limit int
	day   int64 // Unix days of the current window
	used  int
}

func unixDay(t time.Time) int64 { return t.Unix() / 86400 }

// roll starts a new window when the day has changed. mu must be held.
func (b *budget) roll(now time.Time) {
	if d := unixDay(now); d != b.day {
		b.day, b.used = d, 0
	}
}

// take counts one request. It returns what is left after it, or ok false
// (and counts nothing) when the budget is spent.
func (b *budget) take(now time.Time) (remaining int, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll(now)
	if b.used >= b.limit {
		return 0, false
	}
	b.used++
	return b.limit - b.used, true
}

func (b *budget) seed(now time.Time, used int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll(now)
	b.used = max(0, used)
}

// response is the body of /v2/point, /v2/pia and /v2/ladd.
type response struct {
	AC  []aircraft `json:"ac"`  // missing or null: no aircraft
	Now float64    `json:"now"` // Unix milliseconds
}

type aircraft struct {
	Hex      string          `json:"hex"`
	Flight   string          `json:"flight"`
	Lat      *float64        `json:"lat"`
	Lon      *float64        `json:"lon"`
	AltBaro  json.RawMessage `json:"alt_baro"` // a number in feet, or "ground"
	GS       *float64        `json:"gs"`
	Track    *float64        `json:"track"`
	BaroRate *float64        `json:"baro_rate"`
	SeenPos  *float64        `json:"seen_pos"`
	Seen     *float64        `json:"seen"`
	DBFlags  int             `json:"dbFlags"`
}

func decode(b []byte) (response, error) {
	var r response
	if err := json.Unmarshal(b, &r); err != nil {
		return response{}, fmt.Errorf("adsblol: decode aircraft: %w", err)
	}
	return r, nil
}

// icao returns the lowercased address, and false for a non-ICAO one
// (adsb.lol marks those with a leading ~).
func (a aircraft) icao() (string, bool) {
	h := strings.ToLower(strings.TrimSpace(a.Hex))
	return h, h != "" && !strings.HasPrefix(h, "~")
}

// snapshot maps the response (spec §3 table). fallback is the time used
// when the body has no "now".
func (r response) snapshot(fallback time.Time) live.Snapshot {
	now := time.UnixMilli(int64(r.Now)).UTC()
	if r.Now <= 0 {
		now = fallback.UTC()
	}
	snap := live.Snapshot{ObservedAt: now.Truncate(time.Second), States: make([]live.State, 0, len(r.AC))}
	for _, a := range r.AC {
		hex, ok := a.icao()
		if !ok || a.Lat == nil || a.Lon == nil {
			continue
		}
		st := live.State{
			ICAO24:         hex,
			Callsign:       strings.TrimSpace(a.Flight),
			Lat:            *a.Lat,
			Lon:            *a.Lon,
			VelocityMS:     times(a.GS, knotsToMS),
			HeadingDeg:     a.Track,
			VerticalRateMS: times(a.BaroRate, ftPerMinToM),
			ObservedAt:     now.Truncate(time.Second),
		}
		var alt any // a JSON number decodes to float64, a string to string
		if len(a.AltBaro) > 0 && json.Unmarshal(a.AltBaro, &alt) == nil {
			// A type switch picks a branch by the dynamic type of an
			// interface value, binding v with that type in the branch.
			switch v := alt.(type) {
			case float64:
				st.BaroAltitudeM = times(&v, feetToM)
			case string:
				st.OnGround = v == "ground"
			}
		}
		seen := a.SeenPos
		if seen == nil {
			seen = a.Seen
		}
		if seen != nil {
			st.ObservedAt = now.Add(-time.Duration(*seen * float64(time.Second))).Truncate(time.Second)
		}
		if a.DBFlags&flagPIA != 0 {
			st.Privacy |= live.PrivacyPIA
		}
		if a.DBFlags&flagLADD != 0 {
			st.Privacy |= live.PrivacyLADD
		}
		snap.States = append(snap.States, st)
	}
	return snap
}

func times(p *float64, k float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p * k
	return &v
}

// ListClient fetches adsb.lol's privacy lists (spec §5). Its requests are
// not counted against the source's budget.
type ListClient struct {
	BaseURL    string // LIVE_ADSBLOL_URL
	APIKey     string // ADSBLOL_API_KEY, optional
	HTTPClient *http.Client
	Clock      clock.Clock // default clock.Real
}

// Fetch returns the addresses on list "pia" or "ladd": the hex of every
// entry, lowercased, without non-ICAO (~) entries.
func (c ListClient) Fetch(ctx context.Context, list string) ([]string, error) {
	client, clk := c.HTTPClient, c.Clock
	if client == nil {
		client = &http.Client{}
	}
	if clk == nil {
		clk = clock.Real{}
	}
	b, err := get(ctx, client, strings.TrimRight(c.BaseURL, "/")+"/v2/"+list, c.APIKey, clk)
	if err != nil {
		return nil, err
	}
	r, err := decode(b)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(r.AC))
	for _, a := range r.AC {
		if h, ok := a.icao(); ok {
			out = append(out, h)
		}
	}
	return out, nil
}
