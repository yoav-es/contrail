package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/live/stream"
	"github.com/yoav-es/contrail/backend/internal/metrics"
	"github.com/yoav-es/contrail/backend/internal/model"
)

// LiveStream is what /live/stream and /live/snapshot need from the hub
// (*stream.Hub).
type LiveStream interface {
	Picture() *stream.Picture
	Subscribe(ctx context.Context) (*stream.Subscription, *stream.Picture, error)
}

// SSE timing (docs/specs/live-ui.md §2). Variables, not constants, so the
// handler tests can shorten them.
var (
	pingInterval = 15 * time.Second
	// writeTimeout bounds each write to a client. A client that stops
	// reading would otherwise block its handler forever once the TCP
	// buffers fill; with the deadline the write fails and the handler
	// returns. Generous, because a world snapshot can be megabytes.
	writeTimeout = 20 * time.Second
)

const (
	retryMillis      = 5000 // the browser's reconnect delay, sent as "retry:"
	streamRetryAfter = "10" // seconds, with a 503
)

// Area filter limits (docs/specs/live-ui.md §2a).
const (
	minAreaRadiusKm     = 50
	maxAreaRadiusKm     = 5000
	defaultAreaRadiusKm = 1000
)

// parseLiveFilter reads bbox or the area (lat, lon, radius_km), and
// max_age_s, for the stream and snapshot. bbox is validated like
// /live/aircraft, but max_age_s defaults to 600.
func parseLiveFilter(v url.Values) (stream.Filter, error) {
	f := stream.Filter{BBox: live.World}
	if v.Has("bbox") {
		if v.Has("lat") || v.Has("lon") {
			return f, badParam("bbox", "can't be combined with lat/lon: choose a box or an area")
		}
		b, err := live.ParseBBox(v.Get("bbox"))
		if err != nil {
			return f, badParam("bbox", "%v", err)
		}
		f.BBox = b
	}
	area, err := parseArea(v)
	if err != nil {
		return f, err
	}
	f.Area = area
	age, err := parseInt(v, "max_age_s", stream.DefaultMaxAgeS, minLiveMaxAge, maxLiveMaxAge)
	if err != nil {
		return f, err
	}
	f.MaxAgeS = int64(age)
	return f, nil
}

// parseArea reads lat, lon and radius_km. Without lat and lon it returns
// the zero Area (no area).
func parseArea(v url.Values) (stream.Area, error) {
	switch {
	case !v.Has("lat") && !v.Has("lon"):
		if v.Has("radius_km") {
			return stream.Area{}, badParam("radius_km", "needs lat and lon")
		}
		return stream.Area{}, nil
	case !v.Has("lat"):
		return stream.Area{}, badParam("lat", "is required with lon")
	case !v.Has("lon"):
		return stream.Area{}, badParam("lon", "is required with lat")
	}
	lat, err := parseFloat(v, "lat", true, 0, -90, 90, false)
	if err != nil {
		return stream.Area{}, err
	}
	lon, err := parseFloat(v, "lon", true, 0, -180, 180, false)
	if err != nil {
		return stream.Area{}, err
	}
	km, err := parseInt(v, "radius_km", defaultAreaRadiusKm, minAreaRadiusKm, maxAreaRadiusKm)
	if err != nil {
		return stream.Area{}, err
	}
	return stream.Area{Lat: lat, Lon: lon, RadiusM: float64(km) * 1000}, nil
}

// getLiveSnapshot serves the hub's current picture: memory only, no
// database. The cached encoding is returned as json.RawMessage, which the
// JSON encoder copies as is, so it is byte for byte what the stream sends.
func getLiveSnapshot(s LiveStream) endpoint {
	return func(r *http.Request) (any, error) {
		f, err := parseLiveFilter(r.URL.Query())
		if err != nil {
			return nil, err
		}
		p := s.Picture()
		if p == nil {
			return nil, fmt.Errorf("live picture: %w", model.ErrUnavailable)
		}
		b, err := p.SnapshotJSON(f)
		if err != nil {
			return nil, err
		}
		return json.RawMessage(b), nil
	}
}

