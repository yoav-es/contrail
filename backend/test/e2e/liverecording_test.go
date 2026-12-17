package e2e

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// Recorded replay (docs/specs/live-sources.md §6): LIVE_RECORD=true writes
// hourly gzip NDJSON files, and LIVE_SOURCE=recorded plays them back.

// recordedSnapshot is one recorded line, decoded loosely so the test can
// check the field names themselves.
type recordedSnapshot struct {
	ObservedAt string           `json:"observed_at"`
	States     []map[string]any `json:"states"`
}

// stateKeys are the snake_case names of live.State's fields, without
// privacy (spec §6).
var stateKeys = []string{
	"icao24", "callsign", "origin_country", "lat", "lon",
	"baro_altitude_m", "velocity_ms", "heading_deg", "vertical_rate_ms",
	"on_ground", "observed_at",
}

// readMembers reads a multi-member gzip file one member at a time and
// returns each member's decompressed bytes.
func readMembers(t *testing.T, path string) [][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReader(f)
	zr, err := gzip.NewReader(br)
	if err != nil {
		t.Fatalf("%s: not gzip: %v", path, err)
	}
	var out [][]byte
	for {
		zr.Multistream(false) // stop at the end of each member
		b, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("%s: member %d: %v", path, len(out)+1, err)
		}
		out = append(out, b)
		if err := zr.Reset(br); err != nil {
			if errors.Is(err, io.EOF) {
				return out
			}
			t.Fatalf("%s: after member %d: %v", path, len(out), err)
		}
	}
}

