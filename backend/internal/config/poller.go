package config

import (
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
)

// Poller is the configuration of cmd/poller (docs/specs/live-ingestion.md §5).
type Poller struct {
	DatabaseURL string
	LogLevel    slog.Level
	// MetricsAddr is the Prometheus listener (POLLER_METRICS_ADDR); "" turns it off.
	MetricsAddr string

	Source         string        // LIVE_SOURCE
	BBox           live.BBox     // LIVE_BBOX
	PollInterval   time.Duration // LIVE_POLL_INTERVAL
	FetchTimeout   time.Duration // LIVE_FETCH_TIMEOUT
	MaxBackoff     time.Duration // LIVE_MAX_BACKOFF
	CreditsPerPoll int           // LIVE_CREDITS_PER_POLL
	Retention      time.Duration // LIVE_RETENTION
	SimAircraft    int           // LIVE_SIM_AIRCRAFT
	SimSeed        int64         // LIVE_SIM_SEED
}

// MaxSimAircraft bounds LIVE_SIM_AIRCRAFT (the simulator could go to 2^24
// addresses; this keeps a typo from eating the machine).
const MaxSimAircraft = 100000

// PollerFromEnv builds the poller configuration; pass os.LookupEnv.
// LIVE_SOURCE=opensky or adsblol fails here, at startup: they arrive in M6.
func PollerFromEnv(lookup func(string) (string, bool)) (Poller, error) {
	get := func(k string) string { v, _ := lookup(k); return v }

	cfg := Poller{
		DatabaseURL: get("DATABASE_URL"),
		MetricsAddr: ":9092",
		Source:      valueOr(get("LIVE_SOURCE"), "replay"),
	}
	if v, ok := lookup("POLLER_METRICS_ADDR"); ok {
		cfg.MetricsAddr = v // "" on purpose: no metrics listener
	}
	if cfg.DatabaseURL == "" {
		return Poller{}, fmt.Errorf("DATABASE_URL: %w", ErrMissing)
	}
	var err error
	if cfg.LogLevel, err = parseLevel(valueOr(get("LOG_LEVEL"), "info")); err != nil {
		return Poller{}, err
	}
	if err := live.CheckSourceName(cfg.Source); err != nil {
		return Poller{}, err
	}
	if cfg.BBox, err = live.ParseBBox(valueOr(get("LIVE_BBOX"), "-25,10,65,72")); err != nil {
		return Poller{}, fmt.Errorf("LIVE_BBOX: %w", err)
	}

	durations := []struct {
		name string
		def  string
		dst  *time.Duration
	}{
		{"LIVE_POLL_INTERVAL", "60s", &cfg.PollInterval},
		{"LIVE_FETCH_TIMEOUT", "20s", &cfg.FetchTimeout},
		{"LIVE_MAX_BACKOFF", "10m", &cfg.MaxBackoff},
		{"LIVE_RETENTION", "48h", &cfg.Retention},
	}
	for _, d := range durations {
		raw := valueOr(get(d.name), d.def)
		v, err := time.ParseDuration(raw)
		if err != nil || v <= 0 {
			return Poller{}, fmt.Errorf("%s %q: want a positive duration such as %s", d.name, raw, d.def)
		}
		*d.dst = v
	}

	if cfg.CreditsPerPoll, err = intIn(get, "LIVE_CREDITS_PER_POLL", "4", 1, 1000); err != nil {
		return Poller{}, err
	}
	if cfg.SimAircraft, err = intIn(get, "LIVE_SIM_AIRCRAFT", "6000", 1, MaxSimAircraft); err != nil {
		return Poller{}, err
	}
	raw := valueOr(get("LIVE_SIM_SEED"), "1")
	if cfg.SimSeed, err = strconv.ParseInt(raw, 10, 64); err != nil {
		return Poller{}, fmt.Errorf("LIVE_SIM_SEED %q: want an integer", raw)
	}
	return cfg, nil
}

func intIn(get func(string) string, name, def string, lo, hi int) (int, error) {
	raw := valueOr(get(name), def)
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s %q: want an integer from %d to %d", name, raw, lo, hi)
	}
	return n, nil
}
