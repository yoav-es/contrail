// Package opensky is the OpenSky Network position source
// (docs/specs/live-sources.md §2): GET /states/all for the bounding box,
// authenticated with an OAuth2 client, or anonymous.
package opensky

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	"github.com/yoav-es/contrail/backend/internal/live"
)

// Config configures a Source. With ClientID and ClientSecret both empty the
// source is anonymous; exactly one of them set is an error.
type Config struct {
	BaseURL  string // LIVE_OPENSKY_URL, e.g. https://opensky-network.org/api
	TokenURL string // LIVE_OPENSKY_TOKEN_URL

	ClientID, ClientSecret string

	// HTTPClient makes the API requests; TokenHTTPClient the token
	// requests (kept apart so only API requests are counted as upstream
	// requests). nil means a plain client with Go's defaults. Deadlines
	// come from the context Fetch gets, so they need no Timeout.
	HTTPClient      *http.Client
	TokenHTTPClient *http.Client
}

// Source is the OpenSky source. It is safe for concurrent use.
type Source struct {
	base        string
	client      *http.Client
	tokenClient *http.Client
	cc          *clientcredentials.Config // nil when anonymous

	mu  sync.Mutex
	tok *oauth2.Token // cached access token; nil until the first fetch
}

// New returns a Source. It makes no request: the first token is fetched
// by the first Fetch.
func New(cfg Config) (*Source, error) {
	if (cfg.ClientID == "") != (cfg.ClientSecret == "") {
		// The message names the variables, never their values.
		return nil, errors.New("OPENSKY_CLIENT_ID and OPENSKY_CLIENT_SECRET: set both, or neither for anonymous access")
	}
	s := &Source{base: strings.TrimRight(cfg.BaseURL, "/"), client: cfg.HTTPClient, tokenClient: cfg.TokenHTTPClient}
	if s.client == nil {
		s.client = &http.Client{}
	}
	if s.tokenClient == nil {
		s.tokenClient = &http.Client{}
	}
	if cfg.ClientID != "" {
		s.cc = &clientcredentials.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			TokenURL:     cfg.TokenURL,
			// OpenSky's token endpoint reads the client from the form body.
			// Saying so saves the library a failed first try with Basic auth.
			AuthStyle: oauth2.AuthStyleInParams,
		}
	}
	return s, nil
}

// Name is "opensky".
func (s *Source) Name() string { return live.SourceOpenSky }

// Anonymous reports whether the source sends no credentials (400 credits a
// day instead of 4,000).
func (s *Source) Anonymous() bool { return s.cc == nil }

// CreditsPerPoll is what one /states/all request costs for area, by its
// size in square degrees (spec §2). It makes *Source a live.Coster.
func (s *Source) CreditsPerPoll(area live.BBox) int {
	a := (area.MaxLat - area.MinLat) * (area.MaxLon - area.MinLon)
	switch {
	case a <= 25:
		return 1
	case a <= 100:
		return 2
	case a <= 400:
		return 3
	default:
		return 4
	}
}

// Fetch returns the state vectors inside area.
func (s *Source) Fetch(ctx context.Context, area live.BBox) (live.Snapshot, error) {
	resp, err := s.get(ctx, area)
	if err != nil {
		return live.Snapshot{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized && s.cc != nil {
		// The token may have been revoked or the server restarted: drop
		// it, get a new one, and try once more. A second 401 is an error.
		drain(resp)
		s.dropToken()
		if resp, err = s.get(ctx, area); err != nil {
			return live.Snapshot{}, err
		}
	}
	defer drain(resp)

	switch c := resp.StatusCode; {
	case c == http.StatusTooManyRequests:
		return live.Snapshot{}, rateLimited(resp.Header)
	case c < 200 || c > 299:
		return live.Snapshot{}, fmt.Errorf("opensky: HTTP %d", c) // the status, never the body
	}
	b, err := live.ReadBody(resp.Body)
	if err != nil {
		return live.Snapshot{}, fmt.Errorf("opensky: %w", err)
	}
	snap, err := decode(b)
	if err != nil {
		return live.Snapshot{}, err
	}
	// The server already filters by the box; checking again keeps the
	// PositionSource contract (inside area, boundaries inclusive) even
	// if it rounds differently.
	in := snap.States[:0] // filter in place: the kept states reuse the array
	for _, st := range snap.States {
		if area.Contains(st.Lat, st.Lon) {
			in = append(in, st)
		}
	}
	snap.States = in
	snap.CreditsRemaining = credits(resp.Header)
	return snap, nil
}

// get sends one GET /states/all, with the bearer token unless anonymous.
func (s *Source) get(ctx context.Context, area live.BBox) (*http.Response, error) {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	url := s.base + "/states/all?lamin=" + f(area.MinLat) + "&lomin=" + f(area.MinLon) +
		"&lamax=" + f(area.MaxLat) + "&lomax=" + f(area.MaxLon)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("opensky: %w", err)
	}
	if s.cc != nil {
		tok, err := s.token(ctx)
		if err != nil {
			return nil, err
		}
		tok.SetAuthHeader(req)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("opensky: %w", err)
	}
	return resp, nil
}

// token returns the cached token, or fetches a new one when there is none
// or it is about to expire. Token.Valid is false from 10 s before the
// expiry, so a token is renewed before the server would refuse it.
//
// The library's own TokenSource caches too, but it keeps the context it
// was created with for every later renewal; fetching here with the poll's
// context means a hanging token endpoint is cut off by the fetch timeout.
func (s *Source) token(ctx context.Context) (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tok.Valid() { // Valid is nil-safe: a method on a nil pointer can run
		return s.tok, nil
	}
	// The library makes its request with the client stored in the
	// context under the key oauth2.HTTPClient.
	tok, err := s.cc.Token(context.WithValue(ctx, oauth2.HTTPClient, s.tokenClient))
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.Response != nil {
			// RetrieveError's message carries the response body: keep
			// only the status and the OAuth2 error code.
			if re.ErrorCode != "" {
				return nil, fmt.Errorf("opensky token: HTTP %d (%s)", re.Response.StatusCode, re.ErrorCode)
			}
			return nil, fmt.Errorf("opensky token: HTTP %d", re.Response.StatusCode)
		}
		return nil, fmt.Errorf("opensky token: %w", err)
	}
	s.tok = tok
	return tok, nil
}

