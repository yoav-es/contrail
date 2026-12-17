package live

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/store"
)

type fakeStore struct {
	latest *store.GetLatestPollRunRow
	ok     *store.GetLatestSuccessfulPollRunRow
	counts store.CountPollRunsSinceRow
	rows   []store.ListLiveAircraftExactRow
	inBox  bool // which query ran

	// M7 (track_test.go)
	okPoll    *store.GetLatestOkPollRow
	recent    []store.ListRecentAircraftRow
	acRow     *store.GetLatestAircraftRowRow
	posSource *string
	points    []store.ListTrackPointsRow
	pointsArg store.ListTrackPointsParams
	history   []store.ListPollHistoryRow
	histArg   store.ListPollHistoryParams
}

func (f *fakeStore) GetLatestPollRun(context.Context) (store.GetLatestPollRunRow, error) {
	if f.latest == nil {
		return store.GetLatestPollRunRow{}, pgx.ErrNoRows
	}
	return *f.latest, nil
}

func (f *fakeStore) GetLatestSuccessfulPollRun(context.Context) (store.GetLatestSuccessfulPollRunRow, error) {
	if f.ok == nil {
		return store.GetLatestSuccessfulPollRunRow{}, pgx.ErrNoRows
	}
	return *f.ok, nil
}

func (f *fakeStore) CountPollRunsSince(context.Context, pgtype.Timestamptz) (store.CountPollRunsSinceRow, error) {
	return f.counts, nil
}

func (f *fakeStore) ListLiveAircraftInBox(_ context.Context, a store.ListLiveAircraftInBoxParams) ([]store.ListLiveAircraftInBoxRow, error) {
	f.inBox = true
	out := make([]store.ListLiveAircraftInBoxRow, 0, len(f.rows))
	for _, r := range f.rows {
		out = append(out, store.ListLiveAircraftInBoxRow(r))
	}
	return out[:min(len(out), int(a.RowLimit))], nil
}

func (f *fakeStore) ListLiveAircraftExact(_ context.Context, a store.ListLiveAircraftExactParams) ([]store.ListLiveAircraftExactRow, error) {
	f.inBox = false
	return f.rows[:min(len(f.rows), int(a.RowLimit))], nil
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func TestStatusNoData(t *testing.T) {
	s := NewService(&fakeStore{}, clock.NewFake(t0))
	got, err := s.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	want := `{"state":"no_data","source":null,"simulated":false,"last_poll_at":null,"last_success_at":null,"staleness_s":null,"aircraft":0,"polls_last_hour":0,"failures_last_hour":0}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}

func TestStatusNeverSucceeded(t *testing.T) {
	f := &fakeStore{latest: &store.GetLatestPollRunRow{Source: "replay", FinishedAt: ts(t0)},
		counts: store.CountPollRunsSinceRow{Polls: 3, Failures: 3}}
	got, err := NewService(f, clock.NewFake(t0)).Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "down" || got.LastSuccessAt != nil || got.StalenessS != nil || got.Aircraft != 0 ||
		!got.Simulated || got.LastPollAt == nil || got.FailuresLastHour != 3 {
		t.Fatalf("%+v", got)
	}
}

func TestStatusThresholds(t *testing.T) {
	for _, tc := range []struct {
		age  time.Duration
		want string
	}{
		{0, "live"}, {180 * time.Second, "live"}, {181 * time.Second, "delayed"},
		{900 * time.Second, "delayed"}, {901 * time.Second, "down"}, {-5 * time.Second, "live"},
	} {
		f := &fakeStore{latest: &store.GetLatestPollRunRow{Source: "opensky", FinishedAt: ts(t0)},
			ok: &store.GetLatestSuccessfulPollRunRow{FinishedAt: ts(t0), AircraftCount: 7}}
		got, _ := NewService(f, clock.NewFake(t0.Add(tc.age))).Status(context.Background())
		if got.State != tc.want || got.Simulated || got.Aircraft != 7 || *got.StalenessS < 0 {
			t.Errorf("age %s: %+v", tc.age, got)
		}
	}
}

func TestAircraftConversion(t *testing.T) {
	f4 := func(v float32) pgtype.Float4 { return pgtype.Float4{Float32: v, Valid: true} }
	f := &fakeStore{rows: []store.ListLiveAircraftExactRow{
		{Source: "replay", Icao24: "aaaaaa", Callsign: pgtype.Text{String: "", Valid: true}, LastSeen: ts(t0.Add(-1500 * time.Millisecond)),
			Lat: 32.123456789, Lon: 34.987654321, BaroAltitudeM: f4(10000.06), VelocityMs: f4(229.96), HeadingDeg: f4(359.96)},
		{Source: "replay", Icao24: "bbbbbb", Callsign: pgtype.Text{String: "ELY1", Valid: true}, LastSeen: ts(t0), OnGround: true},
	}}
	s := NewService(f, clock.NewFake(t0))
	got, err := s.Aircraft(context.Background(), AircraftParams{BBox: World, MaxAge: time.Minute, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if f.inBox || !got.Truncated || len(got.Items) != 1 {
		t.Fatalf("world: inBox %v truncated %v items %d", f.inBox, got.Truncated, len(got.Items))
	}
	a := got.Items[0]
	if a.Callsign != nil || a.OriginCountry != nil || a.Location.Lat != 32.123457 || a.Location.Lon != 34.987654 ||
		*a.AltitudeM != 10000.1 || *a.VelocityMS != 230 || *a.HeadingDeg != 0 || a.VerticalRateMS != nil || a.AgeS != 1 {
		t.Fatalf("%+v", a)
	}

	got, _ = s.Aircraft(context.Background(), AircraftParams{BBox: BBox{-25, 10, 65, 72}, MaxAge: time.Minute, Limit: 5})
	if !f.inBox || got.Truncated || len(got.Items) != 2 || *got.Items[1].Callsign != "ELY1" {
		t.Fatalf("box: inBox %v %+v", f.inBox, got)
	}
	if useIndex(BBox{-180, -10, 10, 10}) || useIndex(BBox{0, 80, 10, 89}) || !useIndex(BBox{-90, -85, 90, 85}) {
		t.Fatal("useIndex")
	}
}
