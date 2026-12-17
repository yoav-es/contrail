// Package privacy keeps aircraft whose owners opted out of public tracking
// out of the database (docs/specs/live-sources.md §5): the FAA's PIA and
// LADD programmes, as flagged by the source or listed by adsb.lol, and a
// local opt-out file. Such aircraft are dropped, not anonymised.
package privacy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
)

// Drop reasons, in the order they are checked; they are metric labels.
const (
	ReasonPIA    = "pia"
	ReasonLADD   = "ladd"
	ReasonOptOut = "optout"
)

// Filter is the live.Filter the poller applies. The zero value keeps
// everything without flags; Lists and OptOut are both optional.
type Filter struct {
	Lists  *Lists          // nil: no PIA/LADD lists, only the source's flags
	OptOut map[string]bool // ICAO24 addresses from the opt-out file
}

// Keep reports whether s may be stored, and if not, the first reason that
// matched.
func (f *Filter) Keep(s live.State) (ok bool, reason string) {
	var pia, ladd map[string]bool
	if f.Lists != nil {
		if l := f.Lists.cur.Load(); l != nil { // nil until the first successful load
			pia, ladd = l.pia, l.ladd
		}
	}
	switch {
	case s.Privacy&live.PrivacyPIA != 0 || pia[s.ICAO24]:
		return false, ReasonPIA
	case s.Privacy&live.PrivacyLADD != 0 || ladd[s.ICAO24]:
		return false, ReasonLADD
	case f.OptOut[s.ICAO24]: // indexing a nil map is fine: it reads as empty
		return false, ReasonOptOut
	}
	return true, ""
}

// sets is one loaded pair of lists. It is never changed after it is
// built, so readers need no lock: Lists swaps whole sets atomically.
type sets struct{ pia, ladd map[string]bool }

// Loader fetches one list ("pia" or "ladd") and returns its addresses.
// adsblol.ListClient.Fetch is one.
type Loader func(ctx context.Context, list string) ([]string, error)

// ListsConfig configures Lists.
type ListsConfig struct {
	Load    Loader
	Refresh time.Duration // LIVE_PRIVACY_REFRESH
	Clock   clock.Clock   // default clock.Real
	Log     *slog.Logger  // default slog.Default()
	// OnUpdate, if set, is called after each successful refresh with the
	// list sizes and the time; cmd/poller sets the metrics with it.
	OnUpdate func(pia, ladd int, at time.Time)
}

// Lists holds the PIA and LADD lists and refreshes them.
//
// atomic.Pointer lets the poll read the current sets while the refresh
// goroutine replaces them, without a mutex: Load and Store of a pointer
// are atomic, and the sets it points to are never modified.
type Lists struct {
	cfg ListsConfig
	cur atomic.Pointer[sets]
}

// NewLists returns Lists with nothing loaded yet; call Refresh, then Run.
func NewLists(cfg ListsConfig) *Lists {
	if cfg.Clock == nil {
		cfg.Clock = clock.Real{}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Lists{cfg: cfg}
}

// Loaded reports whether a refresh has ever succeeded.
func (l *Lists) Loaded() bool { return l.cur.Load() != nil }

// Refresh loads both lists. On any failure it keeps the previous ones,
// logs a warning and returns the error; the poller keeps polling either
// way (availability wins; the age metric shows the gap).
func (l *Lists) Refresh(ctx context.Context) error {
	next := &sets{}
	for _, it := range []struct {
		name string
		dst  *map[string]bool
	}{{ReasonPIA, &next.pia}, {ReasonLADD, &next.ladd}} {
		addrs, err := l.cfg.Load(ctx, it.name)
		if err != nil {
			err = fmt.Errorf("privacy list %s: %w", it.name, err)
			l.cfg.Log.WarnContext(ctx, "privacy lists not refreshed, keeping the previous ones",
				"err", err, "loaded_before", l.Loaded())
			return err
		}
		m := make(map[string]bool, len(addrs))
		for _, a := range addrs {
			m[strings.ToLower(a)] = true
		}
		*it.dst = m
	}
	l.cur.Store(next)
	if l.cfg.OnUpdate != nil {
		l.cfg.OnUpdate(len(next.pia), len(next.ladd), l.cfg.Clock.Now())
	}
	l.cfg.Log.InfoContext(ctx, "privacy lists refreshed", "pia", len(next.pia), "ladd", len(next.ladd))
	return nil
}

// Run refreshes every Refresh until ctx is cancelled. Start it in a
// goroutine after the first Refresh.
func (l *Lists) Run(ctx context.Context) {
	t := l.cfg.Clock.NewTimer(l.cfg.Refresh)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			_ = l.Refresh(ctx) // Refresh logs its own failure
			t.Reset(l.cfg.Refresh)
		}
	}
}

var hexRe = regexp.MustCompile(`^[0-9a-fA-F]{6}$`)

// ParseOptOut reads an opt-out file: one ICAO24 address in hex per line,
// any case. Blank lines and text after # are ignored; anything else is an
// error naming the line.
func ParseOptOut(r io.Reader) (map[string]bool, error) {
	out := map[string]bool{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !hexRe.MatchString(line) {
			return nil, fmt.Errorf("line %d: %q is not an ICAO24 address (6 hex digits)", n, line)
		}
		out[strings.ToLower(line)] = true
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// LoadOptOut reads the opt-out file at path.
func LoadOptOut(path string) (map[string]bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("LIVE_OPTOUT_FILE: %w", err)
	}
	defer func() { _ = f.Close() }()
	m, err := ParseOptOut(f)
	if err != nil {
		return nil, fmt.Errorf("LIVE_OPTOUT_FILE %s: %w", path, err)
	}
	return m, nil
}
