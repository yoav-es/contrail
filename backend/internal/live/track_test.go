package live

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

func (f *fakeStore) GetLatestOkPoll(context.Context) (store.GetLatestOkPollRow, error) {
	if f.okPoll == nil {
		return store.GetLatestOkPollRow{}, pgx.ErrNoRows
	}
	return *f.okPoll, nil
}

func (f *fakeStore) ListRecentAircraft(_ context.Context, a store.ListRecentAircraftParams) ([]store.ListRecentAircraftRow, error) {
	return f.recent[:min(len(f.recent), int(a.RowLimit))], nil
}

func (f *fakeStore) GetLatestAircraftRow(context.Context, string) (store.GetLatestAircraftRowRow, error) {
	if f.acRow == nil {
		return store.GetLatestAircraftRowRow{}, pgx.ErrNoRows
	}
	return *f.acRow, nil
}

func (f *fakeStore) GetLatestPositionSource(context.Context, store.GetLatestPositionSourceParams) (string, error) {
	if f.posSource == nil {
		return "", pgx.ErrNoRows
	}
	return *f.posSource, nil
}

func (f *fakeStore) ListTrackPoints(_ context.Context, a store.ListTrackPointsParams) ([]store.ListTrackPointsRow, error) {
	f.pointsArg = a
	return f.points, nil
}

func (f *fakeStore) ListPollHistory(_ context.Context, a store.ListPollHistoryParams) ([]store.ListPollHistoryRow, error) {
	f.histArg = a
	return f.history, nil
}

func TestThin(t *testing.T) {
	for _, tc := range []struct{ n, limit, want int }{
		{0, 5, 0}, {5, 5, 5}, {6, 5, 4}, {10, 5, 6}, {11, 5, 5}, {5001, 5000, 2501}, {10000, 5000, 5001}, {12345, 5000, 4116},
	} {
		idx := thin(tc.n, tc.limit)
		if len(idx) != tc.want {
			t.Errorf("thin(%d, %d) kept %d, want %d", tc.n, tc.limit, len(idx), tc.want)
			continue
		}
		if tc.n == 0 {
			continue
		}
		if idx[0] != 0 || idx[len(idx)-1] != tc.n-1 {
			t.Errorf("thin(%d, %d) = first %d last %d", tc.n, tc.limit, idx[0], idx[len(idx)-1])
		}
		for i := 1; i < len(idx); i++ {
			if idx[i] <= idx[i-1] {
				t.Fatalf("thin(%d, %d) not increasing at %d", tc.n, tc.limit, i)
			}
		}
	}
}

func TestTrack(t *testing.T) {
	src := "opensky"
	f := &fakeStore{posSource: &src}
	s := NewService(f, clock.NewFake(t0))

	// No current-state row, no position: 404.
	f.posSource = nil
	if _, err := s.Track(context.Background(), "aaaaaa", time.Hour); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("no data: %v", err)
	}

	// Source from positions; no points (cannot happen with a real DB, but
	// must still be a 404).
	f.posSource = &src
	if _, err := s.Track(context.Background(), "aaaaaa", time.Hour); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("no points: %v", err)
	}

	// Current-state row wins, with its callsign; thinning keeps the last.
	f.acRow = &store.GetLatestAircraftRowRow{Source: "adsblol"}
	f.acRow.Callsign.String, f.acRow.Callsign.Valid = "ELY1", true
	for i := range 6001 {
		f.points = append(f.points, store.ListTrackPointsRow{ObservedAt: ts(t0.Add(time.Duration(i) * time.Second)), Lat: 32, Lon: 34})
	}
	got, err := s.Track(context.Background(), "aaaaaa", 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if f.pointsArg.Source != "adsblol" || f.pointsArg.Icao24 != "aaaaaa" || !f.pointsArg.Since.Time.Equal(t0.Add(-2*time.Hour)) {
		t.Fatalf("query %+v", f.pointsArg)
	}
	last := got.Points[len(got.Points)-1].At
	if got.Source != "adsblol" || *got.Callsign != "ELY1" || !got.Truncated || len(got.Points) != 3001 ||
		!last.Equal(t0.Add(6000*time.Second)) {
		t.Fatalf("source %s truncated %v points %d last %s", got.Source, got.Truncated, len(got.Points), last)
	}
}

func TestHistory(t *testing.T) {
	f := &fakeStore{history: []store.ListPollHistoryRow{
		{FinishedAt: ts(t0.Add(-time.Minute)), Source: "replay", Status: "ok", AircraftCount: 12},
		{FinishedAt: ts(t0), Source: "replay", Status: "error"},
	}}
	got, err := NewService(f, clock.NewFake(t0)).History(context.Background(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !f.histArg.Since.Time.Equal(t0.Add(-time.Hour)) || f.histArg.RowLimit != HistoryLimit {
		t.Fatalf("query %+v", f.histArg)
	}
	if got.WindowS != 3600 || len(got.Items) != 2 || got.Items[0].Aircraft != 12 || got.Items[1].Status != "error" {
		t.Fatalf("%+v", got)
	}
}

func TestRecent(t *testing.T) {
	f := &fakeStore{recent: []store.ListRecentAircraftRow{
		{Source: "replay", Icao24: "cccccc", LastSeen: ts(t0)},
		{Source: "replay", Icao24: "aaaaaa", LastSeen: ts(t0.Add(-10 * time.Second))},
		{Source: "replay", Icao24: "bbbbbb", LastSeen: ts(t0.Add(-20 * time.Second))},
	}}
	got, err := NewService(f, clock.NewFake(t0)).Recent(context.Background(), PictureMaxAge, 2)
	if err != nil {
		t.Fatal(err)
	}
	// The two freshest, sorted by icao24.
	if !got.Truncated || len(got.Items) != 2 || got.Items[0].ICAO24 != "aaaaaa" || got.Items[1].ICAO24 != "cccccc" ||
		got.Items[0].AgeS != 10 {
		t.Fatalf("%+v", got)
	}
}
