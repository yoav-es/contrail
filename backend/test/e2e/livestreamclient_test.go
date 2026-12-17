package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Helpers for the M7 tests (docs/specs/live-ui.md §1-6, §8): a small
// Server-Sent Events client, decoded views of the new schemas, and staging
// helpers that write a poll the way the poller does (one transaction:
// poll_runs row, aircraft upserts, positions rows, pg_notify).

// --- Decoded views (api/openapi.yaml) ---

type liveSnapshot struct {
	PollID    *int64         `json:"poll_id"`
	AsOf      time.Time      `json:"as_of"`
	Source    *string        `json:"source"`
	Simulated bool           `json:"simulated"`
	Truncated bool           `json:"truncated"`
	Items     []liveAircraft `json:"items"`
}

type liveTrackPoint struct {
	At         time.Time `json:"at"`
	Location   location  `json:"location"`
	AltitudeM  *float64  `json:"altitude_m"`
	VelocityMS *float64  `json:"velocity_ms"`
	HeadingDeg *float64  `json:"heading_deg"`
	OnGround   bool      `json:"on_ground"`
}

type liveTrack struct {
	ICAO24    string           `json:"icao24"`
	Source    string           `json:"source"`
	Callsign  *string          `json:"callsign"`
	Truncated bool             `json:"truncated"`
	Points    []liveTrackPoint `json:"points"`
}

type liveHistoryItem struct {
	At       time.Time `json:"at"`
	Source   string    `json:"source"`
	Status   string    `json:"status"`
	Aircraft int       `json:"aircraft"`
}

type liveHistory struct {
	WindowS int               `json:"window_s"`
	Items   []liveHistoryItem `json:"items"`
}

// pollIDString renders a nullable poll id for messages.
func pollIDString(p *int64) string {
	if p == nil {
		return "<null>"
	}
	return strconv.FormatInt(*p, 10)
}

// snapshotKeys returns the snapshot's items as sorted "icao24/source" keys,
// optionally only those whose icao24 starts with prefix.
func snapshotKeys(s liveSnapshot, prefix string) []string {
	var out []string
	for _, it := range s.Items {
		if strings.HasPrefix(it.ICAO24, prefix) {
			out = append(out, it.ICAO24+"/"+it.Source)
		}
	}
	sort.Strings(out)
	return out
}

// validateNamed validates a JSON document against components/schemas/name.
func validateNamed(t *testing.T, name string, body []byte) {
	t.Helper()
	if err := validateNamedErr(name, body); err != nil {
		t.Errorf("%v", err)
	}
}

func validateNamedErr(name string, body []byte) error {
	c, err := loadContract()
	if err != nil {
		return fmt.Errorf("load api/openapi.yaml: %w", err)
	}
	s, err := c.schema("/components/schemas/" + name)
	if err != nil {
		return fmt.Errorf("openapi.yaml has no schema %s: %w", name, err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%s: not valid JSON: %w\n%s", name, err, body)
	}
	if err := s.Validate(inst); err != nil {
		return fmt.Errorf("%s does not match api/openapi.yaml:\n%v\nbody: %.2000s", name, err, body)
	}
	return nil
}

// --- SSE client ---

// sseFrame is one parsed unit of a text/event-stream body: either a comment
// line (": ping") or a block of fields ended by a blank line.
type sseFrame struct {
	comment   bool
	text      string // the comment text, without ":" and one leading space
	retry     string
	hasRetry  bool
	event     string
	id        string
	hasID     bool
	data      string
	dataLines int
	unknown   []string // field names the spec does not use
	at        time.Time
}

// kind is "comment", "retry" (a block with only a retry field), or the
// event name ("message" when the block names none).
func (f sseFrame) kind() string {
	switch {
	case f.comment:
		return "comment"
	case f.hasRetry && f.event == "" && f.dataLines == 0:
		return "retry"
	case f.event == "":
		return "message"
	default:
		return f.event
	}
}

func (f sseFrame) String() string {
	switch f.kind() {
	case "comment":
		return fmt.Sprintf("comment %q", f.text)
	case "retry":
		return "retry: " + f.retry
	}
	d := f.data
	if len(d) > 300 {
		d = d[:300] + "..."
	}
	return fmt.Sprintf("event %q id %q (has id %v) data %s", f.event, f.id, f.hasID, d)
}

// streamTransport is shared by all stream clients: no overall timeout
// (streams are long-lived), no compression (the test sees the raw frames),
// no proxy, and no connection limit per host (the stress test opens 300).
var streamTransport = &http.Transport{
	Proxy:                 nil,
	DisableCompression:    true,
	ResponseHeaderTimeout: 15 * time.Second,
	MaxIdleConnsPerHost:   -1,
}

// sseStream is an open /live/stream response read by a background goroutine.
type sseStream struct {
	header http.Header
	frames chan sseFrame
	done   chan struct{} // closed when the body ends (err says why)
	quit   chan struct{} // closed by close()
	cancel context.CancelFunc
	body   io.ReadCloser

	closeOnce sync.Once
	mu        sync.Mutex
	err       error
	protoErrs []string
}

// streamURL is base + /api/v1/live/stream + "?"+query (when not empty).
func streamURL(base, query string) string {
	u := base + "/api/v1/live/stream"
	if query != "" {
		u += "?" + query
	}
	return u
}

// dialStream sends GET /live/stream and returns the response (body still
// open) with the cancel function of its request context. hdr is name,
// value pairs.
func dialStream(base, query string, hdr ...string) (*http.Response, context.CancelFunc, error) {
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL(base, query), nil)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := (&http.Client{Transport: streamTransport}).Do(req)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return resp, cancel, nil
}

