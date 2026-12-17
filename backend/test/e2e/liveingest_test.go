package e2e

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestLiveIngestion runs the poller with the simulator against the
// static_small fixture and checks what it stores (docs/specs/live-ingestion.md
// §2-§4, §6), what the API serves from it (§7, §8), and that only one poller
// polls at a time (§3).
func TestLiveIngestion(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ctx := context.Background()

	// M6 implements opensky and adsblol (live-sources.md §1); an unknown
	// name still fails at startup.
	t.Run("unknown_source_fails_at_startup", func(t *testing.T) {
		res := runPoller(t, dsn, "LIVE_SOURCE=flightradar")
		if res.code == 0 {
			t.Errorf("LIVE_SOURCE=flightradar: exit 0, want a startup failure\n%s", res)
		}
		if !strings.Contains(res.stdout, "LIVE_SOURCE") {
			t.Errorf("LIVE_SOURCE=flightradar: output does not name LIVE_SOURCE\n%s", res)
		}
		if n := countRows(t, pool, "SELECT count(*) FROM poll_runs"); n != 0 {
			t.Errorf("a source that fails at startup wrote %d poll_runs rows; want none", n)
		}
	})

	// Europe and the Middle East: excludes JFK, includes the other hubs.
	box := bbox{minLon: -30, minLat: 20, maxLon: 60, maxLat: 60}
	const fleet = 200
	p := startPoller(t, dsn, "LIVE_BBOX="+box.String(), "LIVE_SIM_AIRCRAFT="+strconv.Itoa(fleet), "LIVE_SIM_SEED=1")

	// Listen before waiting, so a notification from one of the next polls
	// is seen.
	listener, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close(context.Background()) })
	if _, err := listener.Exec(ctx, "LISTEN positions"); err != nil {
		t.Fatal(err)
	}

	pollUntil(t, 30*time.Second, "3 ok polls with positions and aircraft", func() bool {
		return countRows(t, pool, "SELECT count(*) FROM poll_runs WHERE status = 'ok'") >= 3 &&
			countRows(t, pool, "SELECT count(*) FROM positions") > 0 &&
			countRows(t, pool, "SELECT count(*) FROM aircraft") > 0
	}, func() string {
		return fmt.Sprintf("poll_runs=%d positions=%d aircraft=%d",
			countRows(t, pool, "SELECT count(*) FROM poll_runs"),
			countRows(t, pool, "SELECT count(*) FROM positions"),
			countRows(t, pool, "SELECT count(*) FROM aircraft"))
	})

	t.Run("notify_positions_with_poll_run_id", func(t *testing.T) {
		wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		n, err := listener.WaitForNotification(wctx)
		if err != nil {
			t.Fatalf("no NOTIFY on channel positions within 15s: %v", err)
		}
		if n.Channel != "positions" {
			t.Errorf("channel %q, want positions", n.Channel)
		}
		id, err := strconv.ParseInt(n.Payload, 10, 64)
		if err != nil {
			t.Fatalf("payload %q is not a poll_runs id (spec §3)", n.Payload)
		}
		var status string
		// The notification is delivered at commit, so the row is visible.
		if err := pool.QueryRow(ctx, "SELECT status FROM poll_runs WHERE id = $1", id).Scan(&status); err != nil {
			t.Fatalf("payload %d: no such poll_runs row: %v", id, err)
		}
		if status != "ok" {
			t.Errorf("notified poll_runs %d has status %q, want ok", id, status)
		}
		if c := countRows(t, pool, "SELECT count(*) FROM positions WHERE poll_run_id = $1", id); c == 0 {
			t.Errorf("notified poll_runs %d has no positions rows", id)
		}
	})

	t.Run("poll_runs", func(t *testing.T) {
		rows, err := pool.Query(ctx, `
			SELECT id, source, started_at, finished_at, status, aircraft_count, credits_remaining, error
			FROM poll_runs ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				id, count       int64
				source, status  string
				started, finish time.Time
				credits         *int64
				errMsg          *string
			)
			if err := rows.Scan(&id, &source, &started, &finish, &status, &count, &credits, &errMsg); err != nil {
				t.Fatal(err)
			}
			if source != "replay" || status != "ok" {
				t.Errorf("poll_runs %d: source %q status %q, want replay/ok", id, source, status)
				continue
			}
			if finish.Before(started) {
				t.Errorf("poll_runs %d: finished_at %v before started_at %v", id, finish, started)
			}
			if count <= 0 || count > fleet {
				t.Errorf("poll_runs %d: aircraft_count %d, want 1..%d", id, count, fleet)
			}
			if credits != nil {
				t.Errorf("poll_runs %d: credits_remaining %d; replay has no credits (null)", id, *credits)
			}
			if errMsg != nil {
				t.Errorf("poll_runs %d: error %q on an ok poll", id, *errMsg)
			}
			stored := countRows(t, pool, "SELECT count(*) FROM positions WHERE poll_run_id = $1", id)
			// One transaction per poll, nothing dropped: every state is stored.
			if stored != count {
				t.Errorf("poll_runs %d: aircraft_count %d but %d positions rows", id, count, stored)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("aircraft_rows", func(t *testing.T) {
		rows, err := pool.Query(ctx, `
			SELECT source, icao24, callsign, origin_country, first_seen, last_seen,
			       ST_Y(location::geometry), ST_X(location::geometry),
			       baro_altitude_m::float8, velocity_ms::float8, heading_deg::float8, on_ground
			FROM aircraft`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		hex := regexp.MustCompile(`^[0-9a-f]{6}$`)
		countries := map[string]string{"ELY": "Israel", "BAW": "United Kingdom", "DLH": "Germany", "UAE": "United Arab Emirates"}
		n := 0
		for rows.Next() {
			n++
			var (
				source, icao   string
				callsign, ctry *string
				first, last    time.Time
				lat, lon       float64
				alt, vel, hdg  *float64
				onGround       bool
			)
			if err := rows.Scan(&source, &icao, &callsign, &ctry, &first, &last, &lat, &lon, &alt, &vel, &hdg, &onGround); err != nil {
				t.Fatal(err)
			}
			if source != "replay" || !hex.MatchString(icao) {
				t.Errorf("aircraft %s/%s: want source replay and lowercase 6-digit hex", source, icao)
			}
			if first.After(last) {
				t.Errorf("aircraft %s: first_seen %v after last_seen %v", icao, first, last)
			}
			if !box.contains(lat, lon) {
				t.Errorf("aircraft %s at %g,%g: outside LIVE_BBOX %s", icao, lat, lon, box)
			}
			if alt == nil || *alt < 0 || *alt > 11000 {
				t.Errorf("aircraft %s: altitude %v outside 0..11000", icao, alt)
			}
			if vel != nil && *vel < 0 {
				t.Errorf("aircraft %s: negative velocity %v", icao, *vel)
			}
			if hdg != nil && (*hdg < 0 || *hdg >= 360) {
				t.Errorf("aircraft %s: heading %v outside [0,360)", icao, *hdg)
			}
			// origin_country is the current airline's country, or empty.
			if callsign != nil && len(*callsign) >= 3 {
				want, ok := countries[(*callsign)[:3]]
				switch {
				case ok && (ctry == nil || *ctry != want):
					t.Errorf("aircraft %s callsign %s: origin_country %s, want %q", icao, *callsign, str(ctry), want)
				case !ok && ctry != nil && *ctry != "":
					t.Errorf("aircraft %s callsign %s (no ICAO airline): origin_country %q, want empty", icao, *callsign, *ctry)
				}
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if n == 0 || n > fleet {
			t.Errorf("%d aircraft rows, want 1..%d (LIVE_SIM_AIRCRAFT)", n, fleet)
		}
	})

	t.Run("positions_in_daily_partitions", func(t *testing.T) {
		today, tomorrow := dbDay(t, pool, 0), dbDay(t, pool, 1)
		parts := partitions(t, pool)
		for _, d := range []time.Time{today, tomorrow} {
			name := partitionName(d)
			bound, ok := parts[name]
			if !ok {
				t.Errorf("partition %s missing (spec §4: today and tomorrow); have %v", name, parts)
				continue
			}
			if bound != partitionBound(d) {
				t.Errorf("partition %s: bound %q, want %q", name, bound, partitionBound(d))
			}
		}
		rows, err := pool.Query(ctx, `
			SELECT tableoid::regclass::text, to_char(observed_at AT TIME ZONE 'UTC', 'YYYYMMDD'), count(*)
			FROM positions GROUP BY 1, 2`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var part, day string
			var n int64
			if err := rows.Scan(&part, &day, &n); err != nil {
				t.Fatal(err)
			}
			if part != "positions_"+day {
				t.Errorf("%d rows observed on %s are in partition %s, want positions_%s", n, day, part, day)
			}
		}
		// observed_at is whole seconds (spec §1).
		if n := countRows(t, pool, "SELECT count(*) FROM positions WHERE observed_at <> date_trunc('second', observed_at)"); n != 0 {
			t.Errorf("%d positions rows have fractional-second observed_at; the snapshot time is whole seconds", n)
		}
	})

	t.Run("simulator_properties", func(t *testing.T) {
		rows := loadPositions(t, pool, "")
		checkSimStates(t, rows, box, fixtureAirports(t, pool), fixtureRoutes(t, pool))
	})

	t.Run("simulator_cruise_kinematics", func(t *testing.T) {
		var pairs int
		pollUntil(t, 45*time.Second, "cruise pairs about 10 s apart", func() bool {
			// Count pairs without reporting, then check for real below.
			pairs = countCruisePairs(loadPositions(t, pool, ""))
			return pairs >= 5
		}, func() string { return fmt.Sprintf("%d pairs", pairs) })
		if n := checkCruise(t, loadPositions(t, pool, "")); n == 0 {
			t.Error("no cruise pairs checked")
		}
	})

	t.Run("metrics", func(t *testing.T) {
		var s []sample
		pollUntil(t, 15*time.Second, "polls_total{status=ok} >= 3", func() bool {
			s = scrape(t, p.metricsAddr)
			v, ok := metric(s, "contrail_poller_polls_total", map[string]string{"source": "replay", "status": "ok"})
			return ok && v >= 3
		}, func() string { return dumpSeries(s, "contrail_poller_polls_total") })

		for _, st := range find(s, "contrail_poller_polls_total", nil) {
			if st.labels["source"] == "" || !map[string]bool{"ok": true, "rate_limited": true, "error": true}[st.labels["status"]] {
				t.Errorf("polls_total series with bad labels: %v", st.labels)
			}
		}
		if v, ok := metric(s, "contrail_poller_poll_duration_seconds_count", map[string]string{"source": "replay"}); !ok || v < 3 {
			t.Errorf("poll_duration_seconds_count{source=replay} = %v (present %v), want >= 3", v, ok)
		}
		if len(find(s, "contrail_poller_poll_duration_seconds_bucket", map[string]string{"source": "replay"})) == 0 {
			t.Error("poll_duration_seconds is not a histogram (no _bucket series)")
		}
		if v, ok := metric(s, "contrail_poller_aircraft", map[string]string{"source": "replay"}); !ok || v <= 0 || v > fleet {
			t.Errorf("contrail_poller_aircraft{source=replay} = %v (present %v), want 1..%d", v, ok, fleet)
		}
		if v, ok := metric(s, "contrail_poller_last_success_timestamp_seconds", map[string]string{"source": "replay"}); !ok {
			t.Error("last_success_timestamp_seconds{source=replay} missing")
		} else if age := float64(time.Now().Unix()) - v; age < -5 || age > 30 {
			t.Errorf("last_success_timestamp_seconds = %v, %.0f s from now; want a recent Unix time", v, age)
		}
		if v, ok := metric(s, "contrail_poller_next_delay_seconds", nil); !ok || v < 0.99 || v > 1.01 {
			t.Errorf("next_delay_seconds = %v (present %v); after a success it is LIVE_POLL_INTERVAL = 1s", v, ok)
		}
		if got := find(s, "contrail_poller_credits_remaining", nil); len(got) != 0 {
			t.Errorf("credits_remaining is set (%v); spec: only when the source reports credits, replay does not", got)
		}
		for _, table := range []string{"positions", "aircraft"} {
			if v, ok := metric(s, "contrail_poller_rows_written_total", map[string]string{"table": table}); !ok || v <= 0 {
				t.Errorf("rows_written_total{table=%s} = %v (present %v), want > 0", table, v, ok)
			}
		}
		for _, st := range find(s, "contrail_poller_rows_written_total", nil) {
			if tb := st.labels["table"]; tb != "positions" && tb != "aircraft" {
				t.Errorf("rows_written_total has table=%q; allowed: positions, aircraft", tb)
			}
		}
		for _, st := range find(s, "contrail_poller_states_dropped_total", nil) {
			if r := st.labels["reason"]; r != "invalid" && r != "no_partition" {
				t.Errorf("states_dropped_total has reason=%q; allowed: invalid, no_partition", r)
			}
			if st.value != 0 {
				t.Errorf("states_dropped_total%v = %v; the simulator's states are all valid and today's partition exists", st.labels, st.value)
			}
		}
		if v, ok := metric(s, "contrail_poller_partitions", nil); !ok || int(v) != len(partitions(t, pool)) {
			t.Errorf("contrail_poller_partitions = %v (present %v), want %d (the positions partitions)", v, ok, len(partitions(t, pool)))
		}
		if v, ok := metric(s, "contrail_poller_lock_held", nil); !ok || v != 1 {
			t.Errorf("contrail_poller_lock_held = %v (present %v), want 1", v, ok)
		}
		if len(find(s, "go_goroutines", nil)) == 0 {
			t.Error("Go runtime collector missing (go_goroutines)")
		}
		hasProcess := false
		for _, st := range s {
			if strings.HasPrefix(st.name, "process_") {
				hasProcess = true
				break
			}
		}
		if !hasProcess {
			t.Error("process collector missing (no process_* series)")
		}
	})

	t.Run("api_serves_live_data", func(t *testing.T) {
		a := newAPI(startAPI(t, dsn))
		var st liveStatus
		a.ok(t, "/live/status", "/live/status", &st)
		if st.State != "live" || !st.Simulated || st.Source == nil || *st.Source != "replay" {
			t.Errorf("/live/status = %+v; want state live, simulated true, source replay", st)
		}
		if st.Aircraft <= 0 || st.Aircraft > fleet || st.PollsLastHour < 3 || st.FailuresLastHour != 0 {
			t.Errorf("/live/status counts: aircraft %d, polls_last_hour %d, failures_last_hour %d", st.Aircraft, st.PollsLastHour, st.FailuresLastHour)
		}
		if st.StalenessS == nil || *st.StalenessS > 180 {
			t.Errorf("/live/status staleness_s %v, want <= 180", st.StalenessS)
		}
		var page liveAircraftPage
		a.ok(t, "/live/aircraft", "/live/aircraft?bbox="+box.String(), &page)
		if len(page.Items) == 0 {
			t.Fatal("/live/aircraft: no items while the poller is running")
		}
		for _, it := range page.Items {
			if it.Source != "replay" || !box.contains(it.Location.Lat, it.Location.Lon) {
				t.Errorf("/live/aircraft item %s (%s) at %v: want source replay inside %s", it.ICAO24, it.Source, it.Location, box)
			}
		}
	})

	t.Run("single_instance", func(t *testing.T) {
		second := startPoller(t, dsn, "LIVE_BBOX="+box.String(), "LIVE_SIM_AIRCRAFT="+strconv.Itoa(fleet), "LIVE_SIM_SEED=1")
		// Give the second poller time to try the lock and (wrongly) poll.
		var s []sample
		pollUntil(t, 10*time.Second, "lock_held gauge on the second poller", func() bool {
			s = scrape(t, second.metricsAddr)
			_, ok := metric(s, "contrail_poller_lock_held", nil)
			return ok
		}, func() string { return dumpSeries(s, "contrail_poller_lock_held") })
		time.Sleep(6 * time.Second) // a negative: show that nothing doubles

		s = scrape(t, second.metricsAddr)
		if v, _ := metric(s, "contrail_poller_lock_held", nil); v != 0 {
			t.Errorf("second poller: lock_held = %v, want 0 (the first one holds the lock)", v)
		}
		for _, st := range find(s, "contrail_poller_polls_total", nil) {
			if st.value != 0 {
				t.Errorf("second poller polled: polls_total%v = %v", st.labels, st.value)
			}
		}
		// Interval 1 s: one poller makes at most ~6 polls in 6 s; two would
		// make ~12.
		if n := countRows(t, pool, "SELECT count(*) FROM poll_runs WHERE started_at > now() - interval '6 seconds'"); n > 8 {
			t.Errorf("%d polls in the last 6 s with a 1 s interval: the poll rate doubled", n)
		}
		if !strings.Contains(second.out.String(), "another poller holds the lock") {
			t.Errorf("second poller did not log \"another poller holds the lock\"\n%s", second.out.String())
		}

		// When the first one goes away, the second takes over (it retries
		// every 10 s).
		p.stop(t)
		pollUntil(t, 30*time.Second, "the second poller taking the lock and polling", func() bool {
			s = scrape(t, second.metricsAddr)
			held, _ := metric(s, "contrail_poller_lock_held", nil)
			polls, _ := metric(s, "contrail_poller_polls_total", map[string]string{"source": "replay", "status": "ok"})
			return held == 1 && polls >= 1
		}, func() string {
			return dumpSeries(s, "contrail_poller_lock_held") + dumpSeries(s, "contrail_poller_polls_total")
		})
	})
}

// countCruisePairs counts the pairs checkCruise would check, without
// reporting anything.
func countCruisePairs(rows []posRow) int {
	n := 0
	byAircraft := map[string][]posRow{}
	for _, r := range rows {
		byAircraft[r.icao24] = append(byAircraft[r.icao24], r)
	}
	for _, rs := range byAircraft {
		for i := range rs {
			for j := i + 1; j < len(rs); j++ {
				dt := rs[j].observedAt.Sub(rs[i].observedAt).Seconds()
				if dt < 8 {
					continue
				}
				if dt <= 12 && isCruising(rs[i]) && isCruising(rs[j]) {
					n++
				}
				break
			}
		}
	}
	return n
}

func isCruising(r posRow) bool {
	return !r.onGround && r.alt != nil && *r.alt >= 10999 && r.vel != nil && r.hdg != nil
}
