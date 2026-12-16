package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/model"
)

type fakeLive struct{ got live.AircraftParams }

func (f *fakeLive) Status(context.Context) (model.LiveStatus, error) {
	return model.LiveStatus{State: "no_data"}, nil
}

func (f *fakeLive) Aircraft(_ context.Context, p live.AircraftParams) (model.LiveAircraftList, error) {
	f.got = p
	return model.LiveAircraftList{Items: []model.LiveAircraft{}}, nil
}

func liveHandler(f *fakeLive) http.Handler {
	// WithETag on: the live routes must still not get ETags.
	return NewHandler(fakePinger{}, Services{Live: f}, discard(),
		WithETag(func() (string, bool) { return `"d1-x"`, true }))
}

func TestLiveAircraftParams(t *testing.T) {
	f := &fakeLive{}
	h := liveHandler(f)
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/live/aircraft"+q, nil))
		return rec
	}

	if rec := get(""); rec.Code != 200 || f.got != (live.AircraftParams{BBox: live.World, MaxAge: 120 * time.Second, Limit: 5000}) {
		t.Fatalf("defaults: %d %+v", rec.Code, f.got)
	}
	if rec := get("?bbox=-25,10,65,72&max_age_s=10&limit=1"); rec.Code != 200 ||
		f.got != (live.AircraftParams{BBox: live.BBox{MinLon: -25, MinLat: 10, MaxLon: 65, MaxLat: 72}, MaxAge: 10 * time.Second, Limit: 1}) {
		t.Fatalf("explicit: %d %+v", rec.Code, f.got)
	}
	if rec := get("?max_age_s=900&limit=10000"); rec.Code != 200 {
		t.Fatalf("upper bounds: %d", rec.Code)
	}

	for _, q := range []string{
		"?bbox=", "?bbox=1,2,3", "?bbox=1,2,3,4,5", "?bbox=a,b,c,d", "?bbox=NaN,0,1,1", "?bbox=-Inf,0,1,1",
		"?bbox=0,0,181,1", "?bbox=0,-91,1,1", "?bbox=0,2,1,1", "?bbox=170,0,-170,1",
		"?max_age_s=9", "?max_age_s=901", "?max_age_s=1.5", "?max_age_s=x",
		"?limit=0", "?limit=10001", "?limit=1.5",
	} {
		rec := get(q)
		if rec.Code != http.StatusBadRequest || rec.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("GET /live/aircraft%s: %d %s, want 400 problem+json", q, rec.Code, rec.Header().Get("Content-Type"))
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: error without no-store", q)
		}
	}
}

func TestLiveHeaders(t *testing.T) {
	h := liveHandler(&fakeLive{})
	for _, p := range []string{"/api/v1/live/status", "/api/v1/live/aircraft"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("If-None-Match", `"d1-x"`)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 || rec.Header().Get("ETag") != "" || rec.Header().Get("Cache-Control") != "no-store" ||
			rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d ETag %q Cache-Control %q", p, rec.Code, rec.Header().Get("ETag"), rec.Header().Get("Cache-Control"))
		}
	}
}
