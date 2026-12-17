// Package recording records live snapshots to local files and plays them
// back as the "recorded" source (docs/specs/live-sources.md §6).
//
// A recording is one gzip-compressed NDJSON file per source and UTC hour.
// Each record is appended as its own gzip member: a gzip file may hold
// several members back to back, and compress/gzip reads them as one
// stream. Appending a member never rewrites what is already on disk, so a
// crash can at worst cut the last record short.
package recording

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
)

// Ext is the extension of recording files.
const Ext = ".ndjson.gz"

// record is one line of a recording.
type record struct {
	ObservedAt time.Time `json:"observed_at"` // RFC 3339, as time.Time marshals
	States     []state   `json:"states"`
}

// state is live.State in snake_case, without Privacy: flagged aircraft
// are filtered out before recording.
type state struct {
	ICAO24         string    `json:"icao24"`
	Callsign       string    `json:"callsign"`
	OriginCountry  string    `json:"origin_country"`
	Lat            float64   `json:"lat"`
	Lon            float64   `json:"lon"`
	BaroAltitudeM  *float64  `json:"baro_altitude_m"`
	VelocityMS     *float64  `json:"velocity_ms"`
	HeadingDeg     *float64  `json:"heading_deg"`
	VerticalRateMS *float64  `json:"vertical_rate_ms"`
	OnGround       bool      `json:"on_ground"`
	ObservedAt     time.Time `json:"observed_at"`
}

// finite drops NaN and ±Inf, which JSON can't represent.
func finite(p *float64) *float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil
	}
	return p
}

func fromLive(s live.State) state {
	return state{
		ICAO24: s.ICAO24, Callsign: s.Callsign, OriginCountry: s.OriginCountry, Lat: s.Lat, Lon: s.Lon,
		BaroAltitudeM: finite(s.BaroAltitudeM), VelocityMS: finite(s.VelocityMS),
		HeadingDeg: finite(s.HeadingDeg), VerticalRateMS: finite(s.VerticalRateMS),
		OnGround: s.OnGround, ObservedAt: s.ObservedAt.UTC(),
	}
}

func (s state) toLive() live.State {
	return live.State{
		ICAO24: s.ICAO24, Callsign: s.Callsign, OriginCountry: s.OriginCountry, Lat: s.Lat, Lon: s.Lon,
		BaroAltitudeM: s.BaroAltitudeM, VelocityMS: s.VelocityMS, HeadingDeg: s.HeadingDeg,
		VerticalRateMS: s.VerticalRateMS, OnGround: s.OnGround, ObservedAt: s.ObservedAt,
	}
}

// Recorder appends snapshots to {dir}/{source}-{YYYYMMDD}T{HH}.ndjson.gz.
// It is a live.Recorder and safe for concurrent use.
type Recorder struct {
	dir, source string
	mu          sync.Mutex // one append at a time, so members never interleave
}

// NewRecorder creates dir if needed and returns a Recorder for source.
func NewRecorder(dir, source string) (*Recorder, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("LIVE_RECORD_DIR: %w", err)
	}
	return &Recorder{dir: dir, source: source}, nil
}

// FileName is the file a snapshot taken at t goes to, by UTC hour.
func FileName(source string, t time.Time) string {
	return source + "-" + t.UTC().Format("20060102T15") + Ext
}

// Record appends snap as one gzip member holding one JSON line.
func (r *Recorder) Record(_ context.Context, snap live.Snapshot) error {
	rec := record{ObservedAt: snap.ObservedAt.UTC(), States: make([]state, len(snap.States))}
	for i, s := range snap.States {
		rec.States[i] = fromLive(s)
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("record: %w", err)
	}
	line = append(line, '\n')

	r.mu.Lock()
	defer r.mu.Unlock()
	path := filepath.Join(r.dir, FileName(r.source, snap.ObservedAt))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		return fmt.Errorf("record: %w", err)
	}
	zw := gzip.NewWriter(f)
	_, werr := zw.Write(line)
	// errors.Join keeps every failure: the write, finishing the gzip
	// member, closing the file. It returns nil if all of them are nil.
	if err := errors.Join(werr, zw.Close(), f.Close()); err != nil {
		return fmt.Errorf("record %s: %w", filepath.Base(path), err)
	}
	return nil
}

// Recorded plays recordings back as a live.PositionSource named
// "recorded". It loads everything at startup and never changes after,
// so it is safe for concurrent use.
type Recorded struct {
	recs   []record // sorted by ObservedAt, no duplicate times
	period int64    // loop length in seconds
	clock  clock.Clock
}

