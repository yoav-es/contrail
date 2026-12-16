package app_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yoav-es/contrail/backend/internal/model"
)

// api calls the handler in-process: httptest.NewRecorder captures the
// response, so no port is opened.
type api struct{ h http.Handler }

func (a api) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil))
	return rec
}

// getJSON asserts a 200 application/json response and decodes it into T.
func getJSON[T any](t *testing.T, a api, path string) T {
	t.Helper()
	rec := a.get(t, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d, want 200; body %s", path, rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("GET %s: content-type %q", path, ct)
	}
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("GET %s: decode: %v; body %s", path, err, rec.Body)
	}
	return v
}

// getRaw decodes a 200 response into generic JSON, to check that keys are
// present with null values and lists are [] (typed decoding can't tell).
func getRaw(t *testing.T, a api, path string) map[string]any {
	t.Helper()
	return getJSON[map[string]any](t, a, path)
}

// wantProblem asserts an RFC 9457 problem response with the given status.
// If detailHas is not empty, the detail must contain it.
func wantProblem(t *testing.T, a api, path string, status int, detailHas string) {
	t.Helper()
	rec := a.get(t, path)
	if rec.Code != status {
		t.Fatalf("GET %s: status %d, want %d; body %s", path, rec.Code, status, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("GET %s: content-type %q, want application/problem+json", path, ct)
	}
	var p struct {
		Type   string `json:"type"`
		Title  string `json:"title"`
		Status int    `json:"status"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("GET %s: decode problem: %v", path, err)
	}
	if p.Type == "" || p.Title == "" || p.Status != status || p.Detail == "" {
		t.Errorf("GET %s: incomplete problem %+v", path, p)
	}
	if detailHas != "" && !strings.Contains(p.Detail, detailHas) {
		t.Errorf("GET %s: detail %q does not contain %q", path, p.Detail, detailHas)
	}
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func codes(items []model.AirportSummary) []string {
	out := make([]string, 0, len(items))
	for _, a := range items {
		out = append(out, code(a))
	}
	return out
}

// code is the IATA code, or the ident for airports without one.
func code(a model.AirportSummary) string {
	if a.IATA != nil {
		return *a.IATA
	}
	return a.Ident
}

func airlineNames(items []model.AirlineSummary) []string {
	out := make([]string, 0, len(items))
	for _, a := range items {
		out = append(out, a.Name)
	}
	return out
}

func equal[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// field walks a decoded JSON value: field(m, "country", "code").
func field(v any, path ...string) any {
	for _, k := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// hasNull reports whether key is present in m with the value null.
func hasNull(m map[string]any, key string) bool {
	v, ok := m[key]
	return ok && v == nil
}
