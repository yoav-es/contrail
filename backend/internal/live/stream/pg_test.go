package stream

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/metrics"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// commitPoll writes what a successful poll writes (a poll_runs row and
// aircraft rows) and notifies, in one transaction like the poller.
func commitPoll(t *testing.T, pool *pgxpool.Pool, at time.Time, icaos ...string) int64 {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count)
		VALUES ('replay', $1, $1, 'ok', $2) RETURNING id`, at, len(icaos)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, icao := range icaos {
		if _, err := tx.Exec(ctx, `
			INSERT INTO aircraft (source, icao24, callsign, first_seen, last_seen, location, baro_altitude_m, heading_deg, on_ground)
			VALUES ('replay', $1, 'ELY1', $2, $2, ST_MakePoint(34.8, 32.1)::geography, 10000, 359.97, false)
			ON CONFLICT (source, icao24) DO UPDATE SET last_seen = excluded.last_seen`, icao, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, "SELECT pg_notify('positions', $1::bigint::text)", id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestHubWithPostgres(t *testing.T) {
	pool := testdb.Start(t)
	ctx := context.Background()
	m := metrics.New()
	hub := New(Config{Metrics: m}, PGReader{DB: pool}, PGListener{
		Connect: func(ctx context.Context) (*pgx.Conn, error) {
			return pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
		},
	})
	hub.Start(ctx)
	t.Cleanup(hub.Close)

	// Empty database: an empty picture, poll_id null.
	p := hub.Picture()
	if p.PollID() != nil || p.Status().State != "no_data" || len(p.Snapshot(Filter{BBox: live.World, MaxAgeS: 900}).Items) != 0 {
		t.Fatalf("empty picture: %+v", p.Snapshot(Filter{BBox: live.World, MaxAgeS: 900}))
	}
	sub, _, err := hub.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// A poll commits: the picture arrives, with the poll's id.
	now := time.Now().UTC().Truncate(time.Second)
	id := commitPoll(t, pool, now, "aaaaaa", "bbbbbb")
	p = recv(t, sub)
	snap := p.Snapshot(Filter{BBox: live.World, MaxAgeS: 900})
	if *p.PollID() != id || *snap.Source != "replay" || !snap.Simulated || len(snap.Items) != 2 ||
		p.Status().State != "live" || p.Status().Aircraft != 2 {
		t.Fatalf("after poll: %+v status %+v", snap, p.Status())
	}
	if a := snap.Items[0]; a.ICAO24 != "aaaaaa" || *a.HeadingDeg != 0 || *a.Callsign != "ELY1" || a.Location.Lat != 32.1 {
		t.Fatalf("aircraft %+v", a)
	}

	// Kill the LISTEN connection: the hub reconnects, refreshes, and
	// notifications flow again.
	var killed bool
	if err := pool.QueryRow(ctx, `
		SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE query = 'LISTEN positions' AND pid <> pg_backend_pid()`).Scan(&killed); err != nil || !killed {
		t.Fatalf("terminate: %v %v", killed, err)
	}
	recv(t, sub) // the refresh after the reconnect (1 s backoff)
	if metric(t, m, "contrail_live_stream_listen_reconnects_total") != 1 {
		t.Fatal("reconnect not counted")
	}
	id = commitPoll(t, pool, now.Add(time.Second), "cccccc")
	if p := recv(t, sub); *p.PollID() != id || len(p.Snapshot(Filter{BBox: live.World, MaxAgeS: 900}).Items) != 3 {
		t.Fatalf("after reconnect: poll %v", p.PollID())
	}
}

func TestPictureLimit(t *testing.T) {
	pool := testdb.Start(t)
	ctx := context.Background()
	now := time.Now().UTC()
	// 10,001 aircraft; the oldest is 20 s older than the rest.
	if _, err := pool.Exec(ctx, `
		INSERT INTO aircraft (source, icao24, first_seen, last_seen, location, on_ground)
		SELECT 'replay', lpad(to_hex(i), 6, '0'), $1::timestamptz, $1::timestamptz - CASE WHEN i = 1 THEN interval '20 s' ELSE interval '0' END,
		       ST_MakePoint(0, 0)::geography, false
		FROM generate_series(1, 10001) AS i`, now); err != nil {
		t.Fatal(err)
	}
	p, err := PGReader{DB: pool}.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snap := p.Snapshot(Filter{BBox: live.World, MaxAgeS: 900})
	if !snap.Truncated || len(snap.Items) != live.PictureLimit || snap.Items[0].ICAO24 != "000002" {
		t.Fatalf("truncated %v, %d items, first %s", snap.Truncated, len(snap.Items), snap.Items[0].ICAO24)
	}
}
