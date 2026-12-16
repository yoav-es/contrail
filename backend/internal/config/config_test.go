package config

import (
	"errors"
	"log/slog"
	"testing"
)

func TestFromEnv(t *testing.T) {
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
			want: Config{HTTPAddr: ":8080", DatabaseURL: "postgres://x", LogLevel: slog.LevelInfo},
		},
		{
			name: "overrides",
			env:  map[string]string{"DATABASE_URL": "postgres://x", "HTTP_ADDR": ":9000", "LOG_LEVEL": "DEBUG"},
			want: Config{HTTPAddr: ":9000", DatabaseURL: "postgres://x", LogLevel: slog.LevelDebug},
		},
		{
			name:    "missing database url",
			env:     map[string]string{},
			wantErr: ErrMissing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FromEnv(func(k string) string { return tt.env[k] })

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

func TestFromEnvBadLogLevel(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "postgres://x", "LOG_LEVEL": "loud"}
	if _, err := FromEnv(func(k string) string { return env[k] }); err == nil {
		t.Fatal("expected error for invalid LOG_LEVEL")
	}
}