// gzipMembers writes each line as its own gzip member (the recorder's
// format) to path.
func gzipMembers(t *testing.T, path string, lines ...string) {
	t.Helper()
	var buf bytes.Buffer
	for _, l := range lines {
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write([]byte(l + "\n")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestLiveRecording records an adsblol run, checks the files, then plays
// them back with LIVE_SOURCE=recorded in a fresh database (across a
// restart, spec §10).
func TestLiveRecording(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	ad := newFakeADSBLol(t)
	ad.aircraft = adsbAircraft
	optout := writeOptOut(t, adOptOut+"\n")
	// The directory does not exist yet: the poller creates it.
	recDir := filepath.Join(t.TempDir(), "live", "recordings")

	recEnv := append(providerEnv(nil, ad),
		"LIVE_SOURCE=adsblol",
		"LIVE_BBOX="+adsbBox.String(),
		"LIVE_ADSBLOL_DAILY_REQUESTS=1000000",
		"LIVE_OPTOUT_FILE="+optout,
		"LIVE_RECORD=true",
		"LIVE_RECORD_DIR="+recDir,
	)
	p := startPoller(t, dsn, recEnv...)
	runs := waitPollRuns(t, pool, 0, "ok", 3, 45*time.Second)
	okRuns := 0
	for _, r := range runs {
		if r.status == "ok" {
			okRuns++
		}
	}
	var s []sample
	pollUntil(t, 10*time.Second, "recorded_snapshots_total{result=ok} >= ok polls", func() bool {
		s = scrape(t, p.metricsAddr)
		v, ok := metric(s, "contrail_poller_recorded_snapshots_total", map[string]string{"result": "ok"})
		return ok && v >= float64(okRuns)
	}, func() string { return dumpSeries(s, "contrail_poller_recorded_snapshots_total") })
	if v, ok := metric(s, "contrail_poller_recorded_snapshots_total", map[string]string{"result": "error"}); ok && v != 0 {
		t.Errorf("recorded_snapshots_total{result=error} = %v, want 0", v)
	}
	p.stop(t)
	okRuns = 0
	for _, r := range loadPollRuns(t, pool, 0) {
		if r.status == "ok" {
			okRuns++
		}
	}

	t.Run("files", func(t *testing.T) {
		entries, err := os.ReadDir(recDir)
		if err != nil {
			t.Fatalf("LIVE_RECORD_DIR %s: %v (it is created if missing)", recDir, err)
		}
		nameRE := regexp.MustCompile(`^adsblol-(\d{8})T(\d{2})\.ndjson\.gz$`)
		members, withFull := 0, 0
		for _, e := range entries {
			m := nameRE.FindStringSubmatch(e.Name())
			if m == nil {
				t.Errorf("file %q: want {source}-YYYYMMDDTHH.ndjson.gz", e.Name())
				continue
			}
			for i, b := range readMembers(t, filepath.Join(recDir, e.Name())) {
				members++
				line := strings.TrimSuffix(string(b), "\n")
				if line == "" || strings.Contains(line, "\n") {
					t.Errorf("%s member %d: want exactly one JSON line, got %q", e.Name(), i+1, b)
					continue
				}
				var rec recordedSnapshot
				dec := json.NewDecoder(strings.NewReader(line))
				if err := dec.Decode(&rec); err != nil {
					t.Errorf("%s member %d: %v", e.Name(), i+1, err)
					continue
				}
				at, err := time.Parse(time.RFC3339, rec.ObservedAt)
				if err != nil {
					t.Errorf("%s member %d: observed_at %q is not RFC 3339", e.Name(), i+1, rec.ObservedAt)
					continue
				}
				if hour := at.UTC().Format("20060102T15"); hour != m[1]+"T"+m[2] {
					t.Errorf("%s holds a snapshot observed at %v; the file is per UTC hour of observed_at", e.Name(), at)
				}
				for _, st := range rec.States {
					for k := range st {
						if !slices.Contains(stateKeys, k) {
							t.Errorf("%s: state key %q; want the snake_case State fields %v, no privacy", e.Name(), k, stateKeys)
						}
					}
					icao, _ := st["icao24"].(string)
					if !slices.Contains(adsbKept, icao) {
						t.Errorf("%s: recorded state %q; only stored aircraft are recorded (after the privacy filter)", e.Name(), icao)
					}
					if icao == adFull {
						withFull++
					}
				}
			}
		}
		if members < okRuns {
			t.Errorf("%d recorded snapshots for %d ok polls; every poll is recorded", members, okRuns)
		}
		if withFull == 0 {
			t.Error("no recorded snapshot contains " + adFull)
		}
	})

	t.Run("playback_after_restart", func(t *testing.T) {
		pool2, dsn2 := startDB(t, testdb.WithFixture("static_small"))
		lists := newFakeADSBLol(t)
		// LIVE_RECORDING defaults to LIVE_RECORD_DIR.
		q := startPoller(t, dsn2, append(providerEnv(nil, lists),
			"LIVE_SOURCE=recorded",
			"LIVE_BBOX="+adsbBox.String(),
			"LIVE_RECORD_DIR="+recDir,
		)...)
		runs := waitPollRuns(t, pool2, 0, "ok", 2, 45*time.Second)
		for _, r := range runs {
			if r.source != "recorded" || r.credits != nil {
				t.Errorf("poll_runs %d: source %q credits %v, want recorded with null credits", r.id, r.source, r.credits)
			}
		}
		rows := loadPositions(t, pool2, "")
		if len(rows) == 0 {
			t.Fatal("playback stored no positions")
		}
		now := time.Now()
		for _, r := range rows {
			if !slices.Contains(adsbKept, r.icao24) {
				t.Errorf("playback stored %s, which was never recorded", r.icao24)
			}
			// Shifted to now: the recorded states were at most a few
			// seconds old.
			if d := now.Sub(r.observedAt); d < -5*time.Second || d > 90*time.Second {
				t.Errorf("playback row %s observed_at %v, %v before now; times move to now", r.icao24, r.observedAt, d)
			}
		}
		if _, ls, _ := lists.snapshot(); len(ls) != 0 {
			t.Errorf("recorded fetched %d privacy lists; recordings are filtered when recorded", len(ls))
		}
		s := scrape(t, q.metricsAddr)
		if got := find(s, "contrail_poller_credits_remaining", map[string]string{"source": "recorded"}); len(got) != 0 {
			t.Errorf("credits_remaining{source=recorded} set (%v); recorded has no credits", got)
		}
		a := newAPI(startAPI(t, dsn2))
		var st liveStatus
		a.ok(t, "/live/status", "/live/status", &st)
		if st.Source == nil || *st.Source != "recorded" || !st.Simulated {
			t.Errorf("/live/status = %+v; want source recorded, simulated true", st)
		}
	})
}

// TestLiveRecordedPlayback plays a hand-made recording (spec §6): the loop
// position, the time shift, duplicate timestamps, bbox filtering and the
// opt-out file.
func TestLiveRecordedPlayback(t *testing.T) {
	pool, dsn := startDB(t, testdb.WithFixture("static_small"))
	box := bbox{minLon: 10, minLat: 45, maxLon: 12, maxLat: 47}
	const (
		moving   = "abe001" // inside, lat 46 + 0.001 k in record k, 4 s older than its record
		outside  = "abe002" // outside the box
		parked   = "abe003" // inside, on the ground, same time as its record
		optedOut = "abe004" // inside, in the opt-out file
	)
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	record := func(at time.Time, lat float64) string {
		ts := func(x time.Time) string { return x.Format(time.RFC3339) }
		b, err := json.Marshal(map[string]any{
			"observed_at": ts(at),
			"states": []map[string]any{
				{"icao24": moving, "callsign": "DUM303", "origin_country": "Testland", "lat": lat, "lon": 11.0,
					"baro_altitude_m": 9000.0, "velocity_ms": 200.0, "heading_deg": 45.0, "vertical_rate_ms": 0.0,
					"on_ground": false, "observed_at": ts(at.Add(-4 * time.Second))},
				{"icao24": outside, "callsign": "DUM304", "origin_country": "Testland", "lat": 50.0, "lon": 11.0,
					"on_ground": false, "observed_at": ts(at)},
				{"icao24": parked, "callsign": "", "origin_country": "", "lat": 45.5, "lon": 10.5,
					"baro_altitude_m": nil, "velocity_ms": 0.0, "heading_deg": nil, "vertical_rate_ms": nil,
					"on_ground": true, "observed_at": ts(at)},
				{"icao24": optedOut, "callsign": "DUM305", "origin_country": "Testland", "lat": 46.5, "lon": 11.5,
					"on_ground": false, "observed_at": ts(at)},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// Records at t0, t0+10 s, t0+20 s: median gap 10 s, so the period is
	// 20 + 10 = 30 s. The second t0+10 s record is a duplicate: the first
	// one is kept, so lat 46.999 never plays.
	file := filepath.Join(t.TempDir(), "dummy-20260101T10.ndjson.gz")
	gzipMembers(t, file,
		record(t0, 46.000),
		record(t0.Add(10*time.Second), 46.001),
		record(t0.Add(10*time.Second), 46.999),
		record(t0.Add(20*time.Second), 46.002),
	)
	optout := writeOptOut(t, optedOut+"\n")
	lists := newFakeADSBLol(t)
	startPoller(t, dsn, append(providerEnv(nil, lists),
		"LIVE_SOURCE=recorded",
		"LIVE_RECORDING="+file,
		"LIVE_RECORD_DIR="+t.TempDir(),
		"LIVE_BBOX="+box.String(),
		"LIVE_OPTOUT_FILE="+optout,
	)...)

	// The latest record with observed_at - first <= now.Unix() mod 30.
	recordAt := func(now int64) int { return int(now%30) / 10 }
	lats := map[int]bool{}
	pollUntil(t, 75*time.Second, "all three records played (a full 30 s loop)", func() bool {
		for _, r := range loadPositions(t, pool, "icao24 = $1", moving) {
			lats[int(math.Round((r.lat-46)*1000))] = true
		}
		return lats[0] && lats[1] && lats[2]
	}, func() string { return fmt.Sprintf("records seen (lat - 46) x 1000: %v", sortedIntKeys(lats)) })

	t.Run("loop_position_and_time_shift", func(t *testing.T) {
		rows := loadPositions(t, pool, "")
		byRun := map[int64]map[string]posRow{}
		now := time.Now()
		for _, r := range rows {
			if byRun[r.pollRunID] == nil {
				byRun[r.pollRunID] = map[string]posRow{}
			}
			byRun[r.pollRunID][r.icao24] = r
			if d := now.Sub(r.observedAt); d < -5*time.Second || d > 120*time.Second {
				t.Errorf("row %s observed_at %v (%v before now): playback shifts times to now", r.icao24, r.observedAt, d)
			}
		}
		for id, run := range byRun {
			m, okM := run[moving]
			pk, okP := run[parked]
			if !okM || !okP {
				t.Errorf("poll %d stored %v, want both %s and %s", id, sortedKeys(run), moving, parked)
				continue
			}
			// Relative ages are kept: moving is 4 s older than parked.
			if d := pk.observedAt.Sub(m.observedAt); d < 3*time.Second || d > 5*time.Second {
				t.Errorf("poll %d: %s at %v, %s at %v; want the 4 s age difference kept", id, moving, m.observedAt, parked, pk.observedAt)
			}
			// parked's time is the poll's now, so it names the record played.
			k := int(math.Round((m.lat - 46) * 1000))
			nowS := pk.observedAt.Unix()
			if k != recordAt(nowS) && k != recordAt(nowS-1) && k != recordAt(nowS+1) {
				t.Errorf("poll %d at %v played record %d (lat %v); at offset %d s of the 30 s loop, want record %d",
					id, pk.observedAt, k, m.lat, nowS%30, recordAt(nowS))
			}
			if !pk.onGround || pk.alt != nil || pk.hdg != nil {
				t.Errorf("poll %d: %s = %s; want on ground, null altitude and heading", id, parked, pk)
			}
		}
	})

	t.Run("duplicates_bbox_optout", func(t *testing.T) {
		if n := countRows(t, pool, "SELECT count(*) FROM positions WHERE icao24 = $1 AND abs(ST_Y(location::geometry) - 46.999) < 0.0001", moving); n != 0 {
			t.Errorf("%d rows from the duplicate record; duplicate timestamps keep the first", n)
		}
		checkAbsent(t, pool, "recorded", outside, optedOut)
		if _, ls, _ := lists.snapshot(); len(ls) != 0 {
			t.Errorf("recorded fetched %d privacy lists", len(ls))
		}
	})

	t.Run("status_simulated", func(t *testing.T) {
		a := newAPI(startAPI(t, dsn))
		var st liveStatus
		a.ok(t, "/live/status", "/live/status", &st)
		if st.Source == nil || *st.Source != "recorded" || !st.Simulated {
			t.Errorf("/live/status = %+v; want source recorded, simulated true", st)
		}
	})
}

func sortedIntKeys(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
