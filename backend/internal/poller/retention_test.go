package poller

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

func TestPartitionNames(t *testing.T) {
	at := time.Date(2026, 12, 31, 23, 59, 0, 0, time.FixedZone("x", -3600)) // 2027-01-01 00:59 UTC
	if got := PartitionName(at); got != "positions_20270101" {
		t.Fatalf("PartitionName = %s", got)
	}
	d, ok := partitionDay("positions_20270101")
	if !ok || !d.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("partitionDay = %v %v", d, ok)
	}
	for _, bad := range []string{"positions_x", "positions_2027011", "other_20270101"} {
		if _, ok := partitionDay(bad); ok {
			t.Fatalf("partitionDay(%q) ok", bad)
		}
	}
}

func TestRetention(t *testing.T) {
	pool := testdb.Start(t)
	ctx := context.Background()
	keep := 48 * time.Hour
	clk := clock.NewFake(time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC))

	partitions := func() []string {
		t.Helper()
		names, err := listPartitions(ctx, pool)
		if err != nil {
			t.Fatal(err)
		}
		return names
	}

	// Startup: today and tomorrow.
	res, err := RunRetention(ctx, pool, clk.Now(), keep)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"positions_20261210", "positions_20261211"}
	if !slices.Equal(res.Created, want) || !slices.Equal(partitions(), want) || res.Partitions != 2 {
		t.Fatalf("first run: %+v, partitions %v", res, partitions())
	}

	// Idempotent: the same moment again changes nothing.
	res, err = RunRetention(ctx, pool, clk.Now(), keep)
	if err != nil || res.Changed() || res.Partitions != 2 {
		t.Fatalf("second run: %+v %v", res, err)
	}

	// The partitions really route rows: [day 00:00, next day 00:00) UTC.
	for _, ts := range []string{"2026-12-10 00:00:00+00", "2026-12-11 23:59:59.999+00"} {
		if _, err := pool.Exec(ctx, `INSERT INTO positions (source, icao24, observed_at, poll_run_id, location, on_ground)
			VALUES ('replay', 'abcdef', $1, 1, 'POINT(0 0)', true)`, ts); err != nil {
			t.Fatalf("insert at %s: %v", ts, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO positions (source, icao24, observed_at, poll_run_id, location, on_ground)
		VALUES ('replay', 'abcdef', '2026-12-12 00:00:00+00', 1, 'POINT(0 0)', true)`); err == nil {
		t.Fatal("insert for a day without partition succeeded")
	}

	// Old poll_runs and aircraft rows.
	if _, err := pool.Exec(ctx, `
		INSERT INTO poll_runs (source, started_at, finished_at, status) VALUES
		  ('replay', '2026-12-10 12:00+00', '2026-12-10 12:00+00', 'ok'),
		  ('replay', '2026-12-12 12:00+00', '2026-12-12 12:00+00', 'ok');
		INSERT INTO aircraft (source, icao24, first_seen, last_seen, location, on_ground) VALUES
		  ('replay', 'aaaaaa', '2026-12-10 12:00+00', '2026-12-10 12:00+00', 'POINT(0 0)', true),
		  ('replay', 'bbbbbb', '2026-12-10 12:00+00', '2026-12-12 12:00+00', 'POINT(0 0)', true)`); err != nil {
		t.Fatal(err)
	}

	// 12-13 01:00: cutoff 12-11 01:00. The 12-10 partition ends 12-11
	// 00:00, before the cutoff: dropped. 12-11 ends 12-12 00:00: kept.
	// 12-13 and 12-14 are created (12-12 was never polled).
	clk.Advance(60 * time.Hour)
	res, err = RunRetention(ctx, pool, clk.Now(), keep)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Created, []string{"positions_20261213", "positions_20261214"}) ||
		!slices.Equal(res.Dropped, []string{"positions_20261210"}) ||
		res.PollRunsDeleted != 1 || res.AircraftDeleted != 1 || res.Partitions != 3 {
		t.Fatalf("later run: %+v", res)
	}
	if got := partitions(); !slices.Equal(got, []string{"positions_20261211", "positions_20261213", "positions_20261214"}) {
		t.Fatalf("partitions %v", got)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM positions").Scan(&n); err != nil || n != 1 {
		t.Fatalf("positions left %d (%v): the 12-10 row goes with its partition", n, err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM aircraft WHERE icao24 = 'bbbbbb'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("recent aircraft deleted: %d %v", n, err)
	}

	// Idempotent again.
	if res, err = RunRetention(ctx, pool, clk.Now(), keep); err != nil || res.Changed() {
		t.Fatalf("repeat: %+v %v", res, err)
	}

	// A partition created by someone else with another name is left alone.
	if _, err := pool.Exec(ctx, `CREATE TABLE positions_archive PARTITION OF positions
		FOR VALUES FROM ('2020-01-01 00:00+00') TO ('2020-01-02 00:00+00')`); err != nil {
		t.Fatal(err)
	}
	clk.Advance(24 * time.Hour)
	if res, err = RunRetention(ctx, pool, clk.Now(), keep); err != nil || !slices.Contains(partitions(), "positions_archive") {
		t.Fatalf("archive: %+v %v %v", res, err, partitions())
	}
}