func (s *Source) dropToken() {
	s.mu.Lock()
	s.tok = nil
	s.mu.Unlock()
}

// drain reads what is left of a body and closes it, so the connection can
// be reused (an unread body forces a new TCP and TLS handshake).
func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
}

// rateLimited turns a 429 into a *live.RateLimitError when OpenSky says
// how long to wait, else into a wrapped live.ErrRateLimited.
func rateLimited(h http.Header) error {
	if n, err := strconv.Atoi(strings.TrimSpace(h.Get("X-Rate-Limit-Retry-After-Seconds"))); err == nil && n > 0 {
		return fmt.Errorf("opensky: %w", &live.RateLimitError{RetryAfter: time.Duration(n) * time.Second})
	}
	return fmt.Errorf("opensky: HTTP 429: %w", live.ErrRateLimited)
}

// credits reads X-Rate-Limit-Remaining; nil when absent or not a number.
func credits(h http.Header) *int {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("X-Rate-Limit-Remaining")))
	if err != nil {
		return nil
	}
	return &n
}

// response is the /states/all body. Each state is a JSON array of mixed
// types, so it stays as raw JSON values until vector reads it by index.
type response struct {
	Time   int64               `json:"time"`
	States [][]json.RawMessage `json:"states"` // null means no aircraft
}

func decode(b []byte) (live.Snapshot, error) {
	var r response
	if err := json.Unmarshal(b, &r); err != nil {
		return live.Snapshot{}, fmt.Errorf("opensky: decode states: %w", err)
	}
	at := time.Unix(r.Time, 0).UTC()
	if r.Time <= 0 { // no time in the body: now is the best guess
		at = time.Now().UTC().Truncate(time.Second)
	}
	snap := live.Snapshot{ObservedAt: at, States: make([]live.State, 0, len(r.States))}
	for _, raw := range r.States {
		if st, ok := vector(raw).state(); ok {
			snap.States = append(snap.States, st)
		}
	}
	return snap, nil
}

// vector is one state vector. Its accessors read by index: an index past
// the end, a JSON null and a value of the wrong type all count as null.
type vector []json.RawMessage

func (v vector) str(i int) (string, bool) {
	var s *string
	if i >= len(v) || json.Unmarshal(v[i], &s) != nil || s == nil {
		return "", false
	}
	return *s, true
}

// num decodes into a *float64, which json leaves nil for null.
func (v vector) num(i int) *float64 {
	var f *float64
	if i >= len(v) || json.Unmarshal(v[i], &f) != nil {
		return nil
	}
	return f
}

func (v vector) boolean(i int) bool {
	var b bool
	if i < len(v) {
		_ = json.Unmarshal(v[i], &b) // null or a non-bool leaves false
	}
	return b
}

// state maps the vector (spec §2 table); ok is false without a position.
func (v vector) state() (live.State, bool) {
	lon, lat := v.num(5), v.num(6)
	if lon == nil || lat == nil {
		return live.State{}, false
	}
	icao, _ := v.str(0)
	callsign, _ := v.str(1)
	country, _ := v.str(2)
	st := live.State{
		ICAO24:         strings.ToLower(strings.TrimSpace(icao)),
		Callsign:       strings.TrimSpace(callsign),
		OriginCountry:  country,
		Lat:            *lat,
		Lon:            *lon,
		BaroAltitudeM:  v.num(7),
		OnGround:       v.boolean(8),
		VelocityMS:     v.num(9),
		HeadingDeg:     v.num(10),
		VerticalRateMS: v.num(11),
	}
	at := v.num(3) // time_position, else last_contact
	if at == nil {
		at = v.num(4)
	}
	if at != nil {
		st.ObservedAt = time.Unix(int64(*at), 0).UTC()
	}
	return st, true
}
