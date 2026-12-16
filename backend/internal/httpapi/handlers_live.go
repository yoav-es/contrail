package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/model"
)

// LiveService answers /live/*.
type LiveService interface {
	Status(ctx context.Context) (model.LiveStatus, error)
	Aircraft(ctx context.Context, p live.AircraftParams) (model.LiveAircraftList, error)
}

// Limits and defaults from api/openapi.yaml for /live/aircraft.
const (
	defaultLiveMaxAge = 120
	minLiveMaxAge     = 10
	maxLiveMaxAge     = 900
	defaultLiveLimit  = 5000
	maxLiveLimit      = 10000
)

// noStore marks a response as uncacheable. The live endpoints change with
// every poll, so they skip the ETag middleware and tell browsers and
// proxies not to keep a copy at all (errors included).
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func getLiveStatus(s LiveService) endpoint {
	return func(r *http.Request) (any, error) {
		return s.Status(r.Context())
	}
}

func listLiveAircraft(s LiveService) endpoint {
	return func(r *http.Request) (any, error) {
		p, err := parseLiveAircraft(r.URL.Query())
		if err != nil {
			return nil, err
		}
		return s.Aircraft(r.Context(), p)
	}
}

func parseLiveAircraft(v url.Values) (live.AircraftParams, error) {
	p := live.AircraftParams{BBox: live.World}
	if v.Has("bbox") { // present but empty is an error, not "the world"
		b, err := live.ParseBBox(v.Get("bbox"))
		if err != nil {
			return p, badParam("bbox", "%v", err)
		}
		p.BBox = b
	}
	age, err := parseInt(v, "max_age_s", defaultLiveMaxAge, minLiveMaxAge, maxLiveMaxAge)
	if err != nil {
		return p, err
	}
	p.MaxAge = time.Duration(age) * time.Second
	if p.Limit, err = parseLimit(v, defaultLiveLimit, maxLiveLimit); err != nil {
		return p, err
	}
	return p, nil
}
