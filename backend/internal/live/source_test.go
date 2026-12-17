package live

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParseBBox(t *testing.T) {
	ok := map[string]BBox{
		"-25,10,65,72":          {-25, 10, 65, 72},
		"-180,-90,180,90":       World,
		" 1.5, 2 ,3,4":          {1.5, 2, 3, 4},
		"34.8867,32,34.8867,32": {34.8867, 32, 34.8867, 32},
	}
	for in, want := range ok {
		got, err := ParseBBox(in)
		if err != nil || got != want {
			t.Errorf("ParseBBox(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	bad := []string{"", "1,2,3", "1,2,3,4,5", "a,2,3,4", "NaN,2,3,4", "Inf,2,3,4",
		"-181,0,0,1", "0,0,181,1", "0,-91,1,1", "0,0,1,91", "0,5,1,4", "10,0,-10,1", "1,,3,4"}
	for _, in := range bad {
		if _, err := ParseBBox(in); !errors.Is(err, ErrBadBBox) {
			t.Errorf("ParseBBox(%q): err %v, want ErrBadBBox", in, err)
		}
	}
	if b, _ := ParseBBox("-25,10,65,72"); b.String() != "-25,10,65,72" {
		t.Errorf("String %q", b.String())
	}
}

func TestRateLimitError(t *testing.T) {
	err := fmt.Errorf("opensky: %w", &RateLimitError{RetryAfter: time.Minute})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatal("RateLimitError must match ErrRateLimited")
	}
	var rl *RateLimitError
	if !errors.As(err, &rl) || rl.RetryAfter != time.Minute {
		t.Fatal("errors.As")
	}
}

func TestCheckSourceName(t *testing.T) {
	for _, n := range []string{"replay", "opensky", "adsblol", "recorded"} {
		if err := CheckSourceName(n); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
	}
	for _, n := range []string{"x", "", "OpenSky"} {
		if err := CheckSourceName(n); err == nil || !strings.Contains(err.Error(), "recorded") {
			t.Fatalf("%q: %v", n, err)
		}
	}
}

func TestSimulated(t *testing.T) {
	for src, want := range map[string]bool{"replay": true, "recorded": true, "opensky": false, "adsblol": false} {
		if Simulated(src) != want {
			t.Errorf("%s: want %v", src, want)
		}
	}
}

func TestStateValid(t *testing.T) {
	good := State{ICAO24: "4b1a2c", Lat: 10, Lon: 20}
	if !good.Valid() {
		t.Fatal("good state invalid")
	}
	for _, s := range []State{
		{ICAO24: "4B1A2C", Lat: 10, Lon: 20},
		{ICAO24: "4b1a2", Lat: 10, Lon: 20},
		{ICAO24: "4b1a2c", Lat: 91, Lon: 20},
		{ICAO24: "4b1a2c", Lat: 10, Lon: -181},
	} {
		if s.Valid() {
			t.Errorf("%+v valid", s)
		}
	}
}
