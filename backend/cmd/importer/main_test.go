package main

import (
	"bytes"
	"errors"
	"testing"

	"github.com/yoav-es/contrail/backend/internal/config"
)

func TestRunArgumentErrors(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		dbURL string
		is    error // nil = any error
	}{
		{"unknown flag", []string{"-nope"}, "postgres://x", nil},
		{"missing DATABASE_URL", []string{"-offline"}, "", config.ErrMissing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", tt.dbURL)
			var out, errOut bytes.Buffer
			err := run(tt.args, &out, &errOut)
			if err == nil {
				t.Fatal("want an error")
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("got %v, want %v", err, tt.is)
			}
			if out.Len() != 0 {
				t.Errorf("stdout should be empty on error, got %q", out.String())
			}
		})
	}
}
