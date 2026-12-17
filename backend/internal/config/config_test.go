package config

import (
	"errors"
	"log/slog"
	"testing"
	"time"
)

// lookupIn returns a lookup function over a map, like os.LookupEnv.
func lookupIn(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

func TestFromEnv(t *testing.T) {
	defaults := Config{
		HTTPAddr: ":8080", DatabaseURL: "postgres://x", LogLevel: slog.LevelInfo,
		MetricsAddr: ":9091", CacheEnabled: true, CacheRefreshInterval: 30 * time.Second,
		ConnectionsEngine: "memory", LiveStreamMaxClients: 200, LiveStreamRefresh: time.Minute,
	}
	// Table-driven test: one slice of cases, one loop. The Go-standard way.
	tests := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr error
	}{
		{
			name: "defaults",
			env:  map[string]string{"DATABASE_URL": "postgres://x"},
			want: defaults,
		},
		{
			name: "overrides",
			env: map[string]string{
				"DATABASE_URL": "postgres://x", "HTTP_ADDR": ":9000", "LOG_LEVEL": "DEBUG",
				"METRICS_ADDR": ":9999", "CACHE_ENABLED": "false", "CACHE_REFRESH_INTERVAL": "2s",
				"CONNECTIONS_ENGINE": "sql", "LIVE_STREAM_MAX_CLIENTS": "10000", "LIVE_STREAM_REFRESH": "5s",
			},
			want: Config{
				HTTPAddr: ":9000", DatabaseURL: "postgres://x", LogLevel: slog.LevelDebug,
				MetricsAddr: ":9999", CacheEnabled: false, CacheRefreshInterval: 2 * time.Second,
				ConnectionsEngine: "sql", LiveStreamMaxClients: 10000, LiveStreamRefresh: 5 * time.Second,
			},
		},
		{
			name: "empty METRICS_ADDR turns metrics off",
			env:  map[string]string{"DATABASE_URL": "postgres://x", "METRICS_ADDR": ""},
			want: func() Config { c := defaults; c.MetricsAddr = ""; return c }(),
		},
		{
			name:    "missing database url",
			env:     map[string]string{},
			wantErr: ErrMissing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FromEnv(lookupIn(tt.env))

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got.ShutdownTimeout = 0 // not under test here
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestFromEnvInvalid(t *testing.T) {
	for k, v := range map[string]string{
		"LOG_LEVEL":              "loud",
		"CACHE_ENABLED":          "maybe",
		"CACHE_REFRESH_INTERVAL": "soon",
		"CONNECTIONS_ENGINE":     "graphdb",
	} {
		env := map[string]string{"DATABASE_URL": "postgres://x", k: v}
		if _, err := FromEnv(lookupIn(env)); err == nil {
			t.Errorf("%s=%q: expected an error", k, v)
		}
	}
	for _, kv := range [][2]string{
		{"LIVE_STREAM_MAX_CLIENTS", "0"}, {"LIVE_STREAM_MAX_CLIENTS", "10001"}, {"LIVE_STREAM_MAX_CLIENTS", "many"},
		{"LIVE_STREAM_REFRESH", "4s"}, {"LIVE_STREAM_REFRESH", "-60s"}, {"LIVE_STREAM_REFRESH", "60"},
	} {
		k, v := kv[0], kv[1]
		env := map[string]string{"DATABASE_URL": "postgres://x", k: v}
		if _, err := FromEnv(lookupIn(env)); err == nil {
			t.Errorf("%s=%q: expected an error", k, v)
		}
	}
}
