package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
)

// Poller is the configuration of cmd/poller (docs/specs/live-ingestion.md
// §5, docs/specs/live-sources.md §7).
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
	CreditsPerPoll int           // LIVE_CREDITS_PER_POLL; 0 = automatic (source's Coster, else 1)
	Retention      time.Duration // LIVE_RETENTION
	SimAircraft    int           // LIVE_SIM_AIRCRAFT
	SimSeed        int64         // LIVE_SIM_SEED

	OpenSkyClientID     string // OPENSKY_CLIENT_ID
	OpenSkyClientSecret Secret // OPENSKY_CLIENT_SECRET
	OpenSkyURL          string // LIVE_OPENSKY_URL
	OpenSkyTokenURL     string // LIVE_OPENSKY_TOKEN_URL

	ADSBLolAPIKey        Secret // ADSBLOL_API_KEY
	ADSBLolURL           string // LIVE_ADSBLOL_URL
	ADSBLolDailyRequests int    // LIVE_ADSBLOL_DAILY_REQUESTS

	PrivacyLists   bool          // LIVE_PRIVACY_LISTS=adsblol (true) or off
	PrivacyRefresh time.Duration // LIVE_PRIVACY_REFRESH
	OptOutFile     string        // LIVE_OPTOUT_FILE; "" for none

	Record    bool   // LIVE_RECORD
	RecordDir string // LIVE_RECORD_DIR
	Recording string // LIVE_RECORDING (what source "recorded" plays)
}

// Secret is a configuration value that must never be logged. Its String,
// GoString and LogValue methods all print a placeholder, so fmt (%v, %+v,
// %#v) and slog show "[redacted]" even when a whole struct is printed;
// Reveal returns the value for the one place that needs it.
type Secret string

// Reveal returns the secret itself.
func (s Secret) Reveal() string { return string(s) }

func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return "[redacted]"
}

// GoString is used by %#v.
func (s Secret) GoString() string { return strconv.Quote(s.String()) }

// LogValue makes Secret a slog.LogValuer: slog calls it instead of
// formatting the value.
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.String()) }

// MarshalText covers encoding/json (and so slog's JSON handler printing a
// whole struct), which ignores String.
func (s Secret) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// Defaults for the real sources (live-sources.md §7).
const (
	DefaultOpenSkyURL      = "https://opensky-network.org/api"
	DefaultOpenSkyTokenURL = "https://auth.opensky-network.org/auth/realms/opensky-network/protocol/openid-connect/token"
	DefaultADSBLolURL      = "https://api.adsb.lol"
	DefaultRecordDir       = "data/live/recordings"
)

// MaxSimAircraft bounds LIVE_SIM_AIRCRAFT (the simulator could go to 2^24
// addresses; this keeps a typo from eating the machine).
const MaxSimAircraft = 100000

// PollerFromEnv builds the poller configuration; pass os.LookupEnv.
// Every invalid value fails here, at startup, with a message naming the
// variable; secret values never appear in it.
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
	if cfg.BBox, err = live.ParseBBox(valueOr(get("LIVE_BBOX"), "-180,-90,180,90")); err != nil {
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

	if get("LIVE_CREDITS_PER_POLL") != "" { // unset or empty: automatic (0)
		if cfg.CreditsPerPoll, err = intIn(get, "LIVE_CREDITS_PER_POLL", "", 1, 1000); err != nil {
			return Poller{}, err
		}
	}
	if cfg.SimAircraft, err = intIn(get, "LIVE_SIM_AIRCRAFT", "6000", 1, MaxSimAircraft); err != nil {
		return Poller{}, err
	}
	raw := valueOr(get("LIVE_SIM_SEED"), "1")
	if cfg.SimSeed, err = strconv.ParseInt(raw, 10, 64); err != nil {
		return Poller{}, fmt.Errorf("LIVE_SIM_SEED %q: want an integer", raw)
	}
	if err := cfg.sources(get); err != nil {
		return Poller{}, err
	}
	return cfg, nil
}

// sources reads the M6 variables (live-sources.md §7).
func (cfg *Poller) sources(get func(string) string) error {
	cfg.OpenSkyClientID = strings.TrimSpace(get("OPENSKY_CLIENT_ID"))
	cfg.OpenSkyClientSecret = Secret(strings.TrimSpace(get("OPENSKY_CLIENT_SECRET")))
	cfg.ADSBLolAPIKey = Secret(strings.TrimSpace(get("ADSBLOL_API_KEY")))
	if cfg.Source == live.SourceOpenSky && (cfg.OpenSkyClientID == "") != (cfg.OpenSkyClientSecret == "") {
		return errors.New("OPENSKY_CLIENT_ID and OPENSKY_CLIENT_SECRET: set both, or neither for anonymous access")
	}

	urls := []struct {
		name, def string
		dst       *string
	}{
		{"LIVE_OPENSKY_URL", DefaultOpenSkyURL, &cfg.OpenSkyURL},
		{"LIVE_OPENSKY_TOKEN_URL", DefaultOpenSkyTokenURL, &cfg.OpenSkyTokenURL},
		{"LIVE_ADSBLOL_URL", DefaultADSBLolURL, &cfg.ADSBLolURL},
	}
	for _, u := range urls {
		raw := valueOr(get(u.name), u.def)
		p, err := url.Parse(raw)
		if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			return fmt.Errorf("%s %q: want an http or https URL", u.name, raw)
		}
		*u.dst = strings.TrimRight(raw, "/")
	}

	var err error
	if cfg.ADSBLolDailyRequests, err = intIn(get, "LIVE_ADSBLOL_DAILY_REQUESTS", "500", 1, 1000000); err != nil {
		return err
	}

	switch v := valueOr(get("LIVE_PRIVACY_LISTS"), "adsblol"); v {
	case "adsblol":
		cfg.PrivacyLists = true
	case "off":
	default:
		return fmt.Errorf("LIVE_PRIVACY_LISTS %q: want adsblol or off", v)
	}
	raw := valueOr(get("LIVE_PRIVACY_REFRESH"), "30m")
	if cfg.PrivacyRefresh, err = time.ParseDuration(raw); err != nil || cfg.PrivacyRefresh < time.Minute {
		return fmt.Errorf("LIVE_PRIVACY_REFRESH %q: want a duration of at least 1m, such as 30m", raw)
	}
	cfg.OptOutFile = get("LIVE_OPTOUT_FILE")

	switch v := valueOr(get("LIVE_RECORD"), "false"); v {
	case "true":
		cfg.Record = true
	case "false":
	default:
		return fmt.Errorf("LIVE_RECORD %q: want true or false", v)
	}
	if cfg.Record && live.Simulated(cfg.Source) {
		return fmt.Errorf("LIVE_RECORD=true with LIVE_SOURCE=%s: only real sources (opensky, adsblol) are recorded", cfg.Source)
	}
	cfg.RecordDir = valueOr(get("LIVE_RECORD_DIR"), DefaultRecordDir)
	cfg.Recording = valueOr(get("LIVE_RECORDING"), cfg.RecordDir)
	return nil
}

func intIn(get func(string) string, name, def string, lo, hi int) (int, error) {
	raw := valueOr(get(name), def)
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s %q: want an integer from %d to %d", name, raw, lo, hi)
	}
	return n, nil
}
