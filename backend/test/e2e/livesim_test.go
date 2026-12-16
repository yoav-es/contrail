package e2e

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// Simulator properties (docs/specs/live-ingestion.md §2, "Properties the
// tests can check"), checked on what the poller stored.

// posRow is one row of positions.
type posRow struct {
	icao24     string
	observedAt time.Time
	pollRunID  int64
	lat, lon   float64
	alt, vel   *float64
	hdg, vr    *float64
	onGround   bool
	callsign   *string
}

func (r posRow) key() string { return r.icao24 + "@" + r.observedAt.UTC().Format(time.RFC3339) }

// sameState compares every stored state column.
func (r posRow) sameState(o posRow) bool {
	eq := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	return r.lat == o.lat && r.lon == o.lon && eq(r.alt, o.alt) && eq(r.vel, o.vel) &&
		eq(r.hdg, o.hdg) && eq(r.vr, o.vr) && r.onGround == o.onGround && str(r.callsign) == str(o.callsign)
}

func (r posRow) String() string {
	f := func(p *float64) string {
		if p == nil {
			return "null"
		}
		return fmt.Sprintf("%g", *p)
	}
	return fmt.Sprintf("%s lat=%g lon=%g alt=%s vel=%s hdg=%s vr=%s ground=%v callsign=%s",
		r.key(), r.lat, r.lon, f(r.alt), f(r.vel), f(r.hdg), f(r.vr), r.onGround, str(r.callsign))
}

