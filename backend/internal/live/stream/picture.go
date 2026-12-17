package stream

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/model"
)

// Picture is one immutable view of the live layer: every aircraft seen in
// the last live.PictureMaxAge plus the status, read together after a poll.
// It is shared by every client, so nothing may change it after NewPicture;
// the only mutable part is the encoding cache, guarded by its mutex.
type Picture struct {
	snap       model.LiveSnapshot // all aircraft; clients see filtered copies
	status     model.LiveStatus
	statusJSON []byte

	mu    sync.Mutex
	cache map[Filter][]byte // encoded snapshots, by filter
}

// Filter is one client's view of the picture: a box or an area, and a
// maximum age. It is a comparable struct (only numbers), so it can be a map
// key.
type Filter struct {
	BBox    live.BBox
	Area    Area // the zero Area means no area: only the box applies
	MaxAgeS int64
}

// Area is a circle on the earth: aircraft within RadiusM metres
// (great-circle distance) of the centre. RadiusM 0 means "not set".
type Area struct {
	Lat, Lon, RadiusM float64
}

// contains reports whether a position passes the box and, if set, the area.
func (f Filter) contains(lat, lon float64) bool {
	if !f.BBox.Contains(lat, lon) {
		return false
	}
	return f.Area.RadiusM == 0 || live.Distance(f.Area.Lat, f.Area.Lon, lat, lon) <= f.Area.RadiusM
}

// DefaultMaxAgeS is the stream's and /live/snapshot's default max_age_s.
const DefaultMaxAgeS = 600

// maxCachedFilters bounds the encoding cache: clients choose their boxes
// freely, and an unbounded map would grow with every new one. Most clients
// (the web app) use the default filter, so a few entries cover them.
const maxCachedFilters = 32

// NewPicture builds a picture. snap.Items must not be nil.
func NewPicture(snap model.LiveSnapshot, status model.LiveStatus) (*Picture, error) {
	b, err := json.Marshal(status)
	if err != nil {
		return nil, fmt.Errorf("encode status: %w", err)
	}
	return &Picture{snap: snap, status: status, statusJSON: b, cache: map[Filter][]byte{}}, nil
}

// emptyPicture is the picture before anything could be read: no poll, no
// aircraft, status no_data.
func emptyPicture(now time.Time) *Picture {
	p, _ := NewPicture( // a fixed status always encodes
		model.LiveSnapshot{AsOf: now.UTC(), Items: []model.LiveAircraft{}},
		model.LiveStatus{State: "no_data"},
	)
	return p
}

// PollID is the poll the picture comes from; nil before the first one.
func (p *Picture) PollID() *int64 { return p.snap.PollID }

// Status is the /live/status read with the picture.
func (p *Picture) Status() model.LiveStatus { return p.status }

// StatusJSON is Status, encoded once for every client.
func (p *Picture) StatusJSON() []byte { return p.statusJSON }

// Snapshot returns the picture seen through f: the aircraft inside the box
// (and the area, if set) whose age_s (relative to as_of) is at most f.MaxAgeS. Truncated is the
// picture's: whether more than live.PictureLimit aircraft were seen.
func (p *Picture) Snapshot(f Filter) model.LiveSnapshot {
	out := p.snap
	out.Items = make([]model.LiveAircraft, 0, len(p.snap.Items))
	for _, a := range p.snap.Items {
		if a.AgeS <= f.MaxAgeS && f.contains(a.Location.Lat, a.Location.Lon) {
			out.Items = append(out.Items, a)
		}
	}
	return out
}

// SnapshotJSON is Snapshot(f) encoded as compact JSON. Encodings are
// cached, so 300 clients with the same filter cost one encoding.
func (p *Picture) SnapshotJSON(f Filter) ([]byte, error) {
	p.mu.Lock()
	b, ok := p.cache[f]
	p.mu.Unlock()
	if ok {
		return b, nil
	}
	// Encode outside the lock: two clients may both encode the same
	// filter once, which is cheaper than making every client wait.
	b, err := json.Marshal(p.Snapshot(f))
	if err != nil {
		return nil, fmt.Errorf("encode snapshot: %w", err)
	}
	p.mu.Lock()
	if len(p.cache) < maxCachedFilters {
		p.cache[f] = b
	}
	p.mu.Unlock()
	return b, nil
}
