// Package live is the live layer (docs/specs/live-ingestion.md): the
// PositionSource contract, the simulator behind LIVE_SOURCE=replay, and the
// service that answers /live/status and /live/aircraft.
package live

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PositionSource delivers aircraft positions. The poller depends only on
// this interface, so the simulator (M5) and real feeds (M6) are
// interchangeable.
type PositionSource interface {
	Name() string // "replay", "opensky", "adsblol" or "recorded"
	// Fetch returns the aircraft inside area, boundaries inclusive.
	Fetch(ctx context.Context, area BBox) (Snapshot, error)
}

// BBox is a longitude/latitude box in degrees. MinLon <= MaxLon: boxes that
// cross the antimeridian are not supported (split them in two).
type BBox struct{ MinLon, MinLat, MaxLon, MaxLat float64 }

// World is the whole globe.
var World = BBox{MinLon: -180, MinLat: -90, MaxLon: 180, MaxLat: 90}

// Contains reports whether (lat, lon) is inside b, boundaries included.
func (b BBox) Contains(lat, lon float64) bool {
	return lat >= b.MinLat && lat <= b.MaxLat && lon >= b.MinLon && lon <= b.MaxLon
}

// String formats b the way ParseBBox reads it.
func (b BBox) String() string {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	return f(b.MinLon) + "," + f(b.MinLat) + "," + f(b.MaxLon) + "," + f(b.MaxLat)
}

// ErrBadBBox is wrapped by every ParseBBox error.
var ErrBadBBox = errors.New("invalid bbox")

// ParseBBox reads "minLon,minLat,maxLon,maxLat": exactly 4 finite numbers,
// latitudes in [-90, 90], longitudes in [-180, 180], min <= max.
func ParseBBox(s string) (BBox, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return BBox{}, fmt.Errorf("%w: want 4 comma-separated numbers minLon,minLat,maxLon,maxLat, got %q", ErrBadBBox, s)
	}
	var v [4]float64
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return BBox{}, fmt.Errorf("%w: %q is not a number", ErrBadBBox, p)
		}
		v[i] = f
	}
	b := BBox{MinLon: v[0], MinLat: v[1], MaxLon: v[2], MaxLat: v[3]}
	switch {
	case b.MinLon < -180 || b.MaxLon > 180 || b.MinLon > 180 || b.MaxLon < -180:
		return BBox{}, fmt.Errorf("%w: longitudes must be in [-180, 180]", ErrBadBBox)
	case b.MinLat < -90 || b.MaxLat > 90 || b.MinLat > 90 || b.MaxLat < -90:
		return BBox{}, fmt.Errorf("%w: latitudes must be in [-90, 90]", ErrBadBBox)
	case b.MinLat > b.MaxLat:
		return BBox{}, fmt.Errorf("%w: minLat > maxLat", ErrBadBBox)
	case b.MinLon > b.MaxLon:
		return BBox{}, fmt.Errorf("%w: minLon > maxLon (boxes across the antimeridian are not supported: split them in two)", ErrBadBBox)
	}
	return b, nil
}

// Snapshot is one answer from a source.
type Snapshot struct {
	ObservedAt       time.Time // the source's time for this snapshot (UTC, whole seconds)
	States           []State
	CreditsRemaining *int // nil when the source has no credit system
}

// State is one aircraft's report.
type State struct {
	ICAO24, Callsign, OriginCountry string // callsign/country "" when unknown
	Lat, Lon                        float64
	BaroAltitudeM, VelocityMS       *float64 // nil when unknown
	HeadingDeg, VerticalRateMS      *float64
	OnGround                        bool
	ObservedAt                      time.Time    // per state; may be older than Snapshot.ObservedAt
	Privacy                         PrivacyFlags // set by sources that know it (adsb.lol); 0 otherwise
}

// PrivacyFlags marks aircraft whose owners opted out of public tracking
// (docs/specs/live-sources.md §5). The poller never stores them.
type PrivacyFlags uint8

// Privacy programmes. iota counts up inside a const block, so these are
// 1 and 2: one bit each, combined with |, tested with &.
const (
	PrivacyPIA  PrivacyFlags = 1 << iota // FAA Privacy ICAO Address programme
	PrivacyLADD                          // FAA Limiting Aircraft Data Displayed
)

// Coster is an optional interface: a source whose polls cost credits
// implements it, and the poller uses it for pacing unless
// LIVE_CREDITS_PER_POLL is set. The poller checks with a type assertion,
// src.(Coster), so sources without credits don't need the method.
type Coster interface {
	CreditsPerPoll(area BBox) int
}

// Filter decides which states may be stored. The poller applies it after
// Valid and before recording and writing; reason is a short metric label
// ("pia", "ladd", "optout") when ok is false.
type Filter interface {
	Keep(s State) (ok bool, reason string)
}

// Recorder stores snapshots after filtering, for recorded replay
// (live-sources.md §6). An error is logged and counted, never fatal.
type Recorder interface {
	Record(ctx context.Context, snap Snapshot) error
}

var icao24Re = regexp.MustCompile(`^[0-9a-f]{6}$`)

// Valid reports whether the poller may store s: a lowercase 6-digit hex
// address and an in-range, finite position.
func (s State) Valid() bool {
	return icao24Re.MatchString(s.ICAO24) &&
		!math.IsNaN(s.Lat) && !math.IsNaN(s.Lon) &&
		s.Lat >= -90 && s.Lat <= 90 && s.Lon >= -180 && s.Lon <= 180
}

// ErrRateLimited is returned (wrapped with %w) when the source refuses a
// request for exceeding its limits. A source that knows when to come back
// returns a *RateLimitError, which matches ErrRateLimited with errors.Is.
var ErrRateLimited = errors.New("rate limited")

// RateLimitError is a rate limit with the source's Retry-After.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limited (retry after %s)", e.RetryAfter)
}

// Is makes errors.Is(err, ErrRateLimited) true for a *RateLimitError: a
// type can customise how errors.Is compares by having this method.
func (e *RateLimitError) Is(target error) bool { return target == ErrRateLimited }

// Source names (LIVE_SOURCE).
const (
	SourceReplay   = "replay"   // the simulator (M5)
	SourceOpenSky  = "opensky"  // OpenSky Network REST API
	SourceADSBLol  = "adsblol"  // adsb.lol REST API
	SourceRecorded = "recorded" // playback of local recordings
)

// CheckSourceName validates LIVE_SOURCE.
func CheckSourceName(name string) error {
	switch name {
	case SourceReplay, SourceOpenSky, SourceADSBLol, SourceRecorded:
		return nil
	default:
		return fmt.Errorf("LIVE_SOURCE %q: want replay, opensky, adsblol or recorded", name)
	}
}

// Simulated reports whether a source's data is not live now: the
// simulator and recorded playback (/live/status "simulated").
func Simulated(source string) bool {
	return source == SourceReplay || source == SourceRecorded
}