// Open loads every *.ndjson.gz file in path (a directory), or path itself
// (one file). A file cut short by a crash keeps the records before the
// cut; log, if not nil, hears about it. No files, or no records, is an
// error.
func Open(path string, clk clock.Clock, log *slog.Logger) (*Recorded, error) {
	if clk == nil {
		clk = clock.Real{}
	}
	if log == nil {
		log = slog.Default()
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("LIVE_RECORDING: %w", err)
	}
	files := []string{path}
	if fi.IsDir() {
		if files, err = filepath.Glob(filepath.Join(path, "*"+Ext)); err != nil {
			return nil, fmt.Errorf("LIVE_RECORDING: %w", err)
		}
		slices.Sort(files) // read order decides which duplicate is "first"
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("LIVE_RECORDING %s: no %s files", path, Ext)
	}
	var recs []record
	for _, f := range files {
		rs, err := readFile(f)
		if errors.Is(err, io.ErrUnexpectedEOF) {
			log.Warn("recording cut short, keeping the records before the cut", "file", f, "records", len(rs))
		} else if err != nil {
			return nil, fmt.Errorf("LIVE_RECORDING %s: %w", f, err)
		}
		recs = append(recs, rs...)
	}
	return newRecorded(recs, clk, path)
}

func newRecorded(recs []record, clk clock.Clock, path string) (*Recorded, error) {
	if len(recs) == 0 {
		return nil, fmt.Errorf("LIVE_RECORDING %s: no records", path)
	}
	// A stable sort keeps the read order among equal times, so "keep the
	// first duplicate" is well defined.
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].ObservedAt.Before(recs[j].ObservedAt) })
	recs = slices.CompactFunc(recs, func(a, b record) bool { return a.ObservedAt.Equal(b.ObservedAt) })

	// Period P = last - first + the median gap, so the loop's seam looks
	// like any other step. Times are whole seconds; with one record there
	// is no gap and the loop is 1 s long (it always plays that record).
	gaps := make([]int64, 0, len(recs)-1)
	for i := 1; i < len(recs); i++ {
		gaps = append(gaps, recs[i].ObservedAt.Unix()-recs[i-1].ObservedAt.Unix())
	}
	var median int64
	if len(gaps) > 0 {
		slices.Sort(gaps)
		median = gaps[(len(gaps)-1)/2] // the lower middle: stays a whole second
	}
	period := max(1, recs[len(recs)-1].ObservedAt.Unix()-recs[0].ObservedAt.Unix()+median)
	return &Recorded{recs: recs, period: period, clock: clk}, nil
}

// readFile decodes one recording file. On an error it also returns the
// records read before it.
func readFile(path string) ([]record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f) // reads every member in turn (multistream is the default)
	if errors.Is(err, io.EOF) {
		return nil, nil // an empty file: created, then the process died
	}
	if err != nil {
		return nil, err
	}
	var recs []record
	dec := json.NewDecoder(zr)
	for {
		var r record
		err := dec.Decode(&r)
		if errors.Is(err, io.EOF) {
			return recs, nil
		}
		if err != nil {
			return recs, err
		}
		r.ObservedAt = r.ObservedAt.UTC()
		recs = append(recs, r)
	}
}

// Name is "recorded".
func (r *Recorded) Name() string { return live.SourceRecorded }

// Records is how many distinct records are loaded.
func (r *Recorded) Records() int { return len(r.recs) }

// Period is the loop length.
func (r *Recorded) Period() time.Duration { return time.Duration(r.period) * time.Second }

// Fetch plays the record due at the clock's time: offset = now mod P
// seconds, and the latest record with observed_at - first <= offset.
// Every time is shifted by now - record.observed_at, so the snapshot looks
// current and the states keep their ages relative to it.
func (r *Recorded) Fetch(ctx context.Context, area live.BBox) (live.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return live.Snapshot{}, err
	}
	now := r.clock.Now().UTC().Truncate(time.Second)
	// Go's % keeps the sign of the dividend; adding the period once makes
	// the offset non-negative for times before 1970 too.
	offset := (now.Unix()%r.period + r.period) % r.period
	first := r.recs[0].ObservedAt.Unix()
	// sort.Search finds the first record past the offset; the one before
	// it is the latest at or before it. The first record is at 0 <= offset,
	// so i >= 1.
	i := sort.Search(len(r.recs), func(i int) bool { return r.recs[i].ObservedAt.Unix()-first > offset })
	rec := r.recs[i-1]

	shift := now.Sub(rec.ObservedAt)
	snap := live.Snapshot{ObservedAt: now, States: make([]live.State, 0, len(rec.States))}
	for _, s := range rec.States {
		if !area.Contains(s.Lat, s.Lon) {
			continue
		}
		st := s.toLive()
		if !st.ObservedAt.IsZero() {
			st.ObservedAt = st.ObservedAt.Add(shift)
		}
		snap.States = append(snap.States, st)
	}
	return snap, nil
}
