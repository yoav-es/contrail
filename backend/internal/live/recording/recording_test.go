package recording

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
)

func f(v float64) *float64 { return &v }

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

var t0 = time.Date(2026, 12, 17, 9, 59, 30, 0, time.UTC)

func snapAt(at time.Time, lat float64) live.Snapshot {
	return live.Snapshot{ObservedAt: at, States: []live.State{
		{ICAO24: "aaaaaa", Callsign: "ELY1", OriginCountry: "Israel", Lat: lat, Lon: 34,
			BaroAltitudeM: f(1000), VelocityMS: f(200), HeadingDeg: f(math.NaN()), OnGround: false,
			ObservedAt: at.Add(-5 * time.Second), Privacy: live.PrivacyPIA},
		{ICAO24: "bbbbbb", Lat: 50, Lon: 8, OnGround: true, ObservedAt: at},
	}}
}

// countMembers counts the gzip members in a file by reading them one at a
// time (Multistream(false) stops at each member's end).
func countMembers(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(bytes.NewReader(b))
	zr, err := gzip.NewReader(br)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for {
		zr.Multistream(false)
		if _, err := io.Copy(io.Discard, zr); err != nil {
			t.Fatal(err)
		}
		n++
		if err := zr.Reset(br); err == io.EOF {
			return n
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecorder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rec", "nested") // created if missing
	r, err := NewRecorder(dir, "opensky")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, s := range []live.Snapshot{snapAt(t0, 32), snapAt(t0.Add(20*time.Second), 32.1), snapAt(t0.Add(40*time.Second), 32.2)} {
		if err := r.Record(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// 09:59:30 and 09:59:50 go to the 09 file, 10:00:10 to the 10 file.
	if FileName("opensky", t0.In(time.FixedZone("x", 3600))) != "opensky-20261217T09.ndjson.gz" {
		t.Fatal("file names use UTC")
	}
	names, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(names) != 2 || filepath.Base(names[0]) != "opensky-20261217T09.ndjson.gz" || filepath.Base(names[1]) != "opensky-20261217T10.ndjson.gz" {
		t.Fatalf("files %v", names)
	}
	if n := countMembers(t, names[0]); n != 2 {
		t.Fatalf("%d gzip members, want one per record", n)
	}

	// The whole file reads as one stream of JSON lines.
	fh, _ := os.Open(names[0])
	defer func() { _ = fh.Close() }()
	zr, _ := gzip.NewReader(fh)
	body, _ := io.ReadAll(zr)
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines", len(lines))
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil {
		t.Fatal(err)
	}
	if m["observed_at"] != "2026-12-17T09:59:30Z" {
		t.Errorf("observed_at %v", m["observed_at"])
	}
	st := m["states"].([]any)[0].(map[string]any)
	for _, k := range []string{"icao24", "callsign", "origin_country", "lat", "lon", "baro_altitude_m", "velocity_ms",
		"heading_deg", "vertical_rate_ms", "on_ground", "observed_at"} {
		if _, ok := st[k]; !ok {
			t.Errorf("state lacks %s: %v", k, st)
		}
	}
	if _, ok := st["privacy"]; ok || st["heading_deg"] != nil || st["observed_at"] != "2026-12-17T09:59:25Z" {
		t.Errorf("state %v", st)
	}
}

func TestPlayback(t *testing.T) {
	dir := t.TempDir()
	r, _ := NewRecorder(dir, "adsblol")
	ctx := context.Background()
	// Records at +0, +20, +40, +100 s: gaps 20, 20, 60, median 20, P = 120 s.
	for _, d := range []int{40, 0, 100, 20} { // out of order on purpose
		if err := r.Record(ctx, snapAt(t0.Add(time.Duration(d)*time.Second), 30+float64(d)/100)); err != nil {
			t.Fatal(err)
		}
	}
	// A duplicate time in another file: the first one read (by file name) wins.
	r2, _ := NewRecorder(dir, "zzz")
	_ = r2.Record(ctx, snapAt(t0.Add(20*time.Second), 99))

	clk := clock.NewFake(time.Unix(1200, 0)) // offset 0
	src, err := Open(dir, clk, discard())
	if err != nil {
		t.Fatal(err)
	}
	if src.Name() != "recorded" || src.Records() != 4 || src.Period() != 120*time.Second {
		t.Fatalf("records %d, period %v", src.Records(), src.Period())
	}
	for _, tc := range []struct {
		now     int64   // Unix seconds
		wantLat float64 // identifies the record played
	}{
		{1200, 30}, {1219, 30}, {1220, 30.2}, {1239, 30.2}, {1240, 30.4}, {1299, 30.4},
		{1300, 31}, {1319, 31}, {1320, 30}, // wrapped around
		{-100, 30.2}, // before 1970: offset (-100 mod 120) = 20
	} {
		clk.Set(time.Unix(tc.now, 0))
		snap, err := src.Fetch(ctx, live.World)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.States) != 2 || snap.States[0].Lat != tc.wantLat {
			t.Errorf("t=%d: %+v, want the record with lat %v", tc.now, snap.States, tc.wantLat)
			continue
		}
		// Time shift: the snapshot is now, the state keeps its 5 s age.
		now := time.Unix(tc.now, 0).UTC()
		if !snap.ObservedAt.Equal(now) || !snap.States[0].ObservedAt.Equal(now.Add(-5*time.Second)) ||
			!snap.States[1].ObservedAt.Equal(now) || snap.CreditsRemaining != nil || snap.States[0].Privacy != 0 {
			t.Errorf("t=%d: times %v %v %v", tc.now, snap.ObservedAt, snap.States[0].ObservedAt, snap.States[1].ObservedAt)
		}
	}

	// The bbox filter, and determinism: the same clock gives the same answer.
	clk.Set(time.Unix(1250, 500_000_000))
	a, _ := src.Fetch(ctx, live.BBox{MinLon: 0, MinLat: 0, MaxLon: 40, MaxLat: 40})
	b, _ := src.Fetch(ctx, live.BBox{MinLon: 0, MinLat: 0, MaxLon: 40, MaxLat: 40})
	if len(a.States) != 1 || a.States[0].ICAO24 != "aaaaaa" || !a.ObservedAt.Equal(time.Unix(1250, 0)) ||
		a.States[0].Lat != b.States[0].Lat || !a.ObservedAt.Equal(b.ObservedAt) {
		t.Fatalf("filtered %+v / %+v", a, b)
	}

	// One file works as LIVE_RECORDING too.
	one, err := Open(filepath.Join(dir, "zzz-20261217T09.ndjson.gz"), clk, discard())
	if err != nil || one.Records() != 1 || one.Period() != time.Second {
		t.Fatalf("one file: %v %v", one, err)
	}
}

func TestOpenErrors(t *testing.T) {
	empty := t.TempDir()
	if _, err := Open(empty, nil, discard()); err == nil || !strings.Contains(err.Error(), "no .ndjson.gz files") {
		t.Errorf("no files: %v", err)
	}
	if _, err := Open(filepath.Join(empty, "missing"), nil, discard()); err == nil {
		t.Error("missing path: want an error")
	}
	// An empty file has no records.
	if err := os.WriteFile(filepath.Join(empty, "x-20261217T09.ndjson.gz"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(empty, nil, discard()); err == nil || !strings.Contains(err.Error(), "no records") {
		t.Errorf("no records: %v", err)
	}
	// Not gzip at all.
	bad := t.TempDir()
	_ = os.WriteFile(filepath.Join(bad, "x-20261217T09.ndjson.gz"), []byte("plain text"), 0o600)
	if _, err := Open(bad, nil, discard()); err == nil {
		t.Error("not gzip: want an error")
	}
}

func TestOpenKeepsRecordsBeforeACut(t *testing.T) {
	dir := t.TempDir()
	r, _ := NewRecorder(dir, "adsblol")
	_ = r.Record(context.Background(), snapAt(t0, 30))
	p := filepath.Join(dir, FileName("adsblol", t0))
	first, _ := os.Stat(p)
	_ = r.Record(context.Background(), snapAt(t0.Add(20*time.Second), 31))
	b, _ := os.ReadFile(p)
	cut := first.Size() + (int64(len(b))-first.Size())/2 // half of the second member
	if err := os.WriteFile(p, b[:cut], 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := Open(dir, nil, discard())
	if err != nil || src.Records() != 1 {
		t.Fatalf("%v %v", src, err)
	}
}
