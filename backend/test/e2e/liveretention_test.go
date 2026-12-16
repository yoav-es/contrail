package e2e

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestLiveRetention stages old partitions and rows, starts the poller with
// LIVE_RETENTION=48h, and checks the startup retention run (spec §4): old
// partitions and rows go, recent ones stay, today and tomorrow exist, and a
// second run changes nothing.
func TestLiveRetention(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ctx := context.Background()

	old, yesterday := dbDay(t, pool, -5), dbDay(t, pool, -1)
	for _, d := range []time.Time{old, yesterday} {
		sql := fmt.Sprintf(`CREATE TABLE %s PARTITION OF positions
			FOR VALUES FROM ('%s 00:00:00+00') TO ('%s 00:00:00+00')`,
			partitionName(d), d.Format("2006-01-02"), d.AddDate(0, 0, 1).Format("2006-01-02"))
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("create partition: %v", err)
		}
	}
	stage := []string{
		// A position in each staged partition.
		fmt.Sprintf(`INSERT INTO positions (source, icao24, observed_at, poll_run_id, location, on_ground)
			VALUES ('test', 'abc001', '%s 12:00:00+00', 1, ST_MakePoint(34.8, 32.0)::geography, false),
			       ('test', 'abc001', '%s 12:00:00+00', 2, ST_MakePoint(34.8, 32.0)::geography, false)`,
			old.Format("2006-01-02"), yesterday.Format("2006-01-02")),
		// poll_runs: 5 days old (goes), 24 h and 1 h old (stay).
		`INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count)
			VALUES ('test', now() - interval '5 days', now() - interval '5 days', 'ok', 1),
			       ('test', now() - interval '24 hours', now() - interval '24 hours', 'ok', 1),
			       ('test', now() - interval '1 hour', now() - interval '1 hour', 'error', 0)`,
		// aircraft: last seen 5 days ago (goes) and 1 h ago (stays).
		`INSERT INTO aircraft (source, icao24, first_seen, last_seen, location, on_ground)
			VALUES ('test', 'abc001', now() - interval '6 days', now() - interval '5 days', ST_MakePoint(34.8, 32.0)::geography, false),
			       ('test', 'abc002', now() - interval '2 hours', now() - interval '1 hour', ST_MakePoint(34.8, 32.0)::geography, false)`,
	}
	for _, sql := range stage {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("stage: %v", err)
		}
	}

	env := []string{"LIVE_RETENTION=48h", "LIVE_SIM_AIRCRAFT=10"}
	// waitPoll starts a poller and waits for its first poll; retention runs
	// at startup, before the first poll.
	waitPoll := func(t *testing.T) *pollerProc {
		before := countRows(t, pool, "SELECT count(*) FROM poll_runs WHERE source = 'replay'")
		p := startPoller(t, dsn, env...)
		pollUntil(t, 30*time.Second, "a poll after startup retention", func() bool {
			return countRows(t, pool, "SELECT count(*) FROM poll_runs WHERE source = 'replay'") > before
		}, func() string { return "no new replay poll_runs row" })
		return p
	}

	today, tomorrow := dbDay(t, pool, 0), dbDay(t, pool, 1)
	want := map[string]string{
		partitionName(yesterday): partitionBound(yesterday),
		partitionName(today):     partitionBound(today),
		partitionName(tomorrow):  partitionBound(tomorrow),
	}
	checkParts := func(t *testing.T) map[string]string {
		t.Helper()
		got := partitions(t, pool)
		if len(got) != len(want) {
			t.Errorf("partitions %v, want exactly %v", got, want)
		}
		for name, bound := range want {
			if got[name] != bound {
				t.Errorf("partition %s: bound %q, want %q (all: %v)", name, got[name], bound, got)
			}
		}
		if _, ok := got[partitionName(old)]; ok {
			t.Errorf("partition %s (5 days old) not dropped with LIVE_RETENTION=48h", partitionName(old))
		}
		return got
	}

	p := waitPoll(t)
	t.Run("first_run", func(t *testing.T) {
		checkParts(t)
		if n := countRows(t, pool, "SELECT count(*) FROM positions WHERE source = 'test'"); n != 1 {
			t.Errorf("%d staged positions left, want 1 (yesterday's; the 5-day-old one goes with its partition)", n)
		}
		if n := countRows(t, pool, "SELECT count(*) FROM poll_runs WHERE source = 'test' AND started_at < now() - interval '48 hours'"); n != 0 {
			t.Errorf("%d poll_runs rows older than 48h left", n)
		}
		if n := countRows(t, pool, "SELECT count(*) FROM poll_runs WHERE source = 'test'"); n != 2 {
			t.Errorf("%d recent staged poll_runs rows, want 2 (24 h and 1 h old stay)", n)
		}
		if n := countRows(t, pool, "SELECT count(*) FROM aircraft WHERE source = 'test' AND icao24 = 'abc001'"); n != 0 {
			t.Error("aircraft last seen 5 days ago not deleted")
		}
		if n := countRows(t, pool, "SELECT count(*) FROM aircraft WHERE source = 'test' AND icao24 = 'abc002'"); n != 1 {
			t.Error("aircraft last seen 1 h ago deleted; it is within the retention")
		}
		s := scrape(t, p.metricsAddr)
		if v, ok := metric(s, "contrail_poller_partitions", nil); !ok || int(v) != len(want) {
			t.Errorf("contrail_poller_partitions = %v (present %v), want %d", v, ok, len(want))
		}
	})

	t.Run("second_run_is_idempotent", func(t *testing.T) {
		p.stop(t)
		before := partitions(t, pool)
		testRows := countRows(t, pool, "SELECT count(*) FROM poll_runs WHERE source = 'test'")
		waitPoll(t)
		after := checkParts(t)
		if fmt.Sprint(before) != fmt.Sprint(after) {
			t.Errorf("second run changed the partitions:\n before %v\n after  %v", before, after)
		}
		if n := countRows(t, pool, "SELECT count(*) FROM poll_runs WHERE source = 'test'"); n != testRows {
			t.Errorf("second run changed the staged poll_runs: %d -> %d", testRows, n)
		}
	})
}
