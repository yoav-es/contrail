package config

import (
	"errors"
	"fmt"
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
		CreditsPerPoll: 0, Retention: 48 * time.Hour, SimAircraft: 6000, SimSeed: 1,
		OpenSkyURL: DefaultOpenSkyURL, OpenSkyTokenURL: DefaultOpenSkyTokenURL,
		ADSBLolURL: DefaultADSBLolURL, ADSBLolDailyRequests: 500,
		PrivacyLists: true, PrivacyRefresh: 30 * time.Minute,
		RecordDir: DefaultRecordDir, Recording: DefaultRecordDir,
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
	for k, v := range map[string]string{
		"LIVE_SOURCE": "radar", "LIVE_BBOX": "1,2,3", "LIVE_POLL_INTERVAL": "0s",
		"LIVE_FETCH_TIMEOUT": "soon", "LIVE_MAX_BACKOFF": "-1m", "LIVE_RETENTION": "x",
		"LIVE_CREDITS_PER_POLL": "0", "LIVE_SIM_AIRCRAFT": "1000000", "LIVE_SIM_SEED": "1.5",
		"LOG_LEVEL": "loud", "LIVE_OPENSKY_URL": "opensky-network.org/api",
		"LIVE_OPENSKY_TOKEN_URL": "ftp://x/token", "LIVE_ADSBLOL_URL": "http://", "LIVE_ADSBLOL_DAILY_REQUESTS": "0",
		"LIVE_PRIVACY_LISTS": "on", "LIVE_PRIVACY_REFRESH": "30s", "LIVE_RECORD": "yes",
	} {
		if _, err := PollerFromEnv(lookupIn(base(k, v))); err == nil {
			t.Errorf("%s=%q: want an error", k, v)
		}
	}
}

func TestPollerFromEnvSources(t *testing.T) {
	got, err := PollerFromEnv(lookupIn(map[string]string{
		"DATABASE_URL": "postgres://x", "LIVE_SOURCE": "opensky",
		"OPENSKY_CLIENT_ID": "dummy1", "OPENSKY_CLIENT_SECRET": "s3cret", "ADSBLOL_API_KEY": "k3y",
		"LIVE_OPENSKY_URL": "http://fake:1/api/", "LIVE_OPENSKY_TOKEN_URL": "http://fake:1/token",
		"LIVE_ADSBLOL_URL": "https://fake:2", "LIVE_ADSBLOL_DAILY_REQUESTS": "1000000",
		"LIVE_CREDITS_PER_POLL": "1000", "LIVE_PRIVACY_LISTS": "off", "LIVE_PRIVACY_REFRESH": "1m",
		"LIVE_OPTOUT_FILE": "/data/live/optout.txt", "LIVE_RECORD": "true", "LIVE_RECORD_DIR": "/rec",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got.OpenSkyClientID != "dummy1" || got.OpenSkyClientSecret.Reveal() != "s3cret" || got.ADSBLolAPIKey.Reveal() != "k3y" ||
		got.OpenSkyURL != "http://fake:1/api" || got.OpenSkyTokenURL != "http://fake:1/token" || got.ADSBLolURL != "https://fake:2" ||
		got.ADSBLolDailyRequests != 1000000 || got.CreditsPerPoll != 1000 || got.PrivacyLists ||
		got.PrivacyRefresh != time.Minute || got.OptOutFile != "/data/live/optout.txt" || !got.Record ||
		got.RecordDir != "/rec" || got.Recording != "/rec" {
		t.Fatalf("%+v", got)
	}
	// A dump of the whole config shows no secret.
	for _, dump := range []string{fmt.Sprintf("%v", got), fmt.Sprintf("%+v", got), fmt.Sprintf("%#v", got)} {
		if strings.Contains(dump, "s3cret") || strings.Contains(dump, "k3y") {
			t.Fatalf("secret in %s", dump)
		}
	}
	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("cfg", "secret", got.OpenSkyClientSecret, "cfg", got)
	if strings.Contains(buf.String(), "s3cret") {
		t.Fatalf("secret logged: %s", buf.String())
	}

	for _, src := range []string{"replay", "opensky", "adsblol", "recorded"} {
		got, err := PollerFromEnv(lookupIn(map[string]string{"DATABASE_URL": "postgres://x", "LIVE_SOURCE": src, "LIVE_RECORDING": "/r"}))
		if err != nil || got.Source != src || got.Recording != "/r" {
			t.Errorf("LIVE_SOURCE=%s: %+v %v", src, got, err)
		}
	}
}

func TestPollerFromEnvSourceErrors(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"id without secret":  {"LIVE_SOURCE": "opensky", "OPENSKY_CLIENT_ID": "dummy1"},
		"secret without id":  {"LIVE_SOURCE": "opensky", "OPENSKY_CLIENT_SECRET": "s3cret"},
		"record replay":      {"LIVE_SOURCE": "replay", "LIVE_RECORD": "true"},
		"record recorded":    {"LIVE_SOURCE": "recorded", "LIVE_RECORD": "true"},
		"credits too many":   {"LIVE_CREDITS_PER_POLL": "1001"},
		"requests too many":  {"LIVE_ADSBLOL_DAILY_REQUESTS": "1000001"},
		"unknown source":     {"LIVE_SOURCE": "flightradar"},
		"bad url with a key": {"LIVE_ADSBLOL_URL": "::", "ADSBLOL_API_KEY": "k3y"},
	} {
		env["DATABASE_URL"] = "postgres://x"
		_, err := PollerFromEnv(lookupIn(env))
		if err == nil {
			t.Errorf("%s: want an error", name)
			continue
		}
		if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "k3y") {
			t.Errorf("%s: secret in %q", name, err)
		}
	}
	// Half an OpenSky client is fine for the other sources.
	if _, err := PollerFromEnv(lookupIn(map[string]string{"DATABASE_URL": "postgres://x", "LIVE_SOURCE": "adsblol", "OPENSKY_CLIENT_ID": "dummy1"})); err != nil {
		t.Errorf("adsblol with OPENSKY_CLIENT_ID: %v", err)
	}
	// Recording a real source is allowed.
	if _, err := PollerFromEnv(lookupIn(map[string]string{"DATABASE_URL": "postgres://x", "LIVE_SOURCE": "adsblol", "LIVE_RECORD": "true"})); err != nil {
		t.Errorf("adsblol with LIVE_RECORD: %v", err)
	}
}
