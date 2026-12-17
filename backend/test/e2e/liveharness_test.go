package e2e

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Harness for the M5 tests (docs/specs/live-ingestion.md): run the poller
// binary, plus small geometry helpers for the simulator properties.

// worldBBox is LIVE_BBOX for the whole world.
const worldBBox = "-180,-90,180,90"

// pollerProc is a running poller process.
type pollerProc struct {
	metricsAddr string
	out         *syncBuffer
	cmd         *exec.Cmd
	exited      chan error
	stopped     bool
}

// startPoller runs the poller binary against dsn and waits until its metrics
// listener answers. Defaults: replay source, 1 s interval, 50 aircraft, the
// whole world, LOG_LEVEL=info, a free POLLER_METRICS_ADDR. Extra KEY=value
// entries in env override the defaults (exec uses the last duplicate), but
// POLLER_METRICS_ADDR is always the helper's own free address.
//
// The process is killed when the test ends; its output is logged if the
// test failed.
func startPoller(t *testing.T, dsn string, env ...string) *pollerProc {
	t.Helper()
	bin := requireBinary(t, "poller")
	p := &pollerProc{metricsAddr: freeAddr(t), out: &syncBuffer{}, exited: make(chan error, 1)}

	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(),
		"DATABASE_URL="+dsn,
		"LOG_LEVEL=info",
		"LIVE_SOURCE=replay",
		"LIVE_POLL_INTERVAL=1s",
		"LIVE_SIM_AIRCRAFT=50",
		"LIVE_BBOX="+worldBBox,
		// Never the default data/live/recordings under the test's
		// directory (M6, live-sources.md §7).
		"LIVE_RECORD_DIR="+t.TempDir(),
		// The api's listeners are off unless a test asks for them; the
		// poller has none besides metrics.
		"METRICS_ADDR=",
	)
	cmd.Env = append(cmd.Env, env...)
	cmd.Env = append(cmd.Env, "POLLER_METRICS_ADDR="+p.metricsAddr)
	cmd.Stdout = p.out
	cmd.Stderr = p.out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start poller: %v", err)
	}
	p.cmd = cmd
	go func() { p.exited <- cmd.Wait() }()

	t.Cleanup(func() {
		p.stop(t)
		if t.Failed() {
			t.Logf("poller (%s) output:\n%s", p.metricsAddr, p.out.String())
		}
	})

	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	for {
		select {
		case err := <-p.exited:
			p.stopped = true
			t.Fatalf("poller exited before its metrics listener answered: %v\n%s", err, p.out.String())
		default:
		}
		resp, err := client.Get("http://" + p.metricsAddr + "/metrics")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return p
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("poller metrics not up within 30s (last error: %v)\n%s", err, p.out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// stop kills the poller and waits for it to exit. Killing closes its
// database connections, which releases the advisory lock server-side.
// (Windows has no SIGTERM, so graceful shutdown is not tested here.)
func (p *pollerProc) stop(t *testing.T) {
	t.Helper()
	if p.stopped {
		return
	}
	p.stopped = true
	_ = p.cmd.Process.Kill()
	select {
	case err := <-p.exited:
		_ = err // a killed process always reports an error ("signal: killed")
	case <-time.After(10 * time.Second):
		t.Errorf("poller process did not exit after kill")
	}
}

// runPoller runs the poller and waits (at most 30 s) for it to exit by
// itself, for configurations that must fail at startup.
func runPoller(t *testing.T, dsn string, env ...string) runResult {
	t.Helper()
	bin := requireBinary(t, "poller")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out syncBuffer
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = append(os.Environ(),
		"DATABASE_URL="+dsn,
		"LOG_LEVEL=info",
		"LIVE_POLL_INTERVAL=1s",
		"LIVE_SIM_AIRCRAFT=10",
		"LIVE_RECORD_DIR="+t.TempDir(),
		"POLLER_METRICS_ADDR="+freeAddr(t),
	)
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	res := runResult{stdout: out.String()}
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		t.Fatalf("poller did not exit within 30s\n%s", res)
	case err == nil:
	case errors.As(err, &exitErr):
		res.code = exitErr.ExitCode()
	default:
		t.Fatalf("run poller: %v\n%s", err, res)
	}
	return res
}

// metric returns the single sample name{want}, or ok=false.
func metric(samples []sample, name string, want map[string]string) (float64, bool) {
	got := find(samples, name, want)
	if len(got) != 1 {
		return 0, false
	}
	return got[0].value, true
}

// countRows runs a count query (any SQL returning one bigint).
func countRows(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// partitions lists the positions partitions as name -> bound expression,
// with the bounds rendered in UTC.
func partitions(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	// pg_get_expr renders timestamptz bounds in the session time zone.
	if _, err := conn.Exec(ctx, "SET TimeZone = 'UTC'"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.Exec(ctx, "RESET TimeZone") }()
	rows, err := conn.Query(ctx, `
		SELECT c.relname, pg_get_expr(c.relpartbound, c.oid)
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_class p ON p.oid = i.inhparent
		WHERE p.relname = 'positions'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, bound string
		if err := rows.Scan(&name, &bound); err != nil {
			t.Fatal(err)
		}
		out[name] = bound
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// dbDay returns the database's current UTC day plus offset days, as a time
// at 00:00 UTC.
func dbDay(t *testing.T, pool *pgxpool.Pool, offset int) time.Time {
	t.Helper()
	var now time.Time
	if err := pool.QueryRow(context.Background(), "SELECT now()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), now.Day()+offset, 0, 0, 0, 0, time.UTC)
}

// partitionName is positions_YYYYMMDD for day.
func partitionName(day time.Time) string { return "positions_" + day.Format("20060102") }

// partitionBound is the bound expression PostgreSQL shows for a daily
// partition of day (session time zone UTC).
func partitionBound(day time.Time) string {
	f := func(d time.Time) string { return "'" + d.Format("2006-01-02") + " 00:00:00+00'" }
	return "FOR VALUES FROM (" + f(day) + ") TO (" + f(day.AddDate(0, 0, 1)) + ")"
}

// --- Geometry (spherical Earth; the spec's checks have 1-5% slack) ---

const earthRadiusM = 6371008.8

func rad(d float64) float64 { return d * math.Pi / 180 }

// distM is the great-circle distance in metres (haversine).
func distM(lat1, lon1, lat2, lon2 float64) float64 {
	p1, p2 := rad(lat1), rad(lat2)
	dp, dl := p2-p1, rad(lon2-lon1)
	h := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * earthRadiusM * math.Asin(math.Min(1, math.Sqrt(h)))
}

// bearingDeg is the initial great-circle bearing from point 1 to point 2,
// in [0, 360).
func bearingDeg(lat1, lon1, lat2, lon2 float64) float64 {
	p1, p2 := rad(lat1), rad(lat2)
	dl := rad(lon2 - lon1)
	y := math.Sin(dl) * math.Cos(p2)
	x := math.Cos(p1)*math.Sin(p2) - math.Sin(p1)*math.Cos(p2)*math.Cos(dl)
	b := math.Atan2(y, x) * 180 / math.Pi
	return math.Mod(b+360, 360)
}

// angleDiff is the absolute difference of two bearings, in [0, 180].
func angleDiff(a, b float64) float64 {
	d := math.Mod(math.Abs(a-b), 360)
	if d > 180 {
		d = 360 - d
	}
	return d
}

// bbox is minLon,minLat,maxLon,maxLat.
type bbox struct{ minLon, minLat, maxLon, maxLat float64 }

func (b bbox) contains(lat, lon float64) bool {
	return lon >= b.minLon && lon <= b.maxLon && lat >= b.minLat && lat <= b.maxLat
}

func (b bbox) String() string {
	return strings.Join([]string{ftoa(b.minLon), ftoa(b.minLat), ftoa(b.maxLon), ftoa(b.maxLat)}, ",")
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
