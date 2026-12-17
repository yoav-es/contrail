package e2e

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// M6 end-to-end tests (docs/specs/live-sources.md): the real poller binary
// with LIVE_SOURCE=opensky and adsblol, pointed at the fake providers in
// fakeproviders_test.go, checked through the database, the metrics and the
// API.

// providerEnv points every provider URL at a fake, or at deadURL when the
// test does not use that provider, so nothing reaches a real service.
func providerEnv(sky *fakeOpenSky, ad *fakeADSBLol) []string {
	osAPI, osToken, adURL := deadURL, deadURL, deadURL
	if sky != nil {
		osAPI, osToken = sky.apiURL(), sky.tokenURL()
	}
	if ad != nil {
		adURL = ad.url()
	}
	return []string{
		"LIVE_OPENSKY_URL=" + osAPI,
		"LIVE_OPENSKY_TOKEN_URL=" + osToken,
		"LIVE_ADSBLOL_URL=" + adURL,
	}
}

// acRow is one row of aircraft.
type acRow struct {
	callsign, country *string
	lat, lon          float64
	alt, vel, hdg, vr *float64
	onGround          bool
	lastSeen          time.Time
}

// loadAircraft reads the aircraft rows of one source, by icao24.
func loadAircraft(t *testing.T, pool *pgxpool.Pool, source string) map[string]acRow {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT icao24, callsign, origin_country, ST_Y(location::geometry), ST_X(location::geometry),
		       baro_altitude_m::float8, velocity_ms::float8, heading_deg::float8, vertical_rate_ms::float8,
		       on_ground, last_seen
		FROM aircraft WHERE source = $1`, source)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]acRow{}
	for rows.Next() {
		var icao string
		var r acRow
		if err := rows.Scan(&icao, &r.callsign, &r.country, &r.lat, &r.lon, &r.alt, &r.vel, &r.hdg, &r.vr, &r.onGround, &r.lastSeen); err != nil {
			t.Fatal(err)
		}
		out[icao] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// pollRun is one row of poll_runs.
type pollRun struct {
	id       int64
	source   string
	started  time.Time
	status   string
	count    int64
	credits  *int64
	errorMsg *string
}

// loadPollRuns reads the poll_runs rows with id > after, in id order.
func loadPollRuns(t *testing.T, pool *pgxpool.Pool, after int64) []pollRun {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT id, source, started_at, status, aircraft_count, credits_remaining, error
		FROM poll_runs WHERE id > $1 ORDER BY id`, after)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []pollRun
	for rows.Next() {
		var r pollRun
		if err := rows.Scan(&r.id, &r.source, &r.started, &r.status, &r.count, &r.credits, &r.errorMsg); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func maxPollRunID(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	return countRows(t, pool, "SELECT coalesce(max(id), 0) FROM poll_runs")
}

// waitPollRuns waits until at least n poll_runs rows with id > after match
// status ("" = any) and returns all rows with id > after.
func waitPollRuns(t *testing.T, pool *pgxpool.Pool, after int64, status string, n int, timeout time.Duration) []pollRun {
	t.Helper()
	var runs []pollRun
	pollUntil(t, timeout, fmt.Sprintf("%d poll_runs rows with status %q", n, status), func() bool {
		runs = loadPollRuns(t, pool, after)
		c := 0
		for _, r := range runs {
			if status == "" || r.status == status {
				c++
			}
		}
		return c >= n
	}, func() string { return fmt.Sprintf("rows: %+v", runs) })
	return runs
}

// same compares stored coordinates (float8 through PostGIS) with a fixture value.
func same(got, want float64) bool { return math.Abs(got-want) < 1e-9 }

// near reports whether p is non-nil and within tol of want.
func near(p *float64, want, tol float64) bool { return p != nil && math.Abs(*p-want) <= tol }

func fptr(p *float64) string {
	if p == nil {
		return "null"
	}
	return strconv.FormatFloat(*p, 'g', -1, 64)
}

// emptyOrNull is true for a NULL or "" text column (the poller may store an
// unknown callsign or country either way; the API shows both as null).
func emptyOrNull(p *string) bool { return p == nil || *p == "" }

// metricsText GETs the raw /metrics page.
func metricsText(t *testing.T, addr string) string {
	t.Helper()
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// creditsFor is the OpenSky credit table (spec §2).
func creditsFor(b bbox) int {
	area := (b.maxLat - b.minLat) * (b.maxLon - b.minLon)
	switch {
	case area <= 25:
		return 1
	case area <= 100:
		return 2
	case area <= 400:
		return 3
	default:
		return 4
	}
}

// untilUTCMidnight is the time left until the next 00:00 UTC.
func untilUTCMidnight(now time.Time) time.Duration {
	now = now.UTC()
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	return next.Sub(now)
}

// checkSecretsAbsent fails if any secret appears in text.
func checkSecretsAbsent(t *testing.T, what, text string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(text, s) {
			t.Errorf("%s contains the secret %q (spec §7: secrets are never logged)", what, s)
		}
	}
}

// checkAbsent fails if any of the addresses has a positions or aircraft row.
func checkAbsent(t *testing.T, pool *pgxpool.Pool, why string, icaos ...string) {
	t.Helper()
	for _, icao := range icaos {
		for _, table := range []string{"positions", "aircraft"} {
			n := countRows(t, pool, "SELECT count(*) FROM "+table+" WHERE icao24 = $1 OR icao24 LIKE '%' || $1 || '%'", icao)
			if n != 0 {
				t.Errorf("%s: %d %s rows for %s; it must never be stored", why, n, table, icao)
			}
		}
	}
}

// TestLiveOpenSky runs the poller with LIVE_SOURCE=opensky against the fake
// OpenSky and the fake privacy lists (spec §2, §4, §5, §7, §8).
func TestLiveOpenSky(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ctx := context.Background()

	wantQuery := url.Values{
		"lamin": {ftoa(osBox.minLat)}, "lomin": {ftoa(osBox.minLon)},
		"lamax": {ftoa(osBox.maxLat)}, "lomax": {ftoa(osBox.maxLon)},
	}
	// 400 credits left at 3 a poll: pacing waits ttr / 133 s after a poll,
	// so (outside the last minutes of the UTC day) each scenario sees one
	// poll and its counters are stable.
	const remaining = 400
	pacedDelay := func() float64 {
		return math.Max(1, untilUTCMidnight(time.Now()).Seconds()/(float64(remaining)/float64(creditsFor(osBox))))
	}
	baseEnv := func(sky *fakeOpenSky, ad *fakeADSBLol, extra ...string) []string {
		env := append(providerEnv(sky, ad),
			"LIVE_SOURCE=opensky",
			"LIVE_BBOX="+osBox.String(),
			"LIVE_RECORD_DIR="+t.TempDir(),
			"OPENSKY_CLIENT_ID="+dummyClientID,
			"OPENSKY_CLIENT_SECRET="+dummyClientSecret,
		)
		return append(env, extra...)
	}

	t.Run("authenticated_mapping_privacy_metrics", func(t *testing.T) {
		sky := newFakeOpenSky(t)
		sky.wantQuery, sky.states, sky.remaining = wantQuery, openSkyStates, strconv.Itoa(remaining)
		lists := newFakeADSBLol(t)
		lists.pia, lists.ladd = fakePIAList(), fakeLADDList()
		optout := writeOptOut(t, "# owners who asked not to be shown\n\n"+strings.ToUpper(osOptOut)+"   # dummy1 request\n")

		before := maxPollRunID(t, pool)
		p := startPoller(t, dsn, baseEnv(sky, lists, "LOG_LEVEL=debug", "LIVE_OPTOUT_FILE="+optout)...)
		runs := waitPollRuns(t, pool, before, "ok", 1, 45*time.Second)
		first := runs[0]

		t.Run("poll_runs", func(t *testing.T) {
			for _, r := range runs {
				if r.source != "opensky" || r.status != "ok" {
					t.Errorf("poll_runs %d: source %q status %q, want opensky/ok", r.id, r.source, r.status)
				}
				if r.credits == nil || *r.credits != remaining {
					t.Errorf("poll_runs %d: credits_remaining %v, want %d (X-Rate-Limit-Remaining)", r.id, r.credits, remaining)
				}
			}
			// The stored count is 2; a pre-filter count would be larger
			// (the spec does not say which aircraft_count holds).
			if first.count < 2 {
				t.Errorf("poll_runs %d: aircraft_count %d, want >= 2", first.id, first.count)
			}
		})

		t.Run("positions_mapping", func(t *testing.T) {
			_, reqs, _ := sky.snapshot()
			sent := map[int64]bool{}
			for _, r := range reqs {
				if r.time != 0 {
					sent[r.time] = true
				}
			}
			rows := loadPositions(t, pool, "source = 'opensky' AND poll_run_id = $1", first.id)
			got := map[string]posRow{}
			for _, r := range rows {
				got[r.icao24] = r
			}
			if keys := sortedKeys(got); !equalStrings(keys, []string{osFull, osShort}) {
				t.Fatalf("poll %d stored %v, want exactly [%s %s] (nulls skipped, privacy dropped, invalid dropped)", first.id, keys, osFull, osShort)
			}
			a := got[osFull]
			if !same(a.lat, 50.25) || !same(a.lon, 10.5) || !near(a.alt, 10000.5, 0.01) || !near(a.vel, 230.25, 0.01) ||
				!near(a.hdg, 90.5, 0.01) || !near(a.vr, -1.5, 0.01) || a.onGround || str(a.callsign) != osCallsign {
				t.Errorf("%s mapped to %s; want lat 50.25 lon 10.5 alt 10000.5 vel 230.25 hdg 90.5 vr -1.5 airborne callsign %s", osFull, a, osCallsign)
			}
			if !sent[a.observedAt.Unix()+3] {
				t.Errorf("%s observed_at %v: want time_position (the fake's time - 3 s)", osFull, a.observedAt)
			}
			b := got[osShort]
			if !same(b.lat, 51) || !same(b.lon, 11) || b.alt != nil || b.vel != nil || b.hdg != nil || b.vr != nil || !b.onGround || !emptyOrNull(b.callsign) {
				t.Errorf("%s mapped to %s; want lat 51 lon 11, null altitude/velocity/heading/vertical rate, on ground, no callsign", osShort, b)
			}
			if !sent[b.observedAt.Unix()+1] {
				t.Errorf("%s observed_at %v: time_position is null, want last_contact (the fake's time - 1 s)", osShort, b.observedAt)
			}
		})

		t.Run("aircraft_rows", func(t *testing.T) {
			ac := loadAircraft(t, pool, "opensky")
			if keys := sortedKeys(ac); !equalStrings(keys, []string{osFull, osShort}) {
				t.Fatalf("aircraft rows for opensky: %v, want [%s %s]", keys, osFull, osShort)
			}
			for icao, r := range ac {
				if str(r.country) != osCountry {
					t.Errorf("aircraft %s: origin_country %s, want %s", icao, str(r.country), osCountry)
				}
			}
			if a := ac[osFull]; str(a.callsign) != osCallsign || !near(a.alt, 10000.5, 0.01) {
				t.Errorf("aircraft %s: callsign %s alt %s", osFull, str(a.callsign), fptr(a.alt))
			}
		})

		t.Run("privacy_never_stored", func(t *testing.T) {
			checkAbsent(t, pool, "opensky", osPIA, osLADD, osBoth, osOptOut, osNoLon, osNoLat, osInvalid)
		})

		t.Run("requests", func(t *testing.T) {
			sky.checkNoProblems(t)
			lists.checkNoProblems(t)
			tokens, reqs, _ := sky.snapshot()
			if len(tokens) == 0 {
				t.Fatal("the token endpoint received no request")
			}
			for _, tr := range tokens {
				if tr.method != http.MethodPost || tr.grantType != "client_credentials" || tr.clientID != dummyClientID || tr.secret != dummyClientSecret {
					t.Errorf("token request %+v: want POST grant_type=client_credentials with the configured client", tr)
				}
			}
			// The token is cached (30 min): one poll, one token.
			if len(tokens) > 2 {
				t.Errorf("%d token requests for %d polls; the token must be cached", len(tokens), len(runs))
			}
			for i, r := range reqs {
				if !regexp.MustCompile(`^Bearer tok-\d+$`).MatchString(r.auth) {
					t.Errorf("states request %d: Authorization %q, want the bearer token from the token endpoint", i, r.auth)
				}
			}
			_, ls, _ := lists.snapshot()
			seen := map[string]bool{}
			for _, l := range ls {
				seen[l.list] = true
				if l.hasAPIKey {
					t.Errorf("list request %s sent x-api-key %q; ADSBLOL_API_KEY is not set", l.list, l.apiKey)
				}
			}
			if !seen["pia"] || !seen["ladd"] {
				t.Fatalf("privacy lists fetched: %v; want both /v2/pia and /v2/ladd for opensky (spec §5)", sortedKeys(seen))
			}
			if len(reqs) > 0 {
				firstList := map[string]time.Time{}
				for _, l := range ls {
					if _, ok := firstList[l.list]; !ok {
						firstList[l.list] = l.at
					}
				}
				for name, at := range firstList {
					if at.After(reqs[0].at) {
						t.Errorf("the %s list was first fetched after the first poll; the first load happens before it (spec §5)", name)
					}
				}
			}
		})

		t.Run("metrics", func(t *testing.T) {
			var s []sample
			pollUntil(t, 15*time.Second, "polls_total{source=opensky,status=ok}", func() bool {
				s = scrape(t, p.metricsAddr)
				v, ok := metric(s, "contrail_poller_polls_total", map[string]string{"source": "opensky", "status": "ok"})
				return ok && v >= 1
			}, func() string { return dumpSeries(s, "contrail_poller_polls_total") })

			if v, ok := metric(s, "contrail_poller_credits_remaining", map[string]string{"source": "opensky"}); !ok || v != remaining {
				t.Errorf("credits_remaining{source=opensky} = %v (present %v), want %d", v, ok, remaining)
			}
			if v, ok := metric(s, "contrail_poller_upstream_requests_total", map[string]string{"source": "opensky", "code": "200"}); !ok || v < 1 {
				t.Errorf("upstream_requests_total{source=opensky,code=200} = %v (present %v), want >= 1\n%s", v, ok, dumpSeries(s, "contrail_poller_upstream_requests_total"))
			}
			if v, ok := metric(s, "contrail_poller_upstream_requests_total", map[string]string{"source": "adsblol_lists", "code": "200"}); !ok || v < 2 {
				t.Errorf("upstream_requests_total{source=adsblol_lists,code=200} = %v (present %v), want >= 2 (pia and ladd)", v, ok)
			}
			for _, st := range find(s, "contrail_poller_upstream_requests_total", nil) {
				if c := st.labels["code"]; c != "error" && !regexp.MustCompile(`^\d{3}$`).MatchString(c) {
					t.Errorf("upstream_requests_total%v: code must be a status or \"error\"", st.labels)
				}
			}
			for list, want := range map[string]float64{"pia": 2, "ladd": 2} {
				if v, ok := metric(s, "contrail_poller_privacy_list_size", map[string]string{"list": list}); !ok || v != want {
					t.Errorf("privacy_list_size{list=%s} = %v (present %v), want %v (\"~\" entries ignored)", list, v, ok, want)
				}
			}
			if v, ok := metric(s, "contrail_poller_privacy_list_updated_timestamp_seconds", nil); !ok {
				t.Error("privacy_list_updated_timestamp_seconds missing after a successful load")
			} else if age := float64(time.Now().Unix()) - v; age < -5 || age > 120 {
				t.Errorf("privacy_list_updated_timestamp_seconds = %v, %.0f s from now; want a recent Unix time", v, age)
			}
			for _, st := range find(s, "contrail_poller_privacy_dropped_total", nil) {
				if r := st.labels["reason"]; r != "pia" && r != "ladd" && r != "optout" {
					t.Errorf("privacy_dropped_total%v: reason must be pia, ladd or optout", st.labels)
				}
			}
			polls, _ := metric(s, "contrail_poller_polls_total", map[string]string{"source": "opensky", "status": "ok"})
			drop := func(reason string) float64 {
				v, _ := metric(s, "contrail_poller_privacy_dropped_total", map[string]string{"source": "opensky", "reason": reason})
				return v
			}
			// Per poll: pia 2 (abc006, and abc00a which is on both lists:
			// the first reason wins), ladd 1, optout 1.
			if pacedDelay() >= 10 && polls == 1 {
				if drop("pia") != 2 || drop("ladd") != 1 || drop("optout") != 1 {
					t.Errorf("privacy_dropped_total{source=opensky} after 1 poll: pia %v ladd %v optout %v; want 2, 1, 1",
						drop("pia"), drop("ladd"), drop("optout"))
				}
			} else if drop("pia") < 2 || drop("ladd") < 1 || drop("optout") < 1 || drop("pia") < drop("ladd") {
				t.Errorf("privacy_dropped_total{source=opensky}: pia %v ladd %v optout %v after %v polls", drop("pia"), drop("ladd"), drop("optout"), polls)
			}
			if v, ok := metric(s, "contrail_poller_states_dropped_total", map[string]string{"reason": "invalid"}); !ok || v < 1 {
				t.Errorf("states_dropped_total{reason=invalid} = %v (present %v); %s is not a valid address", v, ok, osInvalid)
			}
			// Pacing (spec §4): no LIVE_CREDITS_PER_POLL, so the source's
			// CreditsPerPoll (3 for this box) spreads 400 credits over the
			// rest of the day.
			want := pacedDelay()
			// The gauge may be set just after polls_total: give it a moment.
			v, ok := 0.0, false
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
				if v, ok = metric(scrape(t, p.metricsAddr), "contrail_poller_next_delay_seconds", nil); ok && math.Abs(v-want) <= 0.03*want+3 {
					break
				}
			}
			if !ok || math.Abs(v-want) > 0.03*want+3 {
				t.Errorf("next_delay_seconds = %v (present %v), want about %.1f = time to 00:00 UTC / (%d credits / %d per poll)",
					v, ok, want, remaining, creditsFor(osBox))
			}
		})

		t.Run("api_status_not_simulated", func(t *testing.T) {
			a := newAPI(startAPI(t, dsn))
			var st liveStatus
			a.ok(t, "/live/status", "/live/status", &st)
			if st.Source == nil || *st.Source != "opensky" || st.Simulated || st.State != "live" {
				t.Errorf("/live/status = %+v; want source opensky, simulated false, state live", st)
			}
			var page liveAircraftPage
			a.ok(t, "/live/aircraft", "/live/aircraft?bbox="+osBox.String(), &page)
			got := map[string]liveAircraft{}
			for _, it := range page.Items {
				if it.Source == "opensky" {
					got[it.ICAO24] = it
				}
			}
			if keys := sortedKeys(got); !equalStrings(keys, []string{osFull, osShort}) {
				t.Errorf("/live/aircraft opensky items %v, want [%s %s]", keys, osFull, osShort)
			}
			if it, ok := got[osFull]; ok {
				if it.Callsign == nil || *it.Callsign != osCallsign || it.OriginCountry == nil || *it.OriginCountry != osCountry ||
					!near(it.AltitudeM, 10000.5, 0.06) || !near(it.VelocityMS, 230.25, 0.06) {
					t.Errorf("/live/aircraft %s = %+v", osFull, it)
				}
			}
			if it, ok := got[osShort]; ok && (it.Callsign != nil || !it.OnGround || it.AltitudeM != nil) {
				t.Errorf("/live/aircraft %s = %+v; want callsign null, on ground, altitude null", osShort, it)
			}
		})

		t.Run("secret_not_logged", func(t *testing.T) {
			checkSecretsAbsent(t, "poller output", p.out.String(), dummyClientSecret)
			checkSecretsAbsent(t, "poller /metrics", metricsText(t, p.metricsAddr), dummyClientSecret)
			var errs int64
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM poll_runs WHERE error LIKE '%' || $1 || '%'", dummyClientSecret).Scan(&errs); err != nil {
				t.Fatal(err)
			}
			if errs != 0 {
				t.Errorf("%d poll_runs errors contain the secret", errs)
			}
		})
	})

	t.Run("anonymous_null_states_lists_off", func(t *testing.T) {
		sky := newFakeOpenSky(t)
		sky.wantQuery, sky.remaining = wantQuery, strconv.Itoa(remaining) // states func nil: "states": null
		lists := newFakeADSBLol(t)
		before := maxPollRunID(t, pool)
		p := startPoller(t, dsn, baseEnv(sky, lists, "OPENSKY_CLIENT_ID=", "OPENSKY_CLIENT_SECRET=", "LIVE_PRIVACY_LISTS=off")...)
		runs := waitPollRuns(t, pool, before, "ok", 1, 45*time.Second)
		if r := runs[0]; r.status != "ok" || r.count != 0 {
			t.Errorf("poll_runs %d: status %q aircraft_count %d; \"states\": null is an empty snapshot, not an error", r.id, r.status, r.count)
		}
		sky.checkNoProblems(t)
		tokens, reqs, _ := sky.snapshot()
		if len(tokens) != 0 {
			t.Errorf("anonymous mode called the token endpoint %d times", len(tokens))
		}
		for i, r := range reqs {
			if r.auth != "" {
				t.Errorf("anonymous states request %d sent Authorization %q", i, r.auth)
			}
		}
		if _, ls, _ := lists.snapshot(); len(ls) != 0 {
			t.Errorf("LIVE_PRIVACY_LISTS=off still fetched %d lists", len(ls))
		}
		s := scrape(t, p.metricsAddr)
		if got := find(s, "contrail_poller_privacy_list_updated_timestamp_seconds", nil); len(got) != 0 {
			t.Errorf("privacy_list_updated_timestamp_seconds present with lists off: %v", got)
		}
		if !regexp.MustCompile(`(?i)anonymous`).MatchString(p.out.String()) {
			t.Errorf("no startup warning about anonymous mode (spec §2)\n%s", p.out.String())
		}
	})

	t.Run("unauthorized_once_then_retry", func(t *testing.T) {
		sky := newFakeOpenSky(t)
		sky.wantQuery, sky.states, sky.remaining = wantQuery, openSkyStates, strconv.Itoa(remaining)
		// The first token is "revoked": answer 401 to it.
		sky.reject = func(bearer string, _ int) int {
			if bearer == "tok-1" {
				return http.StatusUnauthorized
			}
			return 0
		}
		lists := newFakeADSBLol(t)
		before := maxPollRunID(t, pool)
		p := startPoller(t, dsn, baseEnv(sky, lists, "LIVE_PRIVACY_LISTS=off")...)
		runs := waitPollRuns(t, pool, before, "", 1, 45*time.Second)
		if r := runs[0]; r.status != "ok" {
			t.Errorf("first poll: status %q error %s; a 401 drops the token, fetches a new one and retries once", r.status, str(r.errorMsg))
		}
		tokens, reqs, _ := sky.snapshot()
		if len(tokens) < 2 || len(reqs) < 2 {
			t.Fatalf("%d token and %d states requests; want a second token and a retry", len(tokens), len(reqs))
		}
		if reqs[0].auth != "Bearer tok-1" || reqs[0].status != http.StatusUnauthorized || reqs[1].auth != "Bearer tok-2" || reqs[1].status != http.StatusOK {
			t.Errorf("states requests: [%q %d] [%q %d]; want tok-1 -> 401 then tok-2 -> 200", reqs[0].auth, reqs[0].status, reqs[1].auth, reqs[1].status)
		}
		s := scrape(t, p.metricsAddr)
		if v, ok := metric(s, "contrail_poller_upstream_requests_total", map[string]string{"source": "opensky", "code": "401"}); !ok || v < 1 {
			t.Errorf("upstream_requests_total{source=opensky,code=401} = %v (present %v), want >= 1", v, ok)
		}
	})

	t.Run("unauthorized_twice_is_an_error", func(t *testing.T) {
		sky := newFakeOpenSky(t)
		sky.wantQuery, sky.states = wantQuery, openSkyStates
		sky.reject = func(string, int) int { return http.StatusUnauthorized }
		lists := newFakeADSBLol(t)
		before := maxPollRunID(t, pool)
		startPoller(t, dsn, baseEnv(sky, lists, "LIVE_PRIVACY_LISTS=off", "LIVE_POLL_INTERVAL=5s")...)
		runs := waitPollRuns(t, pool, before, "error", 1, 45*time.Second)
		r := runs[0]
		if r.status != "error" || r.errorMsg == nil || !strings.Contains(*r.errorMsg, "401") {
			t.Errorf("poll_runs %d: status %q error %s; want error naming 401", r.id, r.status, str(r.errorMsg))
		}
		if r.errorMsg != nil && strings.Contains(*r.errorMsg, "fake-body-marker") {
			t.Errorf("poll_runs %d: error %q copies the response body; spec: the status code, not the body", r.id, *r.errorMsg)
		}
		_, reqs, _ := sky.snapshot()
		errorRows := 0
		for _, x := range loadPollRuns(t, pool, before) {
			if x.status == "error" {
				errorRows++
			}
		}
		// Retry once: 2 requests per failed poll (one more poll may be in flight).
		if len(reqs) < 2 || len(reqs) > 2*(errorRows+1) {
			t.Errorf("%d states requests for %d failed polls; want exactly one retry per poll", len(reqs), errorRows)
		}
	})

	t.Run("rate_limited", func(t *testing.T) {
		sky := newFakeOpenSky(t)
		sky.wantQuery, sky.states, sky.remaining = wantQuery, openSkyStates, strconv.Itoa(remaining)
		sky.retryAfterSecs = "120"
		sky.reject = func(_ string, n int) int {
			if n == 0 {
				return http.StatusTooManyRequests
			}
			return 0
		}
		lists := newFakeADSBLol(t)
		before := maxPollRunID(t, pool)
		p := startPoller(t, dsn, baseEnv(sky, lists, "LIVE_PRIVACY_LISTS=off")...)
		runs := waitPollRuns(t, pool, before, "", 1, 45*time.Second)
		if r := runs[0]; r.status != "rate_limited" || r.count != 0 {
			t.Errorf("poll_runs %d: status %q count %d, want rate_limited with 0 aircraft", r.id, r.status, r.count)
		}
		var s []sample
		pollUntil(t, 10*time.Second, "polls_total{status=rate_limited}", func() bool {
			s = scrape(t, p.metricsAddr)
			v, ok := metric(s, "contrail_poller_polls_total", map[string]string{"source": "opensky", "status": "rate_limited"})
			return ok && v >= 1
		}, func() string { return dumpSeries(s, "contrail_poller_polls_total") })
		// X-Rate-Limit-Retry-After-Seconds: 120, plus +-20% jitter.
		if v, ok := metric(s, "contrail_poller_next_delay_seconds", nil); !ok || v < 96 || v > 144 {
			t.Errorf("next_delay_seconds = %v (present %v) after a 429 with retry-after 120 s; want 96..144", v, ok)
		}
		if v, ok := metric(s, "contrail_poller_upstream_requests_total", map[string]string{"source": "opensky", "code": "429"}); !ok || v != 1 {
			t.Errorf("upstream_requests_total{source=opensky,code=429} = %v (present %v), want 1", v, ok)
		}
	})
}

