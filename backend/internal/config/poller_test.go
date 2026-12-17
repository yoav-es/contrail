package config

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
)

func TestPollerFromEnvDefaults(t *testing.T) {
	got, err := PollerFromEnv(lookupIn(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil {
		t.Fatal(err)
	}
	want := Poller{
		DatabaseURL: "postgres://x", LogLevel: slog.LevelInfo, MetricsAddr: ":9092",
		Source: "replay", BBox: live.BBox{MinLon: -25, MinLat: 10, MaxLon: 65, MaxLat: 72},
		PollInterval: 60 * time.Second, FetchTimeout: 20 * time.Second, MaxBackoff: 10 * time.Minute,
		CreditsPerPoll: 4, Retention: 48 * time.Hour, SimAircraft: 6000, SimSeed: 1,
	}
	if got != want {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestPollerFromEnvOverrides(t *testing.T) {
	got, err := PollerFromEnv(lookupIn(map[string]string{
		"DATABASE_URL": "postgres://x", "LOG_LEVEL": "debug", "POLLER_METRICS_ADDR": "",
		"LIVE_BBOX": "0,0,10,10", "LIVE_POLL_INTERVAL": "5s", "LIVE_FETCH_TIMEOUT": "3s",
		"LIVE_MAX_BACKOFF": "1m", "LIVE_CREDITS_PER_POLL": "2", "LIVE_RETENTION": "24h",
		"LIVE_SIM_AIRCRAFT": "100", "LIVE_SIM_SEED": "-7",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got.MetricsAddr != "" || got.LogLevel != slog.LevelDebug || got.BBox != (live.BBox{MaxLon: 10, MaxLat: 10}) ||
		got.PollInterval != 5*time.Second || got.FetchTimeout != 3*time.Second || got.MaxBackoff != time.Minute ||
		got.CreditsPerPoll != 2 || got.Retention != 24*time.Hour || got.SimAircraft != 100 || got.SimSeed != -7 {
		t.Fatalf("%+v", got)
	}
}

func TestPollerFromEnvErrors(t *testing.T) {
	base := func(k, v string) map[string]string { return map[string]string{"DATABASE_URL": "postgres://x", k: v} }
	if _, err := PollerFromEnv(lookupIn(map[string]string{})); !errors.Is(err, ErrMissing) {
		t.Errorf("no DATABASE_URL: %v", err)
	}
	for _, src := range []string{"opensky", "adsblol"} {
		_, err := PollerFromEnv(lookupIn(base("LIVE_SOURCE", src)))
		if !errors.Is(err, live.ErrNotImplemented) || !strings.Contains(err.Error(), "M6") {
			t.Errorf("LIVE_SOURCE=%s: %v", src, err)
		}
	}
	for k, v := range map[string]string{
		"LIVE_SOURCE": "radar", "LIVE_BBOX": "1,2,3", "LIVE_POLL_INTERVAL": "0s",
		"LIVE_FETCH_TIMEOUT": "soon", "LIVE_MAX_BACKOFF": "-1m", "LIVE_RETENTION": "x",
		"LIVE_CREDITS_PER_POLL": "0", "LIVE_SIM_AIRCRAFT": "1000000", "LIVE_SIM_SEED": "1.5",
		"LOG_LEVEL": "loud",
	} {
		if _, err := PollerFromEnv(lookupIn(base(k, v))); err == nil {
			t.Errorf("%s=%q: want an error", k, v)
		}
	}
}