// streamLive serves /live/stream as Server-Sent Events. It can't use the
// endpoint/serve pattern: it writes many times, for minutes.
func streamLive(s LiveStream, log *slog.Logger, m *metrics.Metrics) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Every error is answered before the first byte of the stream, so
		// it can still be a normal problem+json response.
		if _, err := url.ParseQuery(r.URL.RawQuery); err != nil {
			writeError(w, r, log, badParam("query", "malformed query string: %v", err))
			return
		}
		f, err := parseLiveFilter(r.URL.Query())
		if err != nil {
			writeError(w, r, log, err)
			return
		}
		sub, first, err := s.Subscribe(r.Context())
		switch {
		case errors.Is(err, stream.ErrFull):
			w.Header().Set("Retry-After", streamRetryAfter)
			writeProblem(w, http.StatusServiceUnavailable, "too many live stream clients, try again shortly")
			return
		case errors.Is(err, stream.ErrClosed):
			w.Header().Set("Retry-After", streamRetryAfter)
			writeProblem(w, http.StatusServiceUnavailable, "the live stream is not running")
			return
		case err != nil: // the client left while subscribing
			return
		}
		defer sub.Close()

		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("X-Accel-Buffering", "no") // tells nginx not to buffer the stream
		h.Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)

		// http.ResponseController reaches the connection behind w, even
		// through middleware wrappers that implement Unwrap. Flush pushes
		// what has been written to the client now, instead of when the
		// server's buffer fills; SetWriteDeadline bounds one write.
		rc := http.NewResponseController(w)
		out := &sseWriter{w: w, rc: rc, m: m, filter: f}
		// Runs before the deferred sub.Close above (defers run last-in,
		// first-out), so the cut-off below can't touch a finished response.
		defer out.finish()

		// When the hub lets go of this client (too slow, or shutting
		// down), a write may be blocked on a client that has stopped
		// reading: cut it short instead of waiting out writeTimeout. The
		// goroutine ends with the request: the server cancels r.Context()
		// once the handler returns.
		go func() {
			select {
			case <-sub.Gone():
				out.cut()
			case <-r.Context().Done():
			}
		}()

		if err := out.connect(first); err != nil {
			return
		}
		lastPoll := first.PollID()

		// A Ticker delivers a tick on its channel every interval until
		// stopped; defer Stop releases it when the handler returns.
		ping := time.NewTicker(pingInterval)
		defer ping.Stop()
		for {
			select {
			case <-r.Context().Done():
				// The client disconnected (the server cancels the request
				// context when the connection closes). Unsubscribe via the
				// deferred sub.Close and return.
				return
			case p, ok := <-sub.C():
				if !ok {
					// The hub closed the channel: this client fell behind,
					// or the API is shutting down. Ending the response lets
					// http.Server.Shutdown finish.
					return
				}
				// status always; snapshot only for a new poll, so a timer
				// refresh with the same poll_id sends status only.
				changed := !samePoll(p.PollID(), lastPoll)
				if err := out.picture(nil, p, changed); err != nil {
					return
				}
				lastPoll = p.PollID()
			case <-ping.C:
				if err := out.comment("ping"); err != nil {
					return
				}
			}
		}
	}
}

func samePoll(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sseWriter writes SSE frames: "field: value" lines, a blank line ending
// each event, and flushes after each.
type sseWriter struct {
	w      io.Writer
	rc     *http.ResponseController
	m      *metrics.Metrics
	filter stream.Filter

	// mu orders deadline changes between the handler and the cut-off
	// goroutine: once stopped, no send sets a fresh deadline.
	mu      sync.Mutex
	stopped bool
}

// errStopped is returned by send after cut or finish.
var errStopped = errors.New("live stream: stopped")

// cut stops the stream from another goroutine: it fails a write in
// progress at once (a past deadline; connection deadlines may be set
// concurrently with a write) and every later send.
func (s *sseWriter) cut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	s.stopped = true
	_ = s.rc.SetWriteDeadline(time.Now())
}

// finish runs when the handler returns. A deadline left on the connection
// would cut a later request on the same keep-alive connection, so it is
// cleared, unless the stream was cut (that connection is closed anyway).
// (The error is ErrNotSupported for writers without deadlines, e.g. tests.)
func (s *sseWriter) finish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped {
		s.stopped = true
		_ = s.rc.SetWriteDeadline(time.Time{})
	}
}

// connect sends the opening sequence: retry, status, snapshot.
func (s *sseWriter) connect(p *stream.Picture) error {
	buf := []byte("retry: " + strconv.Itoa(retryMillis) + "\n\n")
	return s.picture(buf, p, true)
}

// picture sends status, then the snapshot if withSnapshot, after
// whatever buf already holds.
func (s *sseWriter) picture(buf []byte, p *stream.Picture, withSnapshot bool) error {
	buf = appendEvent(buf, "", "status", p.StatusJSON())
	events := []string{"status"}
	if withSnapshot {
		snap, err := p.SnapshotJSON(s.filter)
		if err != nil {
			return err
		}
		id := ""
		if p.PollID() != nil {
			id = strconv.FormatInt(*p.PollID(), 10)
		}
		buf = appendEvent(buf, id, "snapshot", snap)
		events = append(events, "snapshot")
	}
	if err := s.send(buf); err != nil {
		return err
	}
	for _, e := range events {
		s.m.StreamEvent(e)
	}
	return nil
}

// comment sends ": text", which EventSource ignores; proxies see traffic.
func (s *sseWriter) comment(text string) error {
	return s.send([]byte(": " + text + "\n\n"))
}

// appendEvent formats one event. data must be one line: compact JSON
// (json.Marshal escapes newlines inside strings) always is.
func appendEvent(buf []byte, id, event string, data []byte) []byte {
	if id != "" {
		buf = append(buf, "id: "+id+"\n"...)
	}
	buf = append(buf, "event: "+event+"\n"+"data: "...)
	buf = append(buf, data...)
	return append(buf, "\n\n"...)
}

// send writes buf under a deadline and flushes.
func (s *sseWriter) send(buf []byte) error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return errStopped
	}
	_ = s.rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	s.mu.Unlock()
	if _, err := s.w.Write(buf); err != nil {
		return err
	}
	return s.rc.Flush()
}
