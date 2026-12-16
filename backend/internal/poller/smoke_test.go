package poller_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/app"
	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/poller"
	"github.com/yoav-es/contrail/backend/internal/store"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// The whole live path on the static_small fixture: the simulator feeds the
// poller loop for a few fake-clock ticks, then the API reads the result.
func TestSmokeLiveIngestion(t *testing.T) {
	pool := testdb.Start(t, testdb.WithFixture("static_small"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	t0 := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	clk := clock.NewFake(t0)
	box := live.BBox{MinLon: -25, MinLat: 10, MaxLon: 65, MaxLat: 72} // the default LIVE_BBOX
	src := live.NewReplay(live.SimConfig{Seed: 1, Aircraft: 300, Clock: clk}, live.LoadRoutes(store.New(pool)))

	reports := make(chan poller.Report, 1)
	p := poller.New(pool, poller.Config{
		Source: src, BBox: box, Retention: 48 * time.Hour, FetchTimeout: 10 * time.Second,
		Pacing: poller.Pacing{Interval: 30 * time.Second, MaxBackoff: 10 * time.Minute, CreditsPerPoll: 4},
		Clock:  clk, Metrics: poller.NewMetrics("replay"), Log: log,
		AfterPoll: func(r poller.Report) { reports <- r },
	})
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	const ticks = 4
	var last poller.Report
	for i := range ticks {
		select {
		case last = <-reports:
		case <-time.After(30 * time.Second):
			t.Fatalf("tick %d: no poll", i)
		}
		if last.Status != poller.StatusOK || last.Positions == 0 || last.Delay != 30*time.Second {
			t.Fatalf("tick %d: %+v", i, last)
		}
		if i < ticks-1 {
			clk.Advance(last.Delay)
		}
	}

	// Graceful shutdown: Run returns nil promptly.
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop within 5 s")
	}

	bg := context.Background()
	// poll_runs: one ok row per tick, aircraft_count = positions written.
	rows, err := pool.Query(bg, `
		SELECT r.aircraft_count, (SELECT count(*) FROM positions p WHERE p.poll_run_id = r.id)
		FROM poll_runs r WHERE r.status = 'ok' ORDER BY r.id`)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		var ac, pos int64
		if err := rows.Scan(&ac, &pos); err != nil {
			t.Fatal(err)
		}
		if ac != pos || ac == 0 {
			t.Fatalf("poll run: aircraft_count %d, positions %d", ac, pos)
		}
		n++
	}
	if rows.Err() != nil || n != ticks {
		t.Fatalf("%d ok poll runs, want %d (%v)", n, ticks, rows.Err())
	}
	if c := countRows(t, pool, "SELECT count(*) FROM poll_runs WHERE status <> 'ok'"); c != 0 {
		t.Fatalf("%d failed polls", c)
	}
	if c := countRows(t, pool, "SELECT count(*) FROM aircraft WHERE last_seen = $1", clk.Now()); c != last.Positions {
		t.Fatalf("aircraft seen in the last poll %d, last poll wrote %d", c, last.Positions)
	}
	if c := countRows(t, pool, "SELECT count(*) FROM pg_inherits WHERE inhparent = 'positions'::regclass"); c != 2 {
		t.Fatalf("%d partitions, want today and tomorrow", c)
	}

	// The API, in-process, with the same fake clock.
	h := app.NewHandler(pool, log, app.WithClock(clk))
	clk.Advance(5 * time.Second)

	var st struct {
		State            string
		Source           *string
		Simulated        bool
		LastPollAt       *time.Time `json:"last_poll_at"`
		LastSuccessAt    *time.Time `json:"last_success_at"`
		StalenessS       *int64     `json:"staleness_s"`
		Aircraft         int64
		PollsLastHour    int64 `json:"polls_last_hour"`
		FailuresLastHour int64 `json:"failures_last_hour"`
	}
	getJSON(t, h, "/live/status", &st)
	if st.State != "live" || st.Source == nil || *st.Source != "replay" || !st.Simulated ||
		st.StalenessS == nil || *st.StalenessS != 5 || st.Aircraft != last.Positions ||
		st.PollsLastHour != ticks || st.FailuresLastHour != 0 || st.LastSuccessAt == nil || st.LastPollAt == nil {
		t.Fatalf("status %+v", st)
	}

	type aircraft struct {
		ICAO24   string `json:"icao24"`
		Source   string
		Callsign *string
		Location struct{ Lat, Lon float64 }
		OnGround bool  `json:"on_ground"`
		AgeS     int64 `json:"age_s"`
	}
	var list struct {
		AsOf      time.Time `json:"as_of"`
		Truncated bool
		Items     []aircraft
	}
	getJSON(t, h, "/live/aircraft", &list)
	if list.Truncated || int64(len(list.Items)) != last.Positions || !list.AsOf.Equal(clk.Now()) {
		t.Fatalf("aircraft: %d items (want %d), truncated %v, as_of %v", len(list.Items), last.Positions, list.Truncated, list.AsOf)
	}
	if !sort.SliceIsSorted(list.Items, func(i, j int) bool { return list.Items[i].ICAO24 < list.Items[j].ICAO24 }) {
		t.Fatal("not ordered by icao24")
	}
	for _, a := range list.Items {
		if a.Source != "replay" || a.AgeS != 5 || a.Callsign == nil || !box.Contains(a.Location.Lat, a.Location.Lon) {
			t.Fatalf("item %+v", a)
		}
	}

	// A small box around Tel Aviv uses the index path; a limit truncates.
	getJSON(t, h, "/live/aircraft?bbox=34,31,36,33", &list)
	for _, a := range list.Items {
		if a.Location.Lat < 31 || a.Location.Lat > 33 || a.Location.Lon < 34 || a.Location.Lon > 36 {
			t.Fatalf("outside box: %+v", a)
		}
	}
	if len(list.Items) == 0 {
		t.Fatal("no aircraft around TLV, the fixture's hub")
	}
	getJSON(t, h, "/live/aircraft?limit=1", &list)
	if len(list.Items) != 1 || !list.Truncated {
		t.Fatalf("limit=1: %d items, truncated %v", len(list.Items), list.Truncated)
	}

	// Staleness thresholds: delayed after 180 s, down after 900 s, and
	// max_age_s hides aircraft not seen recently.
	clk.Advance(200 * time.Second)
	getJSON(t, h, "/live/status", &st)
	if st.State != "delayed" {
		t.Fatalf("after 205 s: %s", st.State)
	}
	getJSON(t, h, "/live/aircraft", &list)
	if len(list.Items) != 0 {
		t.Fatalf("max_age_s=120 still shows %d aircraft last seen 205 s ago", len(list.Items))
	}
	getJSON(t, h, "/live/aircraft?max_age_s=300", &list)
	if int64(len(list.Items)) != last.Positions || list.Items[0].AgeS != 205 {
		t.Fatalf("max_age_s=300: %d items", len(list.Items))
	}
	clk.Advance(700 * time.Second)
	getJSON(t, h, "/live/status", &st)
	if st.State != "down" {
		t.Fatalf("after 905 s: %s", st.State)
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func getJSON(t *testing.T, h http.Handler, path string, v any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("ETag") != "" {
		t.Fatalf("GET %s: %d, Cache-Control %q, ETag %q: %s", path, rec.Code,
			rec.Header().Get("Cache-Control"), rec.Header().Get("ETag"), rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
}
