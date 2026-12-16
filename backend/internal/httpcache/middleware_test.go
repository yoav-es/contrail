package httpcache

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// These tests rely only on what the T1 placeholder already supports: an
// exact match, a mismatch, no header and "*".
func TestMiddleware(t *testing.T) {
	const tag = `"d7-dev"`
	tests := []struct {
		name       string
		inm        string // If-None-Match; "" sends none
		status     int    // what the handler answers
		wantStatus int
		wantETag   bool
	}{
		{"no header", "", http.StatusOK, http.StatusOK, true},
		{"exact match", tag, http.StatusOK, http.StatusNotModified, true},
		{"star", "*", http.StatusOK, http.StatusNotModified, true},
		{"mismatch", `"d6-dev"`, http.StatusOK, http.StatusOK, true},
		{"error has no etag", "", http.StatusBadRequest, http.StatusBadRequest, false},
		// RFC 9110 13.1: preconditions are ignored when the response would
		// not be a 2xx, so a matching ETag never hides a 404 or a 400.
		{"error wins over a match", tag, http.StatusNotFound, http.StatusNotFound, false},
		{"error wins over star", "*", http.StatusBadRequest, http.StatusBadRequest, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hits := 0
			h := Middleware(func() (string, bool) { return tag, true }, func(*http.Request) { hits++ })(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte("{}"))
				}))
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			if tc.inm != "" {
				req.Header.Set("If-None-Match", tc.inm)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status %d, want %d", rec.Code, tc.wantStatus)
			}
			gotETag := rec.Header().Get("ETag")
			if tc.wantETag && (gotETag != tag || rec.Header().Get("Cache-Control") != CacheControl) {
				t.Errorf("headers ETag=%q Cache-Control=%q", gotETag, rec.Header().Get("Cache-Control"))
			}
			if !tc.wantETag && gotETag != "" {
				t.Errorf("unexpected ETag %q", gotETag)
			}
			if tc.wantStatus == http.StatusNotModified {
				if rec.Body.Len() != 0 {
					t.Errorf("304 has a body: %q", rec.Body)
				}
				if hits != 1 {
					t.Errorf("notModified called %d times", hits)
				}
				if ct := rec.Header().Get("Content-Type"); ct != "" {
					t.Errorf("304 has Content-Type %q", ct)
				}
			} else if hits != 0 {
				t.Errorf("notModified called %d times on a %d", hits, rec.Code)
			}
			if tc.wantStatus != http.StatusNotModified && rec.Body.String() != "{}" {
				t.Errorf("body %q, want the handler's", rec.Body)
			}
		})
	}
}

func TestMiddlewareImplicitOK(t *testing.T) {
	h := Middleware(func() (string, bool) { return `"d1-dev"`, true }, nil)(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Header().Get("ETag") != `"d1-dev"` {
		t.Errorf("Write without WriteHeader: ETag %q", rec.Header().Get("ETag"))
	}
}

func TestMiddlewareNoSnapshot(t *testing.T) {
	h := Middleware(func() (string, bool) { return "", false }, nil)(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("If-None-Match", "*")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != "" {
		t.Errorf("without a snapshot: status %d, ETag %q", rec.Code, rec.Header().Get("ETag"))
	}
}

func TestETag(t *testing.T) {
	if got := ETag(42, "b1f3c9a"); got != `"d42-b1f3c9a"` {
		t.Errorf("ETag = %s", got)
	}
}