// openStreamErr opens a stream and requires 200 text/event-stream. It is
// safe to call from any goroutine; the caller must close the stream.
func openStreamErr(base, query string, hdr ...string) (*sseStream, error) {
	resp, cancel, err := dialStream(base, query, hdr...)
	if err != nil {
		return nil, fmt.Errorf("GET /live/stream?%s: %w", query, err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("GET /live/stream?%s: status %d, want 200\nheaders: %v\nbody: %s", query, resp.StatusCode, resp.Header, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		_ = resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("GET /live/stream?%s: Content-Type %q, want text/event-stream (spec §2)", query, ct)
	}
	s := &sseStream{
		header: resp.Header,
		frames: make(chan sseFrame, 1024),
		done:   make(chan struct{}),
		quit:   make(chan struct{}),
		cancel: cancel,
		body:   resp.Body,
	}
	go s.read()
	return s, nil
}

// openStream is openStreamErr for the test goroutine; the stream is closed
// when the test ends.
func openStream(t *testing.T, base, query string, hdr ...string) *sseStream {
	t.Helper()
	s, err := openStreamErr(base, query, hdr...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	return s
}

// close disconnects the client (its request context is cancelled).
func (s *sseStream) close() {
	s.closeOnce.Do(func() {
		close(s.quit)
		s.cancel()
		_ = s.body.Close()
	})
}

// closed reports whether the server ended the body.
func (s *sseStream) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *sseStream) endErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *sseStream) protoErr(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.protoErrs) < 20 {
		s.protoErrs = append(s.protoErrs, fmt.Sprintf(format, args...))
	}
}

// protocolErrors returns the framing problems seen so far (CR line endings,
// multi-line data, unknown fields).
func (s *sseStream) protocolErrors() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.protoErrs...)
}

func (s *sseStream) emit(f sseFrame) bool {
	f.at = time.Now()
	select {
	case s.frames <- f:
		return true
	case <-s.quit:
		return false
	}
}

// read parses the body: "field: value" lines build a block, a blank line
// ends it, ":" lines are comments (emitted at once).
func (s *sseStream) read() {
	defer close(s.done)
	br := bufio.NewReaderSize(s.body, 64<<10)
	var cur sseFrame
	pending := false
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			if err == io.EOF && line != "" {
				err = fmt.Errorf("body ended inside a line: %q", line)
			}
			s.mu.Lock()
			s.err = err
			s.mu.Unlock()
			return
		}
		line = strings.TrimSuffix(line, "\n")
		if strings.HasSuffix(line, "\r") {
			s.protoErr("CR before LF; spec §2: \\n line endings")
			line = strings.TrimSuffix(line, "\r")
		}
		if line == "" {
			if pending && !s.emit(cur) {
				return
			}
			cur, pending = sseFrame{}, false
			continue
		}
		if strings.HasPrefix(line, ":") {
			if !s.emit(sseFrame{comment: true, text: strings.TrimPrefix(line[1:], " ")}) {
				return
			}
			continue
		}
		name, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		pending = true
		switch name {
		case "retry":
			cur.retry, cur.hasRetry = value, true
		case "event":
			cur.event = value
		case "id":
			cur.id, cur.hasID = value, true
		case "data":
			if cur.dataLines > 0 {
				cur.data += "\n"
				s.protoErr("event %q has more than one data line; spec §2: one line of compact JSON", cur.event)
			}
			cur.data += value
			cur.dataLines++
		default:
			cur.unknown = append(cur.unknown, name)
			s.protoErr("unknown field %q", name)
		}
	}
}

