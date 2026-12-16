package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yoav-es/contrail/backend/internal/airlines"
	"github.com/yoav-es/contrail/backend/internal/airports"
	"github.com/yoav-es/contrail/backend/internal/cursor"
	"github.com/yoav-es/contrail/backend/internal/model"
)

// Fakes record what the handler passed and return a canned error. They show
// why the interfaces are declared here: no database is needed to test that
// parameters are parsed and errors are mapped correctly.

type fakeAirports struct {
	err    error
	list   airports.ListParams
	nearby airports.NearbyParams
	code   string
	in     bool
}

func (f *fakeAirports) List(_ context.Context, p airports.ListParams) (model.Page[model.AirportSummary], error) {
	f.list = p
	return model.Page[model.AirportSummary]{Items: []model.AirportSummary{}}, f.err
}

func (f *fakeAirports) Nearby(_ context.Context, p airports.NearbyParams) (model.List[model.NearbyAirport], error) {
	f.nearby = p
	return model.List[model.NearbyAirport]{Items: []model.NearbyAirport{}}, f.err
}

func (f *fakeAirports) Get(_ context.Context, code string) (model.Airport, error) {
	f.code = code
	return model.Airport{}, f.err
}

func (f *fakeAirports) Routes(_ context.Context, code string, inbound bool) (model.AirportRoutes, error) {
	f.code, f.in = code, inbound
	return model.AirportRoutes{Items: []model.Destination{}}, f.err
}

type fakeAirlines struct {
	err  error
	list airlines.ListParams
	id   int64
}

func (f *fakeAirlines) List(_ context.Context, p airlines.ListParams) (model.Page[model.AirlineSummary], error) {
	f.list = p
	return model.Page[model.AirlineSummary]{Items: []model.AirlineSummary{}}, f.err
}

func (f *fakeAirlines) Get(_ context.Context, id int64) (model.Airline, error) {
	f.id = id
	return model.Airline{}, f.err
}

func (f *fakeAirlines) Routes(_ context.Context, id int64) (model.AirlineRoutes, error) {
	f.id = id
	return model.AirlineRoutes{Items: []model.Route{}}, f.err
}

type fakeCountries struct{ err error }

func (f fakeCountries) List(context.Context) (model.List[model.Country], error) {
	return model.List[model.Country]{Items: []model.Country{}}, f.err
}

func serveWith(ap *fakeAirports, al *fakeAirlines, path string) *httptest.ResponseRecorder {
	h := NewHandler(fakePinger{}, Services{Countries: fakeCountries{}, Airports: ap, Airlines: al}, discard())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil))
	return rec
}

func TestHandlersPassParsedParams(t *testing.T) {
	ap, al := &fakeAirports{}, &fakeAirlines{}

	if rec := serveWith(ap, al, "/airports?q=%20tlv%20&country=IL&type=large_airport&has_routes=true&cursor=abc"); rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if p := ap.list; p.Q != "tlv" || p.Country != "IL" || len(p.Types) != 1 || p.HasRoutes == nil || !*p.HasRoutes ||
		p.Limit != 50 || p.Cursor != "abc" {
		t.Errorf("airports list params = %+v", p)
	}

	serveWith(ap, al, "/airports/nearby?lat=32&lon=34.85")
	if p := ap.nearby; p.Lat != 32 || p.Lon != 34.85 || p.RadiusKm != 100 || p.Limit != 20 {
		t.Errorf("nearby defaults = %+v", p)
	}

	serveWith(ap, al, "/airports/tlv/routes?direction=in")
	if ap.code != "tlv" || !ap.in {
		t.Errorf("routes got code %q inbound %v", ap.code, ap.in)
	}

	serveWith(ap, al, "/airports/nearby?lat=1&lon=2")
	if ap.code == "nearby" {
		t.Error("/airports/nearby was routed to /airports/{code}")
	}

	serveWith(ap, al, "/airlines?active=false&limit=5")
	if p := al.list; p.Active == nil || *p.Active || p.Limit != 5 {
		t.Errorf("airlines list params = %+v", p)
	}

	serveWith(ap, al, "/airlines/42/routes")
	if al.id != 42 {
		t.Errorf("airline id = %d", al.id)
	}
}

func TestErrorMapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantDetail string
	}{
		{"not found", fmt.Errorf("airport %q %w", "XYZ", model.ErrNotFound), 404, `airport "XYZ" not found`},
		{"bad cursor", fmt.Errorf("%w: checksum mismatch", cursor.ErrInvalid), 400, "cursor"},
		{"param", badParam("limit", "bad"), 400, "limit: bad"},
		{"unexpected", errors.New("connection refused to 10.0.0.1"), 500, "internal error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serveWith(&fakeAirports{err: tt.err}, &fakeAirlines{}, "/airports/TLV")
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
				t.Errorf("content-type = %q", ct)
			}
			var p Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(p.Detail, tt.wantDetail) || p.Status != tt.wantStatus {
				t.Errorf("problem = %+v", p)
			}
			if strings.Contains(rec.Body.String(), "10.0.0.1") {
				t.Error("internal error details leaked to the client")
			}
		})
	}
}

func TestValidationHappensBeforeServiceCall(t *testing.T) {
	for _, path := range []string{
		"/airports?limit=0", "/airports?country=isr", "/airports/nearby?lat=91&lon=0",
		"/airports/TLV/routes?direction=sideways", "/airlines?active=maybe", "/airlines/0",
	} {
		t.Run(path, func(t *testing.T) {
			// A service error would turn a missed validation into a 500.
			boom := errors.New("service must not be called")
			rec := serveWith(&fakeAirports{err: boom}, &fakeAirlines{err: boom}, path)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400; body %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestUnknownPathIsProblem404(t *testing.T) {
	rec := serveWith(&fakeAirports{}, &fakeAirlines{}, "/nope")
	if rec.Code != 404 || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Errorf("status %d, content-type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}
