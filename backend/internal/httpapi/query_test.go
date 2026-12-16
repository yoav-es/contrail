package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A query string Go can't parse cleanly must be a 400, not silently
// ignored: r.URL.Query() drops pairs containing ';'.
func TestServeRejectsMalformedQuery(t *testing.T) {
	called := false
	h := serve(slog.New(slog.NewTextHandler(io.Discard, nil)), func(*http.Request) (any, error) {
		called = true
		return map[string]string{"ok": "yes"}, nil
	})
	for _, q := range []string{"bbox=1;2;3;4", "limit=0;x", "a=%zz"} {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/x?"+q, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("?%s: status %d, want 400", q, rec.Code)
		}
	}
	if called {
		t.Error("handler ran for a malformed query")
	}
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/x?limit=5&q=tel", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("valid query: status %d, want 200", rec.Code)
	}
}