var errStreamTimeout = errors.New("timeout")

// next returns the next frame within d. Buffered frames are returned even
// after the body ended.
func (s *sseStream) next(d time.Duration) (sseFrame, error) {
	select {
	case f := <-s.frames:
		return f, nil
	default:
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case f := <-s.frames:
		return f, nil
	case <-s.done:
		select {
		case f := <-s.frames:
			return f, nil
		default:
		}
		return sseFrame{}, fmt.Errorf("stream ended: %w", s.endErr())
	case <-timer.C:
		return sseFrame{}, errStreamTimeout
	}
}

// nextEvent returns the next frame that is not a comment.
func (s *sseStream) nextEvent(d time.Duration) (sseFrame, error) {
	deadline := time.Now().Add(d)
	for {
		f, err := s.next(time.Until(deadline))
		if err != nil || !f.comment {
			return f, err
		}
	}
}

// expect requires the next non-comment frame to be of the given kind.
func (s *sseStream) expect(t *testing.T, d time.Duration, kind, rule string) sseFrame {
	t.Helper()
	f, err := s.nextEvent(d)
	if err != nil {
		t.Fatalf("waiting %v for %s (%s): %v", d, kind, rule, err)
	}
	if f.kind() != kind {
		t.Fatalf("got %s, want %s (%s)", f, kind, rule)
	}
	return f
}

// waitFor returns the first frame (comments included) for which match
// holds, within d.
func (s *sseStream) waitFor(d time.Duration, match func(sseFrame) bool) (sseFrame, []sseFrame, error) {
	deadline := time.Now().Add(d)
	var skipped []sseFrame
	for {
		f, err := s.next(time.Until(deadline))
		if err != nil {
			return f, skipped, err
		}
		if match(f) {
			return f, skipped, nil
		}
		skipped = append(skipped, f)
	}
}

// waitSnapshotErr waits for a snapshot event whose id is pollID and decodes
// it (without schema validation; safe from any goroutine).
func (s *sseStream) waitSnapshotErr(d time.Duration, pollID int64) (liveSnapshot, error) {
	want := strconv.FormatInt(pollID, 10)
	f, skipped, err := s.waitFor(d, func(f sseFrame) bool { return f.event == "snapshot" && f.id == want })
	if err != nil {
		return liveSnapshot{}, fmt.Errorf("no snapshot with id %s within %v: %w (skipped %d frames%s)", want, d, err, len(skipped), lastFrames(skipped))
	}
	var snap liveSnapshot
	if err := json.Unmarshal([]byte(f.data), &snap); err != nil {
		return snap, fmt.Errorf("snapshot %s: decode: %w", want, err)
	}
	if snap.PollID == nil || *snap.PollID != pollID {
		return snap, fmt.Errorf("snapshot with id: %s has poll_id %s; they must agree", want, pollIDString(snap.PollID))
	}
	return snap, nil
}

// waitSnapshot is waitSnapshotErr for the test goroutine, with schema
// validation.
func (s *sseStream) waitSnapshot(t *testing.T, d time.Duration, pollID int64) liveSnapshot {
	t.Helper()
	want := strconv.FormatInt(pollID, 10)
	f, skipped, err := s.waitFor(d, func(f sseFrame) bool { return f.event == "snapshot" && f.id == want })
	if err != nil {
		t.Fatalf("no snapshot with id %s within %v: %v (skipped %d frames%s)", want, d, err, len(skipped), lastFrames(skipped))
	}
	return decodeSnapshot(t, f)
}

func lastFrames(fs []sseFrame) string {
	if len(fs) == 0 {
		return ""
	}
	if len(fs) > 3 {
		fs = fs[len(fs)-3:]
	}
	parts := make([]string, len(fs))
	for i, f := range fs {
		parts[i] = f.String()
	}
	return "; last: " + strings.Join(parts, " | ")
}

// connectSequence reads what every connect must start with (spec §2):
// retry: 5000, then status, then snapshot. It returns the decoded status
// and snapshot.
func (s *sseStream) connectSequence(t *testing.T) (liveStatus, liveSnapshot) {
	t.Helper()
	const rule = "spec §2: on connect: retry: 5000, then status, then snapshot"
	r := s.expect(t, 10*time.Second, "retry", rule)
	if r.retry != "5000" {
		t.Errorf("retry: %q, want 5000", r.retry)
	}
	st := decodeStatus(t, s.expect(t, 10*time.Second, "status", rule))
	snap := decodeSnapshot(t, s.expect(t, 10*time.Second, "snapshot", rule))
	return st, snap
}