// loadPositions reads positions rows (optionally filtered by a WHERE clause
// with $1.. args), ordered by observed_at, icao24.
func loadPositions(t *testing.T, pool *pgxpool.Pool, where string, args ...any) []posRow {
	t.Helper()
	q := `SELECT icao24, observed_at, poll_run_id,
	             ST_Y(location::geometry), ST_X(location::geometry),
	             baro_altitude_m::float8, velocity_ms::float8, heading_deg::float8, vertical_rate_ms::float8,
	             on_ground, callsign
	      FROM positions`
	if where != "" {
		q += " WHERE " + where
	}
	q += " ORDER BY observed_at, icao24"
	rows, err := pool.Query(context.Background(), q, args...)
	if err != nil {
		t.Fatalf("load positions: %v", err)
	}
	defer rows.Close()
	var out []posRow
	for rows.Next() {
		var r posRow
		if err := rows.Scan(&r.icao24, &r.observedAt, &r.pollRunID, &r.lat, &r.lon,
			&r.alt, &r.vel, &r.hdg, &r.vr, &r.onGround, &r.callsign); err != nil {
			t.Fatalf("scan positions: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

type point struct{ lat, lon float64 }

type routeGeom struct {
	name     string
	src, dst point
}

// fixtureAirports returns every airport's location.
func fixtureAirports(t *testing.T, pool *pgxpool.Pool) []point {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT ST_Y(location::geometry), ST_X(location::geometry) FROM airports`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []point
	for rows.Next() {
		var p point
		if err := rows.Scan(&p.lat, &p.lon); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// fixtureRoutes returns the non-codeshare routes (the ones the simulator
// flies) with their endpoints.
func fixtureRoutes(t *testing.T, pool *pgxpool.Pool) []routeGeom {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT s.ident || '-' || d.ident,
		       ST_Y(s.location::geometry), ST_X(s.location::geometry),
		       ST_Y(d.location::geometry), ST_X(d.location::geometry)
		FROM routes r
		JOIN airports s ON s.id = r.src_airport_id
		JOIN airports d ON d.id = r.dst_airport_id
		WHERE NOT r.codeshare`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []routeGeom
	for rows.Next() {
		var r routeGeom
		if err := rows.Scan(&r.name, &r.src.lat, &r.src.lon, &r.dst.lat, &r.dst.lon); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// Callsigns in static_small: the ICAO codes of airlines with non-codeshare
// routes (ELY, BAW, DLH, UAE) plus a 1-4 digit number, or SIM plus digits
// for "Unknown Charter", which has no ICAO code.
var fixtureCallsignRE = regexp.MustCompile(`^(?:(?:ELY|BAW|DLH|UAE)[0-9]{1,4}|SIM[0-9]+)$`)

// checkSimStates checks the per-state properties of §2 on rows.
func checkSimStates(t *testing.T, rows []posRow, box bbox, airports []point, routes []routeGeom) {
	t.Helper()
	if len(rows) == 0 {
		t.Fatal("no positions to check")
	}
	bad := 0
	report := func(format string, args ...any) {
		bad++
		if bad <= 20 {
			t.Errorf(format, args...)
		}
	}
	for _, r := range rows {
		if !box.contains(r.lat, r.lon) {
			report("%s: outside the polled bbox %s (spec: Fetch returns only aircraft inside area)", r, box)
		}
		if r.alt == nil || *r.alt < 0 || *r.alt > 11000 {
			report("%s: altitude must be in 0..11000 (spec §2)", r)
		}
		if r.callsign == nil || !fixtureCallsignRE.MatchString(*r.callsign) {
			report("%s: callsign must be a fixture airline ICAO code (ELY, BAW, DLH, UAE) + 1-4 digits, or SIM + digits", r)
		}
		if r.onGround {
			near := false
			for _, a := range airports {
				if distM(r.lat, r.lon, a.lat, a.lon) <= 3000 {
					near = true
					break
				}
			}
			if !near {
				report("%s: on_ground but not within 3 km of any airport", r)
			}
			if r.vel == nil || *r.vel != 0 {
				report("%s: on_ground means velocity 0", r)
			}
			if r.alt != nil && *r.alt != 0 {
				report("%s: on the ground the altitude is 0", r)
			}
			if r.hdg != nil || r.vr != nil {
				report("%s: on the ground heading and vertical rate are null", r)
			}
			continue
		}
		if r.vel == nil || *r.vel < 0 || r.hdg == nil || *r.hdg < 0 || *r.hdg >= 360 || r.vr == nil {
			report("%s: airborne needs velocity >= 0, heading in [0,360) and a vertical rate", r)
		}
		onRoute := false
		for _, rt := range routes {
			d := distM(rt.src.lat, rt.src.lon, rt.dst.lat, rt.dst.lon)
			if distM(rt.src.lat, rt.src.lon, r.lat, r.lon)+distM(r.lat, r.lon, rt.dst.lat, rt.dst.lon) <= d*1.01 {
				onRoute = true
				break
			}
		}
		if !onRoute {
			report("%s: airborne but not within the 1%% detour of any route's great circle", r)
		}
	}
	if bad > 20 {
		t.Errorf("... %d violations in total (of %d states)", bad, len(rows))
	}
}

// checkCruise checks the kinematics in cruise (§2): two states of one
// aircraft about 10 s apart, both at the cruise level, move at velocity_ms
// (within 5%) along heading_deg (within 5°). It returns the pairs checked.
func checkCruise(t *testing.T, rows []posRow) int {
	t.Helper()
	byAircraft := map[string][]posRow{}
	for _, r := range rows {
		byAircraft[r.icao24] = append(byAircraft[r.icao24], r)
	}
	cruising := isCruising
	pairs := 0
	for _, rs := range byAircraft {
		sort.Slice(rs, func(i, j int) bool { return rs[i].observedAt.Before(rs[j].observedAt) })
		for i := range rs {
			for j := i + 1; j < len(rs); j++ {
				dt := rs[j].observedAt.Sub(rs[i].observedAt).Seconds()
				if dt < 8 {
					continue
				}
				if dt > 12 {
					break
				}
				a, b := rs[i], rs[j]
				if !cruising(a) || !cruising(b) {
					break
				}
				pairs++
				speed := distM(a.lat, a.lon, b.lat, b.lon) / dt
				if math.Abs(speed-*a.vel) > 0.05**a.vel {
					t.Errorf("cruise %s -> %s: displacement/dt = %.1f m/s, velocity_ms = %.1f (spec: within 5%%)", a, b, speed, *a.vel)
				}
				brg := bearingDeg(a.lat, a.lon, b.lat, b.lon)
				if d := angleDiff(brg, *a.hdg); d > 5 {
					t.Errorf("cruise %s -> %s: displacement bearing %.1f°, heading_deg %.1f (spec: within 5°)", a, b, brg, *a.hdg)
				}
				break
			}
		}
	}
	return pairs
}

// TestLiveSimDeterminism runs the simulator twice, in two databases, with
// the same seed, and compares the states it produced for the same
// observed_at (spec §2: "a pure function of (seed, time, routes table)").
// Then it restarts one of them with another seed and expects another fleet.
func TestLiveSimDeterminism(t *testing.T) {
	poolA, dsnA := startDB(t, testdb.WithFixture("static_small"))
	poolB, dsnB := startDB(t, testdb.WithFixture("static_small"))
	env := []string{"LIVE_SIM_SEED=7", "LIVE_SIM_AIRCRAFT=40", "LIVE_BBOX=" + worldBBox}
	startPoller(t, dsnA, env...)
	pB := startPoller(t, dsnB, env...)

	// Wait for at least 3 observed_at values present in both databases.
	common := func() []time.Time {
		q := `SELECT DISTINCT observed_at FROM positions`
		times := func(pool *pgxpool.Pool) map[time.Time]bool {
			rows, err := pool.Query(context.Background(), q)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			m := map[time.Time]bool{}
			for rows.Next() {
				var ts time.Time
				if err := rows.Scan(&ts); err != nil {
					t.Fatal(err)
				}
				m[ts.UTC()] = true
			}
			return m
		}
		a, b := times(poolA), times(poolB)
		var out []time.Time
		for ts := range a {
			if b[ts] {
				out = append(out, ts)
			}
		}
		return out
	}
	var shared []time.Time
	pollUntil(t, 60*time.Second, "3 observed_at values stored by both pollers", func() bool {
		shared = common()
		return len(shared) >= 3
	}, func() string { return fmt.Sprintf("%d in common", len(shared)) })

	fleetA := map[string]bool{}
	for _, ts := range shared {
		a := loadPositions(t, poolA, "observed_at = $1", ts)
		b := loadPositions(t, poolB, "observed_at = $1", ts)
		if len(a) == 0 {
			t.Fatalf("no states at %v", ts)
		}
		if len(a) != len(b) {
			t.Errorf("observed_at %v: %d states in run A, %d in run B; same seed and time must give the same snapshot", ts, len(a), len(b))
			continue
		}
		for i := range a {
			fleetA[a[i].icao24] = true
			if a[i].icao24 != b[i].icao24 || !a[i].sameState(b[i]) {
				t.Errorf("same seed and time, different state:\n  A: %s\n  B: %s", a[i], b[i])
			}
		}
	}

	t.Run("different_seed_different_fleet", func(t *testing.T) {
		pB.stop(t)
		before := countRows(t, poolB, "SELECT coalesce(max(id), 0) FROM poll_runs")
		startPoller(t, dsnB, "LIVE_SIM_SEED=8", "LIVE_SIM_AIRCRAFT=40", "LIVE_BBOX="+worldBBox)
		pollUntil(t, 30*time.Second, "a poll by the seed-8 poller", func() bool {
			return countRows(t, poolB, "SELECT count(*) FROM poll_runs WHERE id > $1 AND status = 'ok'", before) > 0
		}, func() string { return "no new ok poll_runs row" })
		rows := loadPositions(t, poolB, "poll_run_id > $1", before)
		if len(rows) == 0 {
			t.Fatal("the seed-8 poll stored no positions")
		}
		same := 0
		for _, r := range rows {
			if fleetA[r.icao24] {
				same++
			}
		}
		if same == len(rows) {
			t.Errorf("seed 8 produced the same icao24 addresses as seed 7 (%d of %d); different seeds must give different fleets", same, len(rows))
		}
	})
}
