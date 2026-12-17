package privacy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
)

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// staticLoader serves fixed lists, or err.
type staticLoader struct {
	mu    sync.Mutex
	lists map[string][]string
	err   error
	calls int
}

func (s *staticLoader) load(_ context.Context, list string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.lists[list], nil
}

func TestKeepReasonsAndOrder(t *testing.T) {
	ld := &staticLoader{lists: map[string][]string{"pia": {"aaaaaa", "dddddd"}, "ladd": {"bbbbbb", "dddddd", "EEEEEE"}}}
	lists := NewLists(ListsConfig{Load: ld.load, Log: discard()})
	if err := lists.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	f := &Filter{Lists: lists, OptOut: map[string]bool{"cccccc": true, "dddddd": true, "eeeeee": true, "ffffff": true}}
	for _, tc := range []struct {
		s      live.State
		reason string
	}{
		{live.State{ICAO24: "aaaaaa"}, ReasonPIA},
		{live.State{ICAO24: "bbbbbb"}, ReasonLADD},
		{live.State{ICAO24: "cccccc"}, ReasonOptOut},
		{live.State{ICAO24: "dddddd"}, ReasonPIA},  // on all three: pia first
		{live.State{ICAO24: "eeeeee"}, ReasonLADD}, // ladd before optout; list entries are lowercased
		{live.State{ICAO24: "ffffff", Privacy: live.PrivacyLADD}, ReasonLADD},
		{live.State{ICAO24: "ffffff", Privacy: live.PrivacyPIA | live.PrivacyLADD}, ReasonPIA},
		{live.State{ICAO24: "bbbbbb", Privacy: live.PrivacyPIA}, ReasonPIA}, // the flag beats the ladd list
		{live.State{ICAO24: "123456"}, ""},
	} {
		ok, reason := f.Keep(tc.s)
		if ok != (tc.reason == "") || reason != tc.reason {
			t.Errorf("%+v: ok %v reason %q, want %q", tc.s, ok, reason, tc.reason)
		}
	}
}

func TestKeepWithoutLists(t *testing.T) {
	never := NewLists(ListsConfig{Load: (&staticLoader{err: errors.New("down")}).load, Log: discard()})
	_ = never.Refresh(context.Background())
	for _, f := range []*Filter{{}, {Lists: never}} {
		if ok, _ := f.Keep(live.State{ICAO24: "aaaaaa"}); !ok {
			t.Error("dropped without any list")
		}
		if ok, r := f.Keep(live.State{ICAO24: "aaaaaa", Privacy: live.PrivacyPIA}); ok || r != ReasonPIA {
			t.Error("flag ignored without lists")
		}
	}
}

func TestRefresh(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFake(t0)
	ld := &staticLoader{lists: map[string][]string{"pia": {"aaaaaa"}, "ladd": {"bbbbbb", "cccccc"}}}
	type update struct {
		pia, ladd int
		at        time.Time
	}
	updates := make(chan update, 10)
	lists := NewLists(ListsConfig{Load: ld.load, Refresh: 30 * time.Minute, Clock: clk, Log: discard(),
		OnUpdate: func(p, l int, at time.Time) { updates <- update{p, l, at} }})
	if lists.Loaded() {
		t.Fatal("loaded before the first refresh")
	}
	if err := lists.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if u := <-updates; u != (update{1, 2, t0}) {
		t.Fatalf("update %+v", u)
	}
	f := &Filter{Lists: lists}

	// A failed refresh keeps the previous lists and reports nothing.
	ld.mu.Lock()
	ld.err = errors.New("HTTP 503")
	ld.mu.Unlock()
	if err := lists.Refresh(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	if ok, _ := f.Keep(live.State{ICAO24: "aaaaaa"}); ok || len(updates) != 0 {
		t.Fatal("previous lists lost")
	}

	// Run refreshes on the timer.
	ld.mu.Lock()
	ld.err, ld.lists = nil, map[string][]string{"pia": {"dddddd"}, "ladd": nil}
	ld.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { lists.Run(ctx); close(done) }()
	waitTimers(t, clk)
	clk.Advance(30 * time.Minute)
	select {
	case u := <-updates:
		if u != (update{1, 0, t0.Add(30 * time.Minute)}) {
			t.Fatalf("update %+v", u)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no refresh after the period")
	}
	if ok, _ := f.Keep(live.State{ICAO24: "aaaaaa"}); !ok {
		t.Error("old entry still listed")
	}
	if ok, _ := f.Keep(live.State{ICAO24: "dddddd"}); ok {
		t.Error("new entry not listed")
	}
	cancel()
	<-done
}

// waitTimers waits until the goroutine under test has armed its timer, so
// Advance can fire it.
func waitTimers(t *testing.T, clk *clock.Fake) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for clk.Timers() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timer never armed")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestParseOptOut(t *testing.T) {
	got, err := ParseOptOut(strings.NewReader("# owners who asked\n\n4B1A2C\n  aaaaaa  # trailing comment\n\t\n#only a comment\nAbCdEf\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !got["4b1a2c"] || !got["aaaaaa"] || !got["abcdef"] {
		t.Fatalf("%v", got)
	}
	for in, line := range map[string]string{
		"aaaaaa\nbbbbb\n":         "line 2",
		"aaaaaa\n\n# x\nzzzzzz\n": "line 4",
		"aaaaaa bbbbbb\n":         "line 1",
		"0x4b1a2c":                "line 1",
		"aaaaaa\n4b1a2c1\n":       "line 2",
	} {
		if _, err := ParseOptOut(strings.NewReader(in)); err == nil || !strings.Contains(err.Error(), line) {
			t.Errorf("%q: %v, want an error naming %s", in, err, line)
		}
	}
}

func TestLoadOptOut(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "optout.txt")
	if err := os.WriteFile(p, []byte("aaaaaa\nnope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOptOut(p); err == nil || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), "LIVE_OPTOUT_FILE") {
		t.Fatalf("%v", err)
	}
	if _, err := LoadOptOut(filepath.Join(dir, "missing.txt")); err == nil {
		t.Fatal("missing file: want an error")
	}
}
