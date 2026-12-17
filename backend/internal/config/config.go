// Package config loads the service configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Config holds everything the services need at startup.
type Config struct {
	HTTPAddr        string
	DatabaseURL     string
	LogLevel        slog.Level
	ShutdownTimeout time.Duration

	// MetricsAddr is the Prometheus listener; "" turns it off.
	MetricsAddr string
	// CacheEnabled serves /stats/* from the data snapshot (else SQL per request).
	CacheEnabled bool
	// CacheRefreshInterval is how often the data version is checked.
	CacheRefreshInterval time.Duration
	// ConnectionsEngine is "memory" or "sql".
	ConnectionsEngine string
	// LiveStreamMaxClients caps concurrent /live/stream clients (1-10,000).
	LiveStreamMaxClients int
	// LiveStreamRefresh is the stream hub's safety refresh (at least 5s).
	LiveStreamRefresh time.Duration
}

// Bounds of the live stream settings (docs/specs/live-ui.md §6).
const (
	MaxLiveStreamClients = 10000
	MinLiveStreamRefresh = 5 * time.Second
)

// ErrMissing is returned (wrapped) when a required variable is not set.
var ErrMissing = errors.New("missing required environment variable")

// FromEnv builds a Config using lookup to read variables; pass os.LookupEnv.
// Taking the lookup as a parameter (instead of calling os.LookupEnv inside)
// keeps the function pure and easy to test: tests pass a map lookup.
// LookupEnv's second result (the "comma ok" idiom) tells "not set" apart
// from "set to empty", which METRICS_ADDR="" needs.
func FromEnv(lookup func(string) (string, bool)) (Config, error) {
	get := func(k string) string { v, _ := lookup(k); return v }

	cfg := Config{
		HTTPAddr:          valueOr(get("HTTP_ADDR"), ":8080"),
		DatabaseURL:       get("DATABASE_URL"),
		ShutdownTimeout:   10 * time.Second,
		MetricsAddr:       ":9091",
		ConnectionsEngine: valueOr(get("CONNECTIONS_ENGINE"), "memory"),
	}
	if v, ok := lookup("METRICS_ADDR"); ok {
		cfg.MetricsAddr = v // may be "" on purpose: no metrics listener
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL: %w", ErrMissing)
	}

	level, err := parseLevel(valueOr(get("LOG_LEVEL"), "info"))
	if err != nil {
		return Config{}, err
	}
	cfg.LogLevel = level

	if cfg.CacheEnabled, err = strconv.ParseBool(valueOr(get("CACHE_ENABLED"), "true")); err != nil {
		return Config{}, fmt.Errorf("CACHE_ENABLED %q: want true or false", get("CACHE_ENABLED"))
	}
	if cfg.CacheRefreshInterval, err = time.ParseDuration(valueOr(get("CACHE_REFRESH_INTERVAL"), "30s")); err != nil || cfg.CacheRefreshInterval <= 0 {
		return Config{}, fmt.Errorf("CACHE_REFRESH_INTERVAL %q: want a positive duration such as 30s", get("CACHE_REFRESH_INTERVAL"))
	}
	if cfg.ConnectionsEngine != "memory" && cfg.ConnectionsEngine != "sql" {
		return Config{}, fmt.Errorf("CONNECTIONS_ENGINE %q: want memory or sql", cfg.ConnectionsEngine)
	}
	if cfg.LiveStreamMaxClients, err = strconv.Atoi(valueOr(get("LIVE_STREAM_MAX_CLIENTS"), "200")); err != nil ||
		cfg.LiveStreamMaxClients < 1 || cfg.LiveStreamMaxClients > MaxLiveStreamClients {
		return Config{}, fmt.Errorf("LIVE_STREAM_MAX_CLIENTS %q: want an integer from 1 to %d", get("LIVE_STREAM_MAX_CLIENTS"), MaxLiveStreamClients)
	}
	if cfg.LiveStreamRefresh, err = time.ParseDuration(valueOr(get("LIVE_STREAM_REFRESH"), "60s")); err != nil ||
		cfg.LiveStreamRefresh < MinLiveStreamRefresh {
		return Config{}, fmt.Errorf("LIVE_STREAM_REFRESH %q: want a duration of at least %s, such as 60s", get("LIVE_STREAM_REFRESH"), MinLiveStreamRefresh)
	}

	return cfg, nil
}

func parseLevel(s string) (slog.Level, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToLower(s))); err != nil {
		return 0, fmt.Errorf("LOG_LEVEL %q: %w", s, err)
	}
	return level, nil
}

func valueOr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