// adsbRadii is the set of acceptable /v2/point radii for b (spec §3): the
// great-circle distance from the centre to the farthest corner, in nm,
// rounded up, capped at 250. A few Earth radii are accepted, since the spec
// does not fix one.
func adsbRadii(b bbox) map[string]bool {
	cLat, cLon := (b.minLat+b.maxLat)/2, (b.minLon+b.maxLon)/2
	out := map[string]bool{}
	for _, r := range []float64{6371000, earthRadiusM, 6378137} {
		far := 0.0
		for _, c := range [][2]float64{{b.minLat, b.minLon}, {b.minLat, b.maxLon}, {b.maxLat, b.minLon}, {b.maxLat, b.maxLon}} {
			far = math.Max(far, distM(cLat, cLon, c[0], c[1])/earthRadiusM*r)
		}
		nm := math.Min(250, math.Ceil(far/1852))
		out[strconv.Itoa(int(nm))] = true
	}
	return out
}

// checkADSBCredits checks every adsblol poll_runs row of today: the k-th
// request of the UTC day leaves budget - k (spec §3), and a restart seeds
// the count from today's rows.
func checkADSBCredits(t *testing.T, pool *pgxpool.Pool, budget int64) {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT id, status, credits_remaining FROM poll_runs
		WHERE source = 'adsblol' AND started_at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
		ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	k := int64(0)
	checked := 0
	for rows.Next() {
		var id int64
		var status string
		var credits *int64
		if err := rows.Scan(&id, &status, &credits); err != nil {
			t.Fatal(err)
		}
		k++
		if status != "ok" {
			continue
		}
		checked++
		if credits == nil || *credits != budget-k {
			got := "null"
			if credits != nil {
				got = strconv.FormatInt(*credits, 10)
			}
			t.Errorf("poll_runs %d (request %d of the day): credits_remaining %s, want %d - %d = %d", id, k, got, budget, k, budget-k)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Error("no ok adsblol poll_runs rows to check")
	}
}

// TestLiveADSBLol runs the poller with LIVE_SOURCE=adsblol against the fake
// adsb.lol (spec §3, §5, §7, §8).
func TestLiveADSBLol(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ad := newFakeADSBLol(t)
	ad.aircraft = adsbAircraft
	// Lists that would drop kept aircraft: adsblol must not fetch them.
	ad.pia = []map[string]any{{"hex": adFull}}
	ad.ladd = []map[string]any{{"hex": adGround}}
	optout := writeOptOut(t, adOptOut+"\n")

	// A large budget keeps pacing at the 1 s floor, so several polls run.
	const budget = 1000000
	env := append(providerEnv(nil, ad),
		"LIVE_SOURCE=adsblol",
		"LIVE_BBOX="+adsbBox.String(),
		"LIVE_RECORD_DIR="+t.TempDir(),
		"ADSBLOL_API_KEY="+dummyADSBKey,
		"LIVE_ADSBLOL_DAILY_REQUESTS="+strconv.Itoa(budget),
		"LIVE_OPTOUT_FILE="+optout,
		"LOG_LEVEL=debug",
	)
	before := maxPollRunID(t, pool)
	p := startPoller(t, dsn, env...)
	runs := waitPollRuns(t, pool, before, "ok", 3, 45*time.Second)

	t.Run("requests", func(t *testing.T) {
		ad.checkNoProblems(t)
		points, lists, _ := ad.snapshot()
		radii := adsbRadii(adsbBox)
		for i, r := range points {
			if r.lat != "46.3750" || r.lon != "11.3750" || !radii[r.radius] {
				t.Errorf("point request %d: /v2/point/%s/%s/%s; want /v2/point/46.3750/11.3750/{one of %v}", i, r.lat, r.lon, r.radius, sortedKeys(radii))
			}
			if r.apiKey != dummyADSBKey {
				t.Errorf("point request %d: x-api-key %q, want ADSBLOL_API_KEY", i, r.apiKey)
			}
		}
		if len(lists) != 0 {
			t.Errorf("adsblol fetched %d privacy lists; it has its own flags (spec §5)", len(lists))
		}
	})

	t.Run("positions_mapping", func(t *testing.T) {
		points, _, _ := ad.snapshot()
		nows := map[int64]bool{}
		for _, r := range points {
			nows[r.now.Truncate(time.Second).Unix()] = true
		}
		// observed_at = now - seen_pos (or seen), truncated: the fake's now
		// is X.5 s, so X.5 - 2.7 = X-2.2 -> X-3 (or X-2 if seen_pos is
		// truncated first, which the spec leaves open).
		observedOK := func(o time.Time, offsets ...int64) bool {
			for _, off := range offsets {
				if nows[o.Unix()+off] {
					return true
				}
			}
			return false
		}
		for _, run := range runs {
			if run.status != "ok" {
				continue
			}
			rows := loadPositions(t, pool, "source = 'adsblol' AND poll_run_id = $1", run.id)
			got := map[string]posRow{}
			for _, r := range rows {
				got[r.icao24] = r
			}
			if keys := sortedKeys(got); !equalStrings(keys, adsbKept) {
				t.Errorf("poll %d stored %v, want exactly %v", run.id, keys, adsbKept)
				continue
			}
			a := got[adFull]
			if !same(a.lat, 46) || !same(a.lon, 11) || !near(a.alt, 35000*0.3048, 0.05) || !near(a.vel, 450*0.514444, 0.01) ||
				!near(a.hdg, 270.25, 0.01) || !near(a.vr, -1500*0.00508, 0.001) || a.onGround || str(a.callsign) != "DUM202" {
				t.Errorf("%s mapped to %s; want alt 10668 m, vel 231.4998 m/s, hdg 270.25, vr -7.62 m/s, airborne, callsign DUM202", adFull, a)
			}
			if !observedOK(a.observedAt, 3, 2) {
				t.Errorf("%s observed_at %v: want now - seen_pos (2.7 s), truncated", adFull, a.observedAt)
			}
			g := got[adGround]
			if !g.onGround || g.alt != nil || !near(g.vel, 12*0.514444, 0.01) || g.hdg != nil || g.vr != nil || !emptyOrNull(g.callsign) {
				t.Errorf("%s mapped to %s; want \"ground\": on ground, null altitude; vel 6.17 m/s; null heading/vertical rate; no callsign", adGround, g)
			}
			if !observedOK(g.observedAt, 1) {
				t.Errorf("%s observed_at %v: no seen_pos, want now - seen (1 s)", adGround, g.observedAt)
			}
			b := got[adBare]
			if b.onGround || b.alt != nil || b.vel != nil || b.hdg != nil || b.vr != nil {
				t.Errorf("%s mapped to %s; want airborne, all optional fields null", adBare, b)
			}
			if !observedOK(b.observedAt, 0) {
				t.Errorf("%s observed_at %v: seen_pos 0, want the fake's now truncated", adBare, b.observedAt)
			}
		}
		ac := loadAircraft(t, pool, "adsblol")
		if keys := sortedKeys(ac); !equalStrings(keys, adsbKept) {
			t.Errorf("aircraft rows for adsblol: %v, want %v", keys, adsbKept)
		}
		for icao, r := range ac {
			if !emptyOrNull(r.country) {
				t.Errorf("aircraft %s: origin_country %q; adsb.lol provides none", icao, *r.country)
			}
		}
	})

	t.Run("privacy_and_skips_never_stored", func(t *testing.T) {
		checkAbsent(t, pool, "adsblol", adsbDropped...)
	})

	t.Run("metrics", func(t *testing.T) {
		s := scrape(t, p.metricsAddr)
		v, ok := metric(s, "contrail_poller_credits_remaining", map[string]string{"source": "adsblol"})
		points, _, _ := ad.snapshot()
		if !ok || v > budget-1 || v < float64(budget-len(points)-1) {
			t.Errorf("credits_remaining{source=adsblol} = %v (present %v), want budget - requests made (%d requests so far)", v, ok, len(points))
		}
		if v, ok := metric(s, "contrail_poller_upstream_requests_total", map[string]string{"source": "adsblol", "code": "200"}); !ok || v < 3 {
			t.Errorf("upstream_requests_total{source=adsblol,code=200} = %v (present %v), want >= 3", v, ok)
		}
		drop := func(reason string) float64 {
			v, _ := metric(s, "contrail_poller_privacy_dropped_total", map[string]string{"source": "adsblol", "reason": reason})
			return v
		}
		// Per poll: pia 2 (dbFlags 4, and 12 where pia wins), ladd 1, optout 1.
		if drop("pia") < 2 || drop("ladd") < 1 || drop("optout") < 1 || drop("pia") < drop("ladd") {
			t.Errorf("privacy_dropped_total{source=adsblol}: pia %v ladd %v optout %v\n%s", drop("pia"), drop("ladd"), drop("optout"),
				dumpSeries(s, "contrail_poller_privacy_dropped_total"))
		}
		if got := find(s, "contrail_poller_privacy_list_updated_timestamp_seconds", nil); len(got) != 0 {
			t.Errorf("privacy_list_updated_timestamp_seconds present (%v); adsblol loads no lists, so it stays absent", got)
		}
		for _, st := range find(s, "contrail_poller_upstream_requests_total", map[string]string{"source": "adsblol_lists"}) {
			if st.value != 0 {
				t.Errorf("upstream_requests_total%v = %v; adsblol fetches no lists", st.labels, st.value)
			}
		}
	})

	t.Run("api_status_not_simulated", func(t *testing.T) {
		a := newAPI(startAPI(t, dsn))
		var st liveStatus
		a.ok(t, "/live/status", "/live/status", &st)
		if st.Source == nil || *st.Source != "adsblol" || st.Simulated {
			t.Errorf("/live/status = %+v; want source adsblol, simulated false", st)
		}
		var page liveAircraftPage
		a.ok(t, "/live/aircraft", "/live/aircraft?bbox="+adsbBox.String(), &page)
		for _, it := range page.Items {
			if slices.Contains(adsbDropped, it.ICAO24) {
				t.Errorf("/live/aircraft serves %s, which must never be stored", it.ICAO24)
			}
			if it.Source == "adsblol" && it.OriginCountry != nil {
				t.Errorf("/live/aircraft %s: origin_country %q, want null", it.ICAO24, *it.OriginCountry)
			}
		}
	})

	t.Run("secret_not_logged", func(t *testing.T) {
		checkSecretsAbsent(t, "poller output", p.out.String(), dummyADSBKey)
		checkSecretsAbsent(t, "poller /metrics", metricsText(t, p.metricsAddr), dummyADSBKey)
	})

	t.Run("budget_seeded_across_restart", func(t *testing.T) {
		p.stop(t)
		last := maxPollRunID(t, pool)
		startPoller(t, dsn, env...)
		waitPollRuns(t, pool, last, "ok", 2, 45*time.Second)
		checkADSBCredits(t, pool, budget)
	})

	t.Run("radius_cap_warning", func(t *testing.T) {
		// 40 x 30 degrees: far more than 250 nm to the corners.
		big := bbox{minLon: 0, minLat: 30, maxLon: 40, maxLat: 60}
		pollerEnv := append(slices.Clone(env), "LIVE_BBOX="+big.String())
		nBefore := len(func() []pointReq { pts, _, _ := ad.snapshot(); return pts }())
		q := startPoller(t, dsn, pollerEnv...)
		var pts []pointReq
		pollUntil(t, 45*time.Second, "a point request with the big box", func() bool {
			pts, _, _ = ad.snapshot()
			return len(pts) > nBefore
		}, func() string { return fmt.Sprintf("%d point requests", len(pts)) })
		if r := pts[nBefore]; r.radius != "250" || r.lat != "45.0000" || r.lon != "20.0000" {
			t.Errorf("big box: /v2/point/%s/%s/%s, want /v2/point/45.0000/20.0000/250 (capped)", r.lat, r.lon, r.radius)
		}
		if !strings.Contains(q.out.String(), "250") {
			t.Errorf("no startup warning about the 250 nm cap (spec §3)\n%s", q.out.String())
		}
	})
}

// TestLiveSourcesConfig checks the M6 startup errors (spec §5, §6, §7): a
// clear message, exit code 1, nothing polled, and no secret in the output.
func TestLiveSourcesConfig(t *testing.T) {
	pool, dsn := startDB(t)
	dir := t.TempDir()
	badOptOut := writeOptOut(t, "abc123\n\n# comment\nnot-hex-zz\n")
	common := append(providerEnv(nil, nil), "LIVE_BBOX="+adsbBox.String(), "LIVE_RECORD_DIR="+dir, "ADSBLOL_API_KEY="+dummyADSBKey)

	cases := []struct {
		name string
		env  []string
		want *regexp.Regexp // the output must match
	}{
		{"opensky_id_without_secret", []string{"LIVE_SOURCE=opensky", "OPENSKY_CLIENT_ID=" + dummyClientID, "OPENSKY_CLIENT_SECRET="},
			regexp.MustCompile(`OPENSKY_CLIENT_(ID|SECRET)`)},
		{"opensky_secret_without_id", []string{"LIVE_SOURCE=opensky", "OPENSKY_CLIENT_ID=", "OPENSKY_CLIENT_SECRET=" + dummyClientSecret},
			regexp.MustCompile(`OPENSKY_CLIENT_(ID|SECRET)`)},
		{"record_with_replay", []string{"LIVE_SOURCE=replay", "LIVE_RECORD=true"}, regexp.MustCompile(`LIVE_RECORD`)},
		{"record_with_recorded", []string{"LIVE_SOURCE=recorded", "LIVE_RECORD=true", "LIVE_RECORDING=" + dir}, regexp.MustCompile(`LIVE_RECORD`)},
		{"record_not_bool", []string{"LIVE_SOURCE=adsblol", "LIVE_RECORD=maybe"}, regexp.MustCompile(`LIVE_RECORD`)},
		{"optout_bad_line", []string{"LIVE_SOURCE=adsblol", "LIVE_OPTOUT_FILE=" + badOptOut},
			regexp.MustCompile(`(?i)(line\D{0,3}4\b|:4\b)`)},
		{"optout_missing_file", []string{"LIVE_SOURCE=adsblol", "LIVE_OPTOUT_FILE=" + dir + "/no-such-file.txt"},
			regexp.MustCompile(`LIVE_OPTOUT_FILE|no-such-file`)},
		{"recorded_without_files", []string{"LIVE_SOURCE=recorded", "LIVE_RECORDING=" + t.TempDir()},
			regexp.MustCompile(`(?i)LIVE_RECORDING|record`)},
		{"privacy_lists_unknown", []string{"LIVE_SOURCE=adsblol", "LIVE_PRIVACY_LISTS=everything"}, regexp.MustCompile(`LIVE_PRIVACY_LISTS`)},
		{"privacy_refresh_too_short", []string{"LIVE_SOURCE=adsblol", "LIVE_PRIVACY_REFRESH=30s"}, regexp.MustCompile(`LIVE_PRIVACY_REFRESH`)},
		{"daily_requests_zero", []string{"LIVE_SOURCE=adsblol", "LIVE_ADSBLOL_DAILY_REQUESTS=0"}, regexp.MustCompile(`LIVE_ADSBLOL_DAILY_REQUESTS`)},
		{"daily_requests_too_many", []string{"LIVE_SOURCE=adsblol", "LIVE_ADSBLOL_DAILY_REQUESTS=1000001"}, regexp.MustCompile(`LIVE_ADSBLOL_DAILY_REQUESTS`)},
		{"credits_per_poll_zero", []string{"LIVE_SOURCE=adsblol", "LIVE_CREDITS_PER_POLL=0"}, regexp.MustCompile(`LIVE_CREDITS_PER_POLL`)},
		{"credits_per_poll_too_many", []string{"LIVE_SOURCE=adsblol", "LIVE_CREDITS_PER_POLL=1001"}, regexp.MustCompile(`LIVE_CREDITS_PER_POLL`)},
		{"unknown_source", []string{"LIVE_SOURCE=flightradar"}, regexp.MustCompile(`LIVE_SOURCE`)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := runPoller(t, dsn, append(slices.Clone(common), c.env...)...)
			if res.code != 1 {
				t.Errorf("exit code %d, want 1\n%s", res.code, res)
			}
			if !c.want.MatchString(res.stdout) {
				t.Errorf("output does not match %q (a clear message naming the problem)\n%s", c.want, res)
			}
			checkSecretsAbsent(t, "poller output", res.stdout, dummyClientSecret, dummyADSBKey)
		})
	}
	if n := countRows(t, pool, "SELECT count(*) FROM poll_runs"); n != 0 {
		t.Errorf("startup failures wrote %d poll_runs rows; want none", n)
	}
}