// checkData requires one line of compact JSON (spec §2).
func checkData(t *testing.T, f sseFrame) {
	t.Helper()
	if f.dataLines != 1 {
		t.Errorf("%s: %d data lines, want 1 (spec §2)", f.event, f.dataLines)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(f.data)); err != nil {
		t.Fatalf("%s: data is not JSON: %v\n%.500s", f.event, err, f.data)
	}
	if buf.String() != f.data {
		t.Errorf("%s: data is not compact JSON (spec §2)", f.event)
	}
}

func decodeStatus(t *testing.T, f sseFrame) liveStatus {
	t.Helper()
	checkData(t, f)
	validateNamed(t, "LiveStatus", []byte(f.data))
	var st liveStatus
	if err := json.Unmarshal([]byte(f.data), &st); err != nil {
		t.Fatalf("status: decode: %v", err)
	}
	return st
}

// decodeSnapshot decodes a snapshot event, validates it against
// LiveSnapshot and checks that id: and poll_id agree.
func decodeSnapshot(t *testing.T, f sseFrame) liveSnapshot {
	t.Helper()
	checkData(t, f)
	validateNamed(t, "LiveSnapshot", []byte(f.data))
	var snap liveSnapshot
	if err := json.Unmarshal([]byte(f.data), &snap); err != nil {
		t.Fatalf("snapshot: decode: %v", err)
	}
	switch {
	case snap.PollID != nil && f.id != strconv.FormatInt(*snap.PollID, 10):
		t.Errorf("snapshot id: %q (present %v), poll_id %d; spec §2: id: is the poll id", f.id, f.hasID, *snap.PollID)
	case snap.PollID == nil && f.id != "":
		t.Errorf("snapshot with poll_id null has id: %q; want no id", f.id)
	}
	return snap
}

// drain discards frames in the background and counts snapshot events, for
// a client that must keep up but whose frames the test doesn't inspect.
func (s *sseStream) drain() *atomic.Int64 {
	var n atomic.Int64
	go func() {
		for {
			select {
			case f := <-s.frames:
				if f.event == "snapshot" {
					n.Add(1)
				}
			case <-s.quit:
				return
			case <-s.done:
				for {
					select {
					case f := <-s.frames:
						if f.event == "snapshot" {
							n.Add(1)
						}
					default:
						return
					}
				}
			}
		}
	}()
	return &n
}

// --- Staging polls like the poller (live-ingestion.md §3) ---

// stagedAC is one aircraft state in a staged poll. last_seen (and the
// position's observed_at) is the transaction's now() minus age.
type stagedAC struct {
	icao, callsign string
	lat, lon       float64
	alt, vel, hdg  *float64
	onGround       bool
	age            time.Duration
}

func f64(v float64) *float64 { return &v }

// testFleet returns n airborne aircraft with icao24 prefix+index (hex,
// 6 digits in all), spread over the world, last seen ageFn(i) ago.
func testFleet(n int, prefix string, ageFn func(i int) time.Duration) []stagedAC {
	out := make([]stagedAC, n)
	digits := 6 - len(prefix)
	for i := range out {
		out[i] = stagedAC{
			icao:     fmt.Sprintf("%s%0*x", prefix, digits, i),
			callsign: fmt.Sprintf("TST%d", i),
			lat:      -60 + float64((i*7919)%120000)/1000,
			lon:      -170 + float64((i*104729)%340000)/1000,
			alt:      f64(float64(1000 + i%11000)),
			vel:      f64(200),
			hdg:      f64(float64(i % 360)),
			age:      ageFn(i),
		}
	}
	return out
}

