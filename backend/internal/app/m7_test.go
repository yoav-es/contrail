package app_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/app"
	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/poller"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestLiveReads checks the M7 SQL (track, history) and the hub wiring
// against a real database. The black-box stream tests live elsewhere.
func TestLiveReads(t *testing.T) {
	pool := testdb.Start(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := poller.RunRetention(ctx, pool, now, 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	// aaaaaa has opensky and adsblol positions; its newest current-state
	// row is adsblol, so the track is adsblol's.
	exec(`INSERT INTO positions (source, icao24, observed_at, poll_run_id, location, on_ground)
		SELECT 'opensky', 'aaaaaa', $1::timestamptz - make_interval(secs => i), 1, ST_MakePoint(34, 32)::geography, false
		FROM generate_series(1, 100) AS i`, now)
	exec(`INSERT INTO positions (source, icao24, observed_at, poll_run_id, location, baro_altitude_m, heading_deg, on_ground)
		VALUES ('adsblol', 'aaaaaa', $1::timestamptz - interval '10 min', 2, ST_MakePoint(34.5, 32.5)::geography, 3000, 359.96, false),
		       ('adsblol', 'aaaaaa', $1::timestamptz - interval '20 min', 2, ST_MakePoint(34.4, 32.4)::geography, 2000, 90, true),
		       ('adsblol', 'aaaaaa', $1::timestamptz - interval '3 h', 2, ST_MakePoint(34.4, 32.4)::geography, 2000, 90, true)`, now)
	exec(`INSERT INTO aircraft (source, icao24, callsign, first_seen, last_seen, location, on_ground)
		VALUES ('opensky', 'aaaaaa', 'OLD1', $1::timestamptz - interval '1 h', $1::timestamptz - interval '30 min', ST_MakePoint(34, 32)::geography, false),
		       ('adsblol', 'aaaaaa', 'ELY1', $1::timestamptz - interval '1 h', $1::timestamptz - interval '10 min', ST_MakePoint(34.5, 32.5)::geography, false)`, now)
	// Three polls, one older than an hour.
	exec(`INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count)
		VALUES ('replay', $1::timestamptz - interval '2 h', $1::timestamptz - interval '2 h', 'ok', 5),
		       ('replay', $1::timestamptz - interval '30 min', $1::timestamptz - interval '30 min', 'error', 0),
		       ('replay', $1::timestamptz - interval '1 min', $1::timestamptz - interval '1 min', 'ok', 7)`, now)

	a := api{h: app.NewHandler(pool, discardLogger(), app.WithClock(clock.NewFake(now)))}

	t.Run("track source, order, window", func(t *testing.T) {
		got := getJSON[model.LiveTrack](t, a, "/live/aircraft/AAAAAA/track")
		if got.ICAO24 != "aaaaaa" || got.Source != "adsblol" || *got.Callsign != "ELY1" || got.Truncated || len(got.Points) != 2 {
			t.Fatalf("%+v", got)
		}
		p0, p1 := got.Points[0], got.Points[1]
		if !p0.At.Equal(now.Add(-20*time.Minute)) || !p1.At.Equal(now.Add(-10*time.Minute)) ||
			*p1.HeadingDeg != 0 || *p1.AltitudeM != 3000 || !p0.OnGround || p1.Location.Lat != 32.5 {
			t.Fatalf("points %+v", got.Points)
		}
		if got := getJSON[model.LiveTrack](t, a, "/live/aircraft/aaaaaa/track?since_s=900"); len(got.Points) != 1 {
			t.Fatalf("since_s=900: %d points", len(got.Points))
		}
	})

	t.Run("track thinning keeps the last point", func(t *testing.T) {
		// bbbbbb has no current-state row: the source comes from positions.
		exec(`INSERT INTO positions (source, icao24, observed_at, poll_run_id, location, on_ground)
			SELECT 'opensky', 'bbbbbb', $1::timestamptz - make_interval(secs => i), 1, ST_MakePoint(1, 1)::geography, false
			FROM generate_series(1, 6001) AS i`, now)
		got := getJSON[model.LiveTrack](t, a, "/live/aircraft/bbbbbb/track")
		last := got.Points[len(got.Points)-1].At
		if got.Source != "opensky" || got.Callsign != nil || !got.Truncated || len(got.Points) != 3001 ||
			!last.Equal(now.Add(-time.Second)) || !got.Points[0].At.Equal(now.Add(-6001*time.Second)) {
			t.Fatalf("source %s truncated %v points %d last %s", got.Source, got.Truncated, len(got.Points), last)
		}
	})

	t.Run("track 404", func(t *testing.T) {
		wantProblem(t, a, "/live/aircraft/cccccc/track", http.StatusNotFound, "cccccc")
		wantProblem(t, a, "/live/aircraft/aaaaaa/track?since_s=60", http.StatusNotFound, "")
	})

	t.Run("history", func(t *testing.T) {
		got := getJSON[model.LiveHistory](t, a, "/live/history")
		if got.WindowS != 3600 || len(got.Items) != 2 || got.Items[0].Status != "error" || got.Items[1].Aircraft != 7 ||
			!got.Items[1].At.Equal(now.Add(-time.Minute)) || got.Items[0].Source != "replay" {
			t.Fatalf("%+v", got)
		}
		if got := getJSON[model.LiveHistory](t, a, "/live/history?window_s=86400"); len(got.Items) != 3 {
			t.Fatalf("24 h: %+v", got)
		}
	})

	t.Run("hub wiring", func(t *testing.T) { testHubWiring(t, pool) })
}

func testHubWiring(t *testing.T, pool *pgxpool.Pool) {
	ap, err := app.New(pool, discardLogger(), app.WithLiveStream(5, 5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ap.Start(ctx, discardLogger(), time.Minute)
	defer ap.Close()
	a := api{h: ap.Handler()}
	if got := getJSON[map[string]string](t, a, "/readyz"); got["status"] != "ready" {
		t.Fatalf("readyz %v", got)
	}
	got := getRaw(t, a, "/live/snapshot?max_age_s=900")
	if got["poll_id"] == nil || got["source"] != "replay" || got["simulated"] != true {
		t.Fatalf("snapshot %v", got)
	}
}