// ensurePartitions creates the positions partitions for yesterday, today
// and tomorrow (UTC), named like the poller's (positions_YYYYMMDD).
func ensurePartitions(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, off := range []int{-1, 0, 1} {
		d := dbDay(t, pool, off)
		sql := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF positions
			FOR VALUES FROM ('%s 00:00:00+00') TO ('%s 00:00:00+00')`,
			partitionName(d), d.Format("2006-01-02"), d.AddDate(0, 0, 1).Format("2006-01-02"))
		if _, err := pool.Exec(context.Background(), sql); err != nil {
			t.Fatalf("create partition: %v", err)
		}
	}
}

// stagePoll writes one successful poll of source with the given states in
// one transaction, like the poller: a poll_runs row, the aircraft upserts,
// the positions rows, then pg_notify('positions', id) (delivered at
// commit). It returns the poll id. The positions partitions must exist
// (ensurePartitions).
func stagePoll(t *testing.T, pool *pgxpool.Pool, source string, acs []stagedAC) int64 {
	t.Helper()
	return stagePollOpts(t, pool, source, acs, true)
}

// stagePollOpts is stagePoll; with notify false the NOTIFY is left out (a
// missed notification).
func stagePollOpts(t *testing.T, pool *pgxpool.Pool, source string, acs []stagedAC, notify bool) int64 {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var id int64
	if err := tx.QueryRow(ctx, `INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count)
		VALUES ($1, now() - interval '1 second', now(), 'ok', $2) RETURNING id`, source, len(acs)).Scan(&id); err != nil {
		t.Fatalf("stage poll_runs: %v", err)
	}
	if len(acs) > 0 {
		n := len(acs)
		icao, cs := make([]string, n), make([]string, n)
		lat, lon, age := make([]float64, n), make([]float64, n), make([]float64, n)
		alt, vel, hdg := make([]*float64, n), make([]*float64, n), make([]*float64, n)
		og := make([]bool, n)
		for i, a := range acs {
			icao[i], cs[i], lat[i], lon[i] = a.icao, a.callsign, a.lat, a.lon
			alt[i], vel[i], hdg[i], og[i] = a.alt, a.vel, a.hdg, a.onGround
			age[i] = a.age.Seconds()
		}
		const states = `unnest($2::text[], $3::text[], $4::float8[], $5::float8[], $6::float8[],
			$7::float8[], $8::float8[], $9::float8[], $10::bool[]) AS u(icao, cs, lat, lon, alt, vel, hdg, age, og)`
		args := []any{source, icao, cs, lat, lon, alt, vel, hdg, age, og}
		if _, err := tx.Exec(ctx, `
			INSERT INTO aircraft (source, icao24, callsign, origin_country, first_seen, last_seen, location,
			                      baro_altitude_m, velocity_ms, heading_deg, vertical_rate_ms, on_ground)
			SELECT $1, u.icao, NULLIF(u.cs, ''), 'Testland',
			       now() - make_interval(secs => u.age) - interval '1 hour', now() - make_interval(secs => u.age),
			       ST_MakePoint(u.lon, u.lat)::geography, u.alt, u.vel, u.hdg, 0, u.og
			FROM `+states+`
			ON CONFLICT (source, icao24) DO UPDATE SET
			  callsign = EXCLUDED.callsign, origin_country = EXCLUDED.origin_country,
			  last_seen = EXCLUDED.last_seen, location = EXCLUDED.location,
			  baro_altitude_m = EXCLUDED.baro_altitude_m, velocity_ms = EXCLUDED.velocity_ms,
			  heading_deg = EXCLUDED.heading_deg, vertical_rate_ms = EXCLUDED.vertical_rate_ms,
			  on_ground = EXCLUDED.on_ground`, args...); err != nil {
			t.Fatalf("stage aircraft: %v", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO positions (source, icao24, observed_at, poll_run_id, location,
			                       baro_altitude_m, velocity_ms, heading_deg, vertical_rate_ms, on_ground, callsign)
			SELECT $1, u.icao, now() - make_interval(secs => u.age), $11, ST_MakePoint(u.lon, u.lat)::geography,
			       u.alt, u.vel, u.hdg, 0, u.og, NULLIF(u.cs, '')
			FROM `+states+`
			ON CONFLICT DO NOTHING`, append(args, id)...); err != nil {
			t.Fatalf("stage positions: %v", err)
		}
	}
	if notify {
		if _, err := tx.Exec(ctx, "SELECT pg_notify('positions', $1)", strconv.FormatInt(id, 10)); err != nil {
			t.Fatalf("stage notify: %v", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("stage commit: %v", err)
	}
	return id
}

// --- Metrics helpers ---

// metricSum sums the samples of name whose labels include want (0 when
// there are none).
func metricSum(samples []sample, name string, want map[string]string) float64 {
	var n float64
	for _, s := range find(samples, name, want) {
		n += s.value
	}
	return n
}

// waitMetric polls the metrics endpoint until cond holds for the summed
// value of name{want}, and returns that value.
func waitMetric(t *testing.T, addr string, timeout time.Duration, name string, want map[string]string, what string, cond func(float64) bool) float64 {
	t.Helper()
	var v float64
	var samples []sample
	pollUntil(t, timeout, what, func() bool {
		samples = scrape(t, addr)
		v = metricSum(samples, name, want)
		return cond(v)
	}, func() string { return dumpSeries(samples, name) })
	return v
}
